#include "dxgi_capture.hpp"
#include "video_encoder.hpp"
#include "wasapi_audio.hpp"
#include "win_input.hpp"
#include "win_gamepad.hpp"

#include <rtc/rtc.hpp>
#include <rtc/h265rtppacketizer.hpp>
#include <rtc/av1rtppacketizer.hpp>
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <timeapi.h>

#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <memory>
#include <mutex>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

namespace {

struct EngineStats {
    std::atomic<uint32_t> width{0};
    std::atomic<uint32_t> height{0};
    std::atomic<uint32_t> lastEncodeUs{0};
    std::atomic<uint32_t> lastFrameBytes{0};
    std::atomic<uint64_t> framesSent{0};
    std::atomic<bool> streaming{false};
    std::mutex metaMu;
    std::string encoderName = "init";
    std::string lastError;
    std::vector<beam::MonitorInfo> monitors;
    std::vector<beam::VideoCodec> supportedCodecs{beam::VideoCodec::H264};
    int activeMonitor = 0;
};

static std::string jsonEsc(const std::string& s) {
    std::string out;
    out.reserve(s.size() + 8);
    for (unsigned char c : s) {
        if (c == '"' || c == '\\') { out.push_back('\\'); out.push_back(static_cast<char>(c)); }
        else if (c == '\n') out += "\\n";
        else if (c == '\r') out += "\\r";
        else if (c >= 0x20) out.push_back(static_cast<char>(c));
    }
    return out;
}

static void wakeDisplay() {
    SetThreadExecutionState(ES_SYSTEM_REQUIRED | ES_DISPLAY_REQUIRED);
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dwFlags = MOUSEEVENTF_MOVE;
    SendInput(1, &in, sizeof(INPUT));
}

struct ActiveSession {
    std::shared_ptr<rtc::PeerConnection> pc;
    std::shared_ptr<rtc::Track> video;
    std::shared_ptr<rtc::Track> audio;
    std::mutex dcMu;
    std::shared_ptr<rtc::DataChannel> dc;
    std::shared_ptr<rtc::RtpPacketizationConfig> rtpCfg;
    std::shared_ptr<rtc::RtpPacketizationConfig> audioRtpCfg;
    std::atomic<bool> open{false};
    std::atomic<bool> audioOpen{false};
    std::atomic<bool> forceIdr{true};
    uint32_t audioTimestamp = 0;
};

std::mutex g_sessMu;
std::shared_ptr<ActiveSession> g_sess;
EngineStats g_stats;
std::atomic<bool> g_running{true};
std::atomic<int> g_wantMonitor{-1};
std::atomic<uint32_t> g_wantFps{0};
std::atomic<uint32_t> g_wantBitrateKbps{0};
std::atomic<uint32_t> g_wantMaxW{0};
std::atomic<uint32_t> g_wantMaxH{0};
std::atomic<bool> g_reconfigEncoder{false};
std::atomic<uint8_t> g_wantCodec{static_cast<uint8_t>(beam::VideoCodec::H264)};
std::atomic<uint32_t> g_wantDispW{0};
std::atomic<uint32_t> g_wantDispH{0};
std::atomic<bool> g_wantDispChange{false};
std::atomic<bool> g_wantDispRestore{false};
std::atomic<DWORD> g_ignoreClipSeq{0};
std::string g_agentExe;
std::string g_agentDir;
std::string g_localToken;

static std::string readFileStr(const std::string& p) {
    std::ifstream f(p, std::ios::binary);
    if (!f) return {};
    std::ostringstream ss;
    ss << f.rdbuf();
    return ss.str();
}

static void sendHttp(SOCKET s, int code, const char* status, const char* ctype, const std::string& body) {
    std::ostringstream hdr;
    hdr << "HTTP/1.1 " << code << " " << status << "\r\n"
        << "Content-Type: " << ctype << "\r\n"
        << "Content-Length: " << body.size() << "\r\n"
        << "Cache-Control: no-store\r\n"
        << "Connection: close\r\n\r\n";
    std::string h = hdr.str();
    send(s, h.data(), static_cast<int>(h.size()), 0);
    if (!body.empty()) send(s, body.data(), static_cast<int>(body.size()), 0);
}

// Fetch TURN ICE servers from beam-agent turn via CreateProcessA (no cmd.exe shell, safe with spaces).
static void populateIceServers(rtc::Configuration& cfg, const std::string& fallbackStun) {
    if (!g_agentExe.empty() && !g_agentDir.empty()) {
        SECURITY_ATTRIBUTES sa{sizeof(SECURITY_ATTRIBUTES), nullptr, TRUE};
        HANDLE hRead = nullptr, hWrite = nullptr;
        if (CreatePipe(&hRead, &hWrite, &sa, 0)) {
            SetHandleInformation(hRead, HANDLE_FLAG_INHERIT, 0);
            STARTUPINFOA si{};
            si.cb = sizeof(si);
            si.dwFlags = STARTF_USESTDHANDLES;
            si.hStdOutput = hWrite;
            si.hStdError = hWrite;
            PROCESS_INFORMATION pi{};
            std::string cmd = "\"" + g_agentExe + "\" turn -dir \"" + g_agentDir + "\"";
            std::vector<char> cmdBuf(cmd.begin(), cmd.end());
            cmdBuf.push_back('\0');
            if (CreateProcessA(g_agentExe.c_str(), cmdBuf.data(), nullptr, nullptr, TRUE, CREATE_NO_WINDOW, nullptr, nullptr, &si, &pi)) {
                CloseHandle(hWrite);
                hWrite = nullptr;
                std::string json;
                char b[1024];
                DWORD got = 0;
                while (json.size() < 64 * 1024 && ReadFile(hRead, b, sizeof(b), &got, nullptr) && got > 0) {
                    json.append(b, got);
                }
                WaitForSingleObject(pi.hProcess, 5000);
                CloseHandle(pi.hProcess);
                CloseHandle(pi.hThread);
                auto findStr = [&](size_t from, size_t limit, const char* key) -> std::string {
                    std::string pat = std::string("\"") + key + "\":\"";
                    size_t p = json.find(pat, from);
                    if (p == std::string::npos || p >= limit) return {};
                    p += pat.size();
                    size_t e = json.find('"', p);
                    return (e != std::string::npos && e < limit) ? json.substr(p, e - p) : std::string{};
                };
                size_t pos = 0;
                while ((pos = json.find('{', pos)) != std::string::npos) {
                    size_t end = json.find('}', pos);
                    if (end == std::string::npos) break;
                    std::string user = findStr(pos, end, "username");
                    std::string cred = findStr(pos, end, "credential");
                    size_t uPos = json.find("\"urls\"", pos);
                    if (uPos != std::string::npos && uPos < end) {
                        size_t arrS = json.find('[', uPos), arrE = json.find(']', uPos);
                        if (arrS != std::string::npos && arrE != std::string::npos && arrE < end) {
                            size_t q = arrS;
                            while ((q = json.find('"', q)) != std::string::npos && q < arrE) {
                                size_t q2 = json.find('"', q + 1);
                                if (q2 == std::string::npos || q2 > arrE) break;
                                std::string url = json.substr(q + 1, q2 - q - 1);
                                try {
                                    rtc::IceServer srv(url);
                                    if (url.rfind("turn", 0) == 0) {
                                        if (!user.empty()) srv.username = user;
                                        if (!cred.empty()) srv.password = cred;
                                    }
                                    cfg.iceServers.push_back(srv);
                                } catch (...) {}
                                q = q2 + 1;
                            }
                        }
                    }
                    pos = end + 1;
                }
            }
            if (hWrite) CloseHandle(hWrite);
            CloseHandle(hRead);
        }
    }
    if (cfg.iceServers.empty() && !fallbackStun.empty()) {
        cfg.iceServers.emplace_back(fallbackStun);
    }
}

static std::string handleOffer(const std::string& offerSdp, const std::string& stunUrl) {
    rtc::Configuration cfg;
    populateIceServers(cfg, stunUrl);
    cfg.disableAutoNegotiation = true;

    auto sess = std::make_shared<ActiveSession>();
    sess->pc = std::make_shared<rtc::PeerConnection>(cfg);

    sess->pc->onStateChange([](rtc::PeerConnection::State st) {
        std::printf("[beam-engine] pc state=%d\n", static_cast<int>(st));
        std::fflush(stdout);
    });

    sess->pc->onTrack([sess](std::shared_ptr<rtc::Track> tr) {
        auto desc = tr->description();
        if (desc.type() == "video") {
            std::vector<beam::VideoCodec> supported;
            {
                std::lock_guard<std::mutex> lk(g_stats.metaMu);
                supported = g_stats.supportedCodecs;
            }
            auto isSupported = [&](beam::VideoCodec c) {
                for (auto s : supported) if (s == c) return true;
                return false;
            };
            int pt = 96;
            beam::VideoCodec chosenCodec = beam::VideoCodec::H264;
            bool matched = false;
            for (int p : desc.payloadTypes()) {
                const auto* rm = desc.rtpMap(p);
                if (!rm) continue;
                std::string f = rm->format;
                for (auto& ch : f) if (ch >= 'a' && ch <= 'z') ch = static_cast<char>(ch - 'a' + 'A');
                if (f == "AV1" && isSupported(beam::VideoCodec::AV1)) {
                    pt = p; chosenCodec = beam::VideoCodec::AV1; matched = true; break;
                }
                if ((f == "H265" || f == "HEVC") && isSupported(beam::VideoCodec::HEVC)) {
                    pt = p; chosenCodec = beam::VideoCodec::HEVC; matched = true; break;
                }
                if (f == "H264") {
                    pt = p; chosenCodec = beam::VideoCodec::H264; matched = true; break;
                }
            }
            if (!matched) {
                for (int p : desc.payloadTypes()) {
                    const auto* rm = desc.rtpMap(p);
                    if (rm && (rm->format == "H264" || rm->format == "h264")) { pt = p; break; }
                }
            }
            const uint32_t ssrc = 42;
            desc.setDirection(rtc::Description::Direction::SendOnly);
            desc.addSSRC(ssrc, "beam-video", "beam-video-s", "beam-video");
            tr->setDescription(desc);

            sess->video = tr;
            sess->rtpCfg = std::make_shared<rtc::RtpPacketizationConfig>(
                ssrc, "beam-video", static_cast<uint8_t>(pt), rtc::H264RtpPacketizer::defaultClockRate);
            std::shared_ptr<rtc::RtpPacketizer> packetizer;
            if (chosenCodec == beam::VideoCodec::AV1) {
                packetizer = std::make_shared<rtc::AV1RtpPacketizer>(
                    rtc::AV1RtpPacketizer::Packetization::Obu, sess->rtpCfg);
            } else if (chosenCodec == beam::VideoCodec::HEVC) {
                packetizer = std::make_shared<rtc::H265RtpPacketizer>(
                    rtc::H265RtpPacketizer::Separator::StartSequence, sess->rtpCfg);
            } else {
                packetizer = std::make_shared<rtc::H264RtpPacketizer>(
                    rtc::H264RtpPacketizer::Separator::StartSequence, sess->rtpCfg);
            }
            auto srReporter = std::make_shared<rtc::RtcpSrReporter>(sess->rtpCfg);
            auto nackResponder = std::make_shared<rtc::RtcpNackResponder>(1024);
            auto pliHandler = std::make_shared<rtc::PliHandler>([sess]() {
                sess->forceIdr.store(true, std::memory_order_release);
            });
            packetizer->addToChain(srReporter);
            packetizer->addToChain(nackResponder);
            packetizer->addToChain(pliHandler);
            tr->setMediaHandler(packetizer);

            if (g_wantCodec.exchange(static_cast<uint8_t>(chosenCodec), std::memory_order_acq_rel) != static_cast<uint8_t>(chosenCodec)) {
                g_reconfigEncoder.store(true, std::memory_order_release);
            }

            tr->onOpen([sess, pt, chosenCodec]() {
                wakeDisplay();
                sess->forceIdr.store(true, std::memory_order_release);
                sess->open.store(true, std::memory_order_release);
                g_stats.streaming.store(true, std::memory_order_release);
                std::printf("[beam-engine] video track open (%s pt=%d)\n", beam::codecName(chosenCodec), pt);
                std::fflush(stdout);
            });
            tr->onClosed([sess]() {
                sess->open.store(false, std::memory_order_release);
                std::lock_guard<std::mutex> lk(g_sessMu);
                if (g_sess == sess) {
                    g_stats.streaming.store(false, std::memory_order_release);
                    g_wantDispRestore.store(true, std::memory_order_release);
                }
                std::printf("[beam-engine] video track closed\n");
                std::fflush(stdout);
            });
        } else if (desc.type() == "audio") {
            int pt = 111;
            for (int p : desc.payloadTypes()) {
                const auto* rm = desc.rtpMap(p);
                if (rm && (rm->format == "opus" || rm->format == "OPUS")) { pt = p; break; }
            }
            const uint32_t ssrc = 43;
            desc.setDirection(rtc::Description::Direction::SendOnly);
            desc.addSSRC(ssrc, "beam-audio", "beam-audio-s", "beam-audio");
            tr->setDescription(desc);

            sess->audio = tr;
            sess->audioRtpCfg = std::make_shared<rtc::RtpPacketizationConfig>(
                ssrc, "beam-audio", static_cast<uint8_t>(pt), rtc::OpusRtpPacketizer::DefaultClockRate);
            auto packetizer = std::make_shared<rtc::OpusRtpPacketizer>(sess->audioRtpCfg);
            auto srReporter = std::make_shared<rtc::RtcpSrReporter>(sess->audioRtpCfg);
            packetizer->addToChain(srReporter);
            tr->setMediaHandler(packetizer);

            tr->onOpen([sess, pt]() {
                sess->audioOpen.store(true, std::memory_order_release);
                std::printf("[beam-engine] audio track open (Opus pt=%d)\n", pt);
                std::fflush(stdout);
            });
            tr->onClosed([sess]() {
                sess->audioOpen.store(false, std::memory_order_release);
            });
        }
    });

    sess->pc->onDataChannel([sess](std::shared_ptr<rtc::DataChannel> dc) {
        const bool isFast = (dc->label() == "input-fast");
        if (!isFast) {
            std::lock_guard<std::mutex> lk(sess->dcMu);
            sess->dc = dc;
        }
        dc->onOpen([label = dc->label()]() {
            std::printf("[beam-engine] datachannel open (%s)\n", label.c_str());
            std::fflush(stdout);
        });
        if (!isFast) {
            dc->onClosed([]() {
                beam::releaseAllModifiers();
                beam::releaseAllGamepads();
            });
        }
        dc->onMessage([dc](rtc::message_variant msg) {
            if (auto* bin = std::get_if<rtc::binary>(&msg)) {
                const auto* p = reinterpret_cast<const uint8_t*>(bin->data());
                const size_t n = bin->size();
                if (n == 9 && p[0] == 6) {
                    if (dc->isOpen()) dc->send(*bin);
                    return;
                }
                if (n >= 2 && p[0] == 8 && (n - 1) <= 64 * 1024) {
                    std::string txt(reinterpret_cast<const char*>(p + 1), n - 1);
                    if (beam::setClipboardUtf8(txt)) {
                        g_ignoreClipSeq.store(GetClipboardSequenceNumber(), std::memory_order_release);
                    }
                    return;
                }
                if (n == 2 && p[0] == 9) {
                    g_wantMonitor.store(static_cast<int>(p[1]), std::memory_order_release);
                    return;
                }
                if ((n == 7 || n == 11) && p[0] == 10) {
                    uint16_t reqFps = 0;
                    uint32_t reqKbps = 0;
                    std::memcpy(&reqFps, p + 1, 2);
                    std::memcpy(&reqKbps, p + 3, 4);
                    if (reqFps >= 15 && reqFps <= 144) g_wantFps.store(reqFps, std::memory_order_release);
                    if (reqKbps >= 1000 && reqKbps <= 60000) g_wantBitrateKbps.store(reqKbps, std::memory_order_release);
                    if (n == 11) {
                        uint16_t maxW = 0, maxH = 0;
                        std::memcpy(&maxW, p + 7, 2);
                        std::memcpy(&maxH, p + 9, 2);
                        g_wantMaxW.store(maxW, std::memory_order_release);
                        g_wantMaxH.store(maxH, std::memory_order_release);
                    }
                    g_reconfigEncoder.store(true, std::memory_order_release);
                    return;
                }
                if (n == 5 && p[0] == 12) {
                    uint16_t dw = 0, dh = 0;
                    std::memcpy(&dw, p + 1, 2);
                    std::memcpy(&dh, p + 3, 2);
                    g_wantDispW.store(dw, std::memory_order_release);
                    g_wantDispH.store(dh, std::memory_order_release);
                    g_wantDispChange.store(true, std::memory_order_release);
                    return;
                }
                if (n == 14 && p[0] == 14) {
                    beam::handleGamepadPacket(p, n);
                    return;
                }
                beam::handleInputPacket(p, n);
            }
        });
    });

    auto gathered = std::make_shared<std::atomic<bool>>(false);
    sess->pc->onGatheringStateChange([gathered](rtc::PeerConnection::GatheringState st) {
        if (st == rtc::PeerConnection::GatheringState::Complete) {
            gathered->store(true, std::memory_order_release);
        }
    });

    try {
        sess->pc->setRemoteDescription(rtc::Description(offerSdp, rtc::Description::Type::Offer));
        sess->pc->setLocalDescription(rtc::Description::Type::Answer);
    } catch (const std::exception& ex) {
        std::fprintf(stderr, "[beam-engine] bad SDP offer: %s\n", ex.what());
        return {};
    }

    for (int i = 0; i < 400 && !gathered->load(std::memory_order_acquire); ++i) {
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
    }

    auto local = sess->pc->localDescription();
    if (!local) return {};

    {
        std::lock_guard<std::mutex> lk(g_sessMu);
        if (g_sess && g_sess->pc) {
            g_sess->open.store(false);
            g_sess->audioOpen.store(false);
            {
                std::lock_guard<std::mutex> dlk(g_sess->dcMu);
                if (g_sess->dc && g_sess->dc->isOpen()) {
                    rtc::binary handoff(1);
                    handoff[0] = static_cast<std::byte>(11);
                    try { g_sess->dc->send(handoff); } catch (...) {}
                }
            }
            g_sess->pc->close();
            beam::releaseAllModifiers();
        }
        g_sess = sess;
    }
    return std::string(*local);
}

static void captureLoop(int initialMonitor, uint32_t fps, uint32_t bitrateMbps) {
    SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_HIGHEST);
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    beam::DxgiCapture cap;
    std::unique_ptr<beam::IVideoEncoder> enc;
    std::string err;
    uint32_t curFps = fps > 0 ? fps : 60;
    uint32_t curBitrateBps = (bitrateMbps > 0 ? bitrateMbps : 20) * 1000000U;

    auto initEncoder = [&]() -> bool {
        enc.reset();
        const auto wantCodec = static_cast<beam::VideoCodec>(g_wantCodec.load(std::memory_order_acquire));
        enc = beam::createVideoEncoder(cap.device(), cap.sharedTexture(),
                                       cap.width(), cap.height(), curFps, curBitrateBps, err, wantCodec);
        if (!enc) {
            std::fprintf(stderr, "[beam-engine] Encoder init failed: %s\n", err.c_str());
            return false;
        }
        g_stats.width.store(cap.width());
        g_stats.height.store(cap.height());
        {
            static bool probed = false;
            std::vector<beam::VideoCodec> codecs;
            if (!probed) {
                codecs = beam::probeSupportedCodecs(cap.device());
                probed = true;
            }
            std::lock_guard<std::mutex> lk(g_stats.metaMu);
            g_stats.encoderName = enc->name();
            g_stats.monitors = cap.listMonitors();
            g_stats.activeMonitor = cap.monitorIndex();
            if (!codecs.empty()) g_stats.supportedCodecs = std::move(codecs);
        }
        std::printf("[beam-engine] Capture + %s ready: monitor %d (%ux%u @ %u fps, %.1f Mbps)\n",
                    enc->name(), cap.monitorIndex(), cap.width(), cap.height(), curFps, curBitrateBps / 1e6);
        std::fflush(stdout);
        return true;
    };

    auto initAll = [&](int monIdx) -> bool {
        enc.reset();
        if (!cap.init(monIdx, err)) {
            std::fprintf(stderr, "[beam-engine] DXGI init failed: %s\n", err.c_str());
            return false;
        }
        return initEncoder();
    };

    while (g_running.load() && !initAll(initialMonitor)) {
        std::this_thread::sleep_for(std::chrono::seconds(2));
    }

    const int64_t tStartUs = beam::nowUs();
    int64_t lastEncodeWallUs = 0;
    int64_t nextFrameUs = 0;
    uint64_t frameCount = 0;
    int consecEncodeFails = 0;
    DWORD lastClipSeq = GetClipboardSequenceNumber();
    DWORD pendingClipSeq = 0;
    int64_t pendingClipAtUs = 0;
    int pendingClipRetries = 0;

    while (g_running.load(std::memory_order_acquire)) {
        if (g_wantDispRestore.exchange(false, std::memory_order_acq_rel)) {
            cap.restoreDisplayMode();
        }
        if (g_wantDispChange.exchange(false, std::memory_order_acq_rel)) {
            uint32_t dw = g_wantDispW.load(std::memory_order_acquire);
            uint32_t dh = g_wantDispH.load(std::memory_order_acquire);
            enc.reset();
            cap.setDisplayMode(dw, dh);
            std::this_thread::sleep_for(std::chrono::milliseconds(150));
            if (initAll(cap.monitorIndex())) {
                std::lock_guard<std::mutex> lk(g_sessMu);
                if (g_sess) g_sess->forceIdr.store(true, std::memory_order_release);
            }
        }
        int wantMon = g_wantMonitor.exchange(-1, std::memory_order_acq_rel);
        if (wantMon >= 0 && wantMon != cap.monitorIndex()) {
            initAll(wantMon);
        }
        if (g_reconfigEncoder.exchange(false, std::memory_order_acq_rel)) {
            uint32_t wf = g_wantFps.load(std::memory_order_acquire);
            uint32_t wb = g_wantBitrateKbps.load(std::memory_order_acquire);
            uint32_t mw = g_wantMaxW.load(std::memory_order_acquire);
            uint32_t mh = g_wantMaxH.load(std::memory_order_acquire);
            uint32_t nextFps = (wf >= 15 && wf <= 144) ? wf : curFps;
            uint32_t nextBps = (wb >= 1000 && wb <= 60000) ? (wb * 1000U) : curBitrateBps;
            // Release encoder BEFORE resizing copyTex_ so NVENC unregisters the old texture cleanly.
            enc.reset();
            cap.setTargetBounds(mw, mh);
            curFps = nextFps;
            curBitrateBps = nextBps;
            if (initEncoder()) {
                std::lock_guard<std::mutex> lk(g_sessMu);
                if (g_sess) g_sess->forceIdr.store(true, std::memory_order_release);
            }
        }

        std::shared_ptr<ActiveSession> sess;
        {
            std::lock_guard<std::mutex> lk(g_sessMu);
            sess = g_sess;
        }
        if (!sess || !sess->open.load(std::memory_order_acquire)) {
            std::this_thread::sleep_for(std::chrono::milliseconds(20));
            continue;
        }

        // Fixed-cadence FPS pacing so 144Hz+ monitors don't overrun CBR without drifting below target FPS.
        const int64_t frameIntervalUs = 1000000LL / static_cast<int64_t>(curFps);
        const int64_t nowBefore = beam::nowUs();
        if (!sess->forceIdr.load(std::memory_order_acquire) && nextFrameUs > nowBefore + 500) {
            int64_t waitMs = (nextFrameUs - nowBefore) / 1000;
            if (waitMs > 0) std::this_thread::sleep_for(std::chrono::milliseconds(waitMs));
            continue;
        }
        if (nextFrameUs == 0 || nowBefore - nextFrameUs > frameIntervalUs * 2) {
            nextFrameUs = nowBefore + frameIntervalUs;
        } else {
            nextFrameUs += frameIntervalUs;
        }

        // Push host clipboard changes to browser over DataChannel (type 8)
        // Debounce by 35ms and retry if the copying app still holds OpenClipboard().
        DWORD clipSeq = GetClipboardSequenceNumber();
        if (clipSeq != lastClipSeq && clipSeq != pendingClipSeq) {
            if (clipSeq == g_ignoreClipSeq.load(std::memory_order_acquire)) {
                lastClipSeq = clipSeq;
                pendingClipSeq = 0;
            } else {
                pendingClipSeq = clipSeq;
                pendingClipAtUs = nowBefore + 35000;
                pendingClipRetries = 6;
            }
        }
        if (pendingClipSeq != 0 && nowBefore >= pendingClipAtUs) {
            std::string txt;
            if (beam::tryGetClipboardUtf8(txt)) {
                lastClipSeq = pendingClipSeq;
                pendingClipSeq = 0;
                if (!txt.empty() && txt.size() <= 64 * 1024) {
                    std::shared_ptr<rtc::DataChannel> dc;
                    { std::lock_guard<std::mutex> lk(sess->dcMu); dc = sess->dc; }
                    if (dc && dc->isOpen()) {
                        rtc::binary b(1 + txt.size());
                        b[0] = static_cast<std::byte>(8);
                        std::memcpy(b.data() + 1, txt.data(), txt.size());
                        try { dc->send(b); } catch (...) {}
                    }
                }
            } else if (--pendingClipRetries > 0) {
                pendingClipAtUs = nowBefore + 35000;
            } else {
                lastClipSeq = pendingClipSeq;
                pendingClipSeq = 0;
            }
        }

        beam::CapturedFrame cf{};
        if (!cap.acquire(16, cf, err)) {
            {
                std::lock_guard<std::mutex> lk(g_stats.metaMu);
                g_stats.lastError = err;
            }
            wakeDisplay();
            // Release encoder before full DXGI re-init so NVENC unregisters the old texture cleanly.
            enc.reset();
            std::this_thread::sleep_for(std::chrono::milliseconds(150));
            if (initAll(cap.monitorIndex())) {
                consecEncodeFails = 0;
                sess->forceIdr.store(true, std::memory_order_release);
            }
            continue;
        }
        if (cf.reinitialized) {
            if (!initEncoder()) {
                std::this_thread::sleep_for(std::chrono::milliseconds(150));
                continue;
            }
            consecEncodeFails = 0;
            sess->forceIdr.store(true, std::memory_order_release);
            continue;
        }

        const bool wantIdr = sess->forceIdr.exchange(false, std::memory_order_acq_rel);
        const int64_t now = beam::nowUs();
        if (!cf.updated && !wantIdr && (now - lastEncodeWallUs) < 250000) {
            continue;
        }
        if (!cf.texture) continue;
        if (!enc) {
            if (!initEncoder()) {
                std::this_thread::sleep_for(std::chrono::milliseconds(150));
                continue;
            }
            consecEncodeFails = 0;
            sess->forceIdr.store(true, std::memory_order_release);
            continue;
        }

        beam::EncodedFrame ef{};
        if (!enc->encode(cf.captureUs, wantIdr, ef, err)) {
            std::lock_guard<std::mutex> lk(g_stats.metaMu);
            g_stats.lastError = err;
            if (++consecEncodeFails >= 5) {
                consecEncodeFails = 0;
                enc.reset();
                if (initAll(cap.monitorIndex())) {
                    sess->forceIdr.store(true, std::memory_order_release);
                }
            }
            continue;
        }
        consecEncodeFails = 0;
        {
            std::lock_guard<std::mutex> lk(g_stats.metaMu);
            if (!g_stats.lastError.empty()) g_stats.lastError.clear();
        }
        lastEncodeWallUs = beam::nowUs();

        if (sess->video && sess->video->isOpen() && !ef.annexB.empty()) {
            const double elapsedSec = static_cast<double>(ef.captureUs - tStartUs) / 1e6;
            sess->rtpCfg->timestamp = sess->rtpCfg->startTimestamp +
                                      sess->rtpCfg->secondsToTimestamp(elapsedSec);
            rtc::binary payload(ef.annexB.size());
            std::memcpy(payload.data(), ef.annexB.data(), ef.annexB.size());
            try { sess->video->send(payload); } catch (...) {}

            g_stats.lastEncodeUs.store(static_cast<uint32_t>(ef.encodeUs));
            g_stats.lastFrameBytes.store(static_cast<uint32_t>(ef.annexB.size()));
            g_stats.framesSent.fetch_add(1);

            if ((++frameCount % 15) == 0) {
                std::shared_ptr<rtc::DataChannel> dc;
                { std::lock_guard<std::mutex> lk(sess->dcMu); dc = sess->dc; }
                if (dc && dc->isOpen()) {
                    uint8_t pkt[13];
                    pkt[0] = 7;
                    const uint32_t encUs = static_cast<uint32_t>(ef.encodeUs);
                    const uint32_t bytes = static_cast<uint32_t>(ef.annexB.size());
                    const uint32_t w = cap.width();
                    std::memcpy(pkt + 1, &encUs, 4);
                    std::memcpy(pkt + 5, &bytes, 4);
                    std::memcpy(pkt + 9, &w, 4);
                    rtc::binary b(sizeof(pkt));
                    std::memcpy(b.data(), pkt, sizeof(pkt));
                    try { dc->send(b); } catch (...) {}
                }
            }
        }
    }
}

} // namespace

int main(int argc, char** argv) {
    uint16_t port = 47810;
    std::string bindAddr = "127.0.0.1";
    std::string webDir = "web";
    std::string stunUrl = "stun:stun.cloudflare.com:3478";
    int monitorIdx = 0;
    uint32_t fps = 60;
    uint32_t bitrateMbps = 25;

    for (int i = 1; i < argc; ++i) {
        std::string a = argv[i];
        auto next = [&]() -> std::string { return (i + 1 < argc) ? argv[++i] : ""; };
        if (a == "--port") port = static_cast<uint16_t>(std::atoi(next().c_str()));
        else if (a == "--bind") bindAddr = next();
        else if (a == "--web") webDir = next();
        else if (a == "--stun") stunUrl = next();
        else if (a == "--monitor") monitorIdx = std::atoi(next().c_str());
        else if (a == "--fps") fps = static_cast<uint32_t>(std::atoi(next().c_str()));
        else if (a == "--bitrate") bitrateMbps = static_cast<uint32_t>(std::atoi(next().c_str()));
        else if (a == "--agent") g_agentExe = next();
        else if (a == "--dir") g_agentDir = next();
    }

    if (const char* lt = std::getenv("BEAM_LOCAL_TOKEN")) g_localToken = lt;

    timeBeginPeriod(1);
    SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);

    WSADATA wsa{};
    WSAStartup(MAKEWORD(2, 2), &wsa);

    std::thread capThread(captureLoop, monitorIdx, fps, bitrateMbps);

    beam::WasapiOpusCapture audioCap;
    audioCap.start([](const uint8_t* data, size_t len) {
        std::shared_ptr<ActiveSession> sess;
        {
            std::lock_guard<std::mutex> lk(g_sessMu);
            sess = g_sess;
        }
        if (!sess || !sess->audioOpen.load(std::memory_order_acquire) || !sess->audio || !sess->audio->isOpen()) return;
        sess->audioTimestamp += 960; // 20ms @ 48kHz
        sess->audioRtpCfg->timestamp = sess->audioRtpCfg->startTimestamp + sess->audioTimestamp;
        rtc::binary pkt(len);
        std::memcpy(pkt.data(), data, len);
        try { sess->audio->send(pkt); } catch (...) {}
    });

    SOCKET srv = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    int yes = 1;
    setsockopt(srv, SOL_SOCKET, SO_REUSEADDR, reinterpret_cast<const char*>(&yes), sizeof(yes));
    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_port = htons(port);
    inet_pton(AF_INET, bindAddr.c_str(), &addr.sin_addr);
    if (bind(srv, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) != 0 || listen(srv, 16) != 0) {
        std::fprintf(stderr, "[beam-engine] failed to listen on %s:%u\n", bindAddr.c_str(), port);
        audioCap.stop();
        g_running.store(false);
        capThread.join();
        return 1;
    }

    std::printf("[beam-engine] listening on http://%s:%u (web=%s)\n", bindAddr.c_str(), port, webDir.c_str());
    std::fflush(stdout);

    while (g_running.load()) {
        SOCKET cli = accept(srv, nullptr, nullptr);
        if (cli == INVALID_SOCKET) break;
        std::thread([cli, webDir, stunUrl]() {
            DWORD tv = 5000;
            setsockopt(cli, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&tv), sizeof(tv));
            std::string req;
            char buf[4096];
            size_t headerEnd = std::string::npos;
            size_t contentLen = 0;
            while (req.size() < 160 * 1024) {
                int n = recv(cli, buf, sizeof(buf), 0);
                if (n <= 0) break;
                req.append(buf, n);
                if (headerEnd == std::string::npos) {
                    headerEnd = req.find("\r\n\r\n");
                    if (headerEnd != std::string::npos) {
                        std::string hdrs = req.substr(0, headerEnd);
                        auto clPos = hdrs.find("Content-Length:");
                        if (clPos == std::string::npos) clPos = hdrs.find("content-length:");
                        if (clPos != std::string::npos) {
                            contentLen = std::strtoul(hdrs.c_str() + clPos + 15, nullptr, 10);
                            if (contentLen > 128 * 1024) { sendHttp(cli, 413, "Payload Too Large", "text/plain", "too large"); closesocket(cli); return; }
                        }
                    }
                }
                if (headerEnd != std::string::npos && req.size() >= headerEnd + 4 + contentLen) break;
            }
            if (headerEnd != std::string::npos) {
                std::string hdrs = req.substr(0, headerEnd);
                if (!g_localToken.empty()) {
                    std::string expect = "Bearer " + g_localToken;
                    if (hdrs.find(expect) == std::string::npos) {
                        sendHttp(cli, 401, "Unauthorized", "text/plain", "unauthorized");
                        closesocket(cli);
                        return;
                    }
                }
                std::istringstream rl(req.substr(0, req.find("\r\n")));
                std::string method, path;
                rl >> method >> path;
                std::string body = req.substr(headerEnd + 4, contentLen);

                if (method == "GET" && (path == "/" || path == "/index.html")) {
                    std::string html = readFileStr(webDir + "/index.html");
                    if (html.empty()) sendHttp(cli, 404, "Not Found", "text/plain", "web/index.html not found");
                    else sendHttp(cli, 200, "OK", "text/html; charset=utf-8", html);
                } else if (method == "GET" && path == "/api/stats") {
                    std::string encName, lastErr;
                    std::vector<beam::MonitorInfo> mons;
                    std::vector<beam::VideoCodec> codecs;
                    int activeMon = 0;
                    {
                        std::lock_guard<std::mutex> lk(g_stats.metaMu);
                        encName = g_stats.encoderName;
                        lastErr = g_stats.lastError;
                        mons = g_stats.monitors;
                        codecs = g_stats.supportedCodecs;
                        activeMon = g_stats.activeMonitor;
                    }
                    std::ostringstream ss;
                    ss << "{\"width\":" << g_stats.width.load()
                       << ",\"height\":" << g_stats.height.load()
                       << ",\"encoder\":\"" << jsonEsc(encName) << "\""
                       << ",\"lastError\":\"" << jsonEsc(lastErr) << "\""
                       << ",\"encodeUs\":" << g_stats.lastEncodeUs.load()
                       << ",\"frameBytes\":" << g_stats.lastFrameBytes.load()
                       << ",\"framesSent\":" << g_stats.framesSent.load()
                       << ",\"streaming\":" << (g_stats.streaming.load() ? "true" : "false")
                       << ",\"monitor\":" << activeMon
                       << ",\"codecs\":[";
                    for (size_t i = 0; i < codecs.size(); ++i) {
                        if (i) ss << ",";
                        ss << "\"" << beam::codecName(codecs[i]) << "\"";
                    }
                    ss << "],\"monitors\":[";
                    for (size_t i = 0; i < mons.size(); ++i) {
                        if (i) ss << ",";
                        ss << "{\"index\":" << mons[i].index
                           << ",\"name\":\"" << jsonEsc(mons[i].name) << "\""
                           << ",\"width\":" << mons[i].width
                           << ",\"height\":" << mons[i].height << "}";
                    }
                    ss << "]}";
                    sendHttp(cli, 200, "OK", "application/json", ss.str());
                } else if (method == "POST" && path == "/api/offer") {
                    std::string ans = handleOffer(body, stunUrl);
                    if (ans.empty()) sendHttp(cli, 500, "Error", "text/plain", "SDP answer failed");
                    else sendHttp(cli, 200, "OK", "application/sdp", ans);
                } else {
                    sendHttp(cli, 404, "Not Found", "text/plain", "not found");
                }
            }
            closesocket(cli);
        }).detach();
    }

    closesocket(srv);
    audioCap.stop();
    g_running.store(false);
    capThread.join();
    timeEndPeriod(1);
    WSACleanup();
    return 0;
}
