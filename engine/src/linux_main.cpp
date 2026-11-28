// beam-engine (Linux, experimental): X11 capture -> FFmpeg (h264_nvenc / h264_vaapi / libx264) -> libdatachannel WebRTC + XTest input.
// Uses the exact same HTTP signaling (/api/offer, /api/stats) and binary DataChannel input protocol as the Windows engine.
#include <rtc/rtc.hpp>

#include <X11/Xlib.h>
#include <X11/Xutil.h>
#include <X11/extensions/XTest.h>
#include <X11/keysym.h>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/imgutils.h>
#include <libavutil/opt.h>
#include <libswscale/swscale.h>
}

#include <arpa/inet.h>
#include <netinet/in.h>
#include <sys/socket.h>
#include <unistd.h>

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

int64_t nowUs() {
    using namespace std::chrono;
    return duration_cast<microseconds>(steady_clock::now().time_since_epoch()).count();
}

struct ActiveSession {
    std::shared_ptr<rtc::PeerConnection> pc;
    std::shared_ptr<rtc::Track> video;
    std::shared_ptr<rtc::DataChannel> dc;
    std::shared_ptr<rtc::RtpPacketizationConfig> rtpCfg;
    std::atomic<bool> open{false};
    std::atomic<bool> forceIdr{true};
};

std::mutex g_sessMu;
std::shared_ptr<ActiveSession> g_sess;
std::atomic<bool> g_running{true};
std::atomic<uint32_t> g_width{0}, g_height{0}, g_encodeUs{0}, g_frameBytes{0};
std::atomic<uint64_t> g_framesSent{0};
std::atomic<bool> g_streaming{false};
std::string g_encoderName = "init";
std::mutex g_x11Mu;
Display* g_dpy = nullptr;

// Minimal Set-1 scancode -> X11 evdev keycode (+8 offset on Linux Xorg)
static void handleLinuxInput(const uint8_t* data, size_t len) {
    if (!data || len < 1) return;
    std::lock_guard<std::mutex> lk(g_x11Mu);
    if (!g_dpy) return;
    const int sw = static_cast<int>(g_width.load());
    const int sh = static_cast<int>(g_height.load());
    auto rdU16 = [](const uint8_t* p) -> uint16_t { return static_cast<uint16_t>(p[0] | (p[1] << 8)); };
    auto rdI16 = [&](const uint8_t* p) -> int16_t { return static_cast<int16_t>(rdU16(p)); };

    switch (data[0]) {
    case 1: // abs mouse
        if (len == 5 && sw > 0 && sh > 0) {
            int x = static_cast<int>((static_cast<uint32_t>(rdU16(data + 1)) * sw) / 65535);
            int y = static_cast<int>((static_cast<uint32_t>(rdU16(data + 3)) * sh) / 65535);
            XTestFakeMotionEvent(g_dpy, -1, x, y, CurrentTime);
            XFlush(g_dpy);
        }
        break;
    case 2: // rel mouse
        if (len == 5) {
            XTestFakeRelativeMotionEvent(g_dpy, rdI16(data + 1), rdI16(data + 3), CurrentTime);
            XFlush(g_dpy);
        }
        break;
    case 3: // mouse button (0=L, 1=M, 2=R -> X11 1, 2, 3)
        if (len == 3 && data[1] <= 2) {
            unsigned int btn = data[1] == 0 ? 1 : (data[1] == 1 ? 2 : 3);
            XTestFakeButtonEvent(g_dpy, btn, data[2] ? True : False, CurrentTime);
            XFlush(g_dpy);
        }
        break;
    case 4: // wheel
        if (len == 5) {
            int16_t dy = rdI16(data + 3);
            if (dy != 0) {
                unsigned int btn = dy > 0 ? 4 : 5;
                XTestFakeButtonEvent(g_dpy, btn, True, CurrentTime);
                XTestFakeButtonEvent(g_dpy, btn, False, CurrentTime);
                XFlush(g_dpy);
            }
        }
        break;
    case 5: // key scancode (evdev keycode = set1 scancode + 8 for standard keys)
        if (len == 5) {
            uint16_t sc = rdU16(data + 1);
            unsigned int kc = sc + 8;
            if (kc >= 8 && kc < 255) {
                XTestFakeKeyEvent(g_dpy, kc, data[3] ? True : False, CurrentTime);
                XFlush(g_dpy);
            }
        }
        break;
    }
}

static std::string readFileStr(const std::string& p) {
    std::ifstream f(p, std::ios::binary);
    if (!f) return {};
    std::ostringstream ss;
    ss << f.rdbuf();
    return ss.str();
}

static void sendHttp(int fd, int code, const char* status, const char* ctype, const std::string& body) {
    std::ostringstream hdr;
    hdr << "HTTP/1.1 " << code << " " << status << "\r\n"
        << "Content-Type: " << ctype << "\r\n"
        << "Content-Length: " << body.size() << "\r\n"
        << "Cache-Control: no-store\r\n"
        << "Connection: close\r\n\r\n";
    std::string h = hdr.str();
    (void)send(fd, h.data(), h.size(), 0);
    if (!body.empty()) (void)send(fd, body.data(), body.size(), 0);
}

static std::string handleOffer(const std::string& offerSdp, const std::string& stunUrl) {
    rtc::Configuration cfg;
    if (!stunUrl.empty()) cfg.iceServers.emplace_back(stunUrl);
    cfg.disableAutoNegotiation = true;

    auto sess = std::make_shared<ActiveSession>();
    sess->pc = std::make_shared<rtc::PeerConnection>(cfg);

    sess->pc->onTrack([sess](std::shared_ptr<rtc::Track> tr) {
        auto desc = tr->description();
        if (desc.type() != "video") return;
        int pt = 96;
        for (int p : desc.payloadTypes()) {
            const auto* rm = desc.rtpMap(p);
            if (rm && (rm->format == "H264" || rm->format == "h264")) { pt = p; break; }
        }
        const uint32_t ssrc = 42;
        desc.setDirection(rtc::Description::Direction::SendOnly);
        desc.addSSRC(ssrc, "beam-video", "beam-stream");
        tr->setDescription(desc);

        sess->video = tr;
        sess->rtpCfg = std::make_shared<rtc::RtpPacketizationConfig>(
            ssrc, "beam-video", static_cast<uint8_t>(pt), rtc::H264RtpPacketizer::defaultClockRate);
        auto packetizer = std::make_shared<rtc::H264RtpPacketizer>(
            rtc::H264RtpPacketizer::Separator::StartSequence, sess->rtpCfg);
        auto srReporter = std::make_shared<rtc::RtcpSrReporter>(sess->rtpCfg);
        auto pliHandler = std::make_shared<rtc::PliHandler>([sess]() {
            sess->forceIdr.store(true, std::memory_order_release);
        });
        packetizer->addToChain(srReporter);
        packetizer->addToChain(pliHandler);
        tr->setMediaHandler(packetizer);

        tr->onOpen([sess]() {
            sess->forceIdr.store(true, std::memory_order_release);
            sess->open.store(true, std::memory_order_release);
            g_streaming.store(true, std::memory_order_release);
        });
        tr->onClosed([sess]() {
            sess->open.store(false, std::memory_order_release);
            g_streaming.store(false, std::memory_order_release);
        });
    });

    sess->pc->onDataChannel([sess](std::shared_ptr<rtc::DataChannel> dc) {
        sess->dc = dc;
        dc->onMessage([dc](rtc::message_variant msg) {
            if (auto* bin = std::get_if<rtc::binary>(&msg)) {
                const auto* p = reinterpret_cast<const uint8_t*>(bin->data());
                const size_t n = bin->size();
                if (n == 9 && p[0] == 6) {
                    if (dc->isOpen()) dc->send(*bin);
                    return;
                }
                handleLinuxInput(p, n);
            }
        });
    });

    auto gathered = std::make_shared<std::atomic<bool>>(false);
    sess->pc->onGatheringStateChange([gathered](rtc::PeerConnection::GatheringState st) {
        if (st == rtc::PeerConnection::GatheringState::Complete) gathered->store(true);
    });

    try {
        sess->pc->setRemoteDescription(rtc::Description(offerSdp, rtc::Description::Type::Offer));
        sess->pc->setLocalDescription(rtc::Description::Type::Answer);
    } catch (const std::exception& ex) {
        std::fprintf(stderr, "[beam-engine-linux] bad SDP offer: %s\n", ex.what());
        return {};
    }
    for (int i = 0; i < 400 && !gathered->load(); ++i) std::this_thread::sleep_for(std::chrono::milliseconds(10));

    auto local = sess->pc->localDescription();
    if (!local) return {};
    {
        std::lock_guard<std::mutex> lk(g_sessMu);
        if (g_sess && g_sess->pc) { g_sess->open.store(false); g_sess->pc->close(); }
        g_sess = sess;
    }
    return std::string(*local);
}

static AVCodecContext* openBestH264Encoder(int w, int h, int fps, int bitrateMbps, std::string& chosen) {
    const char* candidates[] = {"h264_nvenc", "libx264"};
    for (const char* name : candidates) {
        const AVCodec* codec = avcodec_find_encoder_by_name(name);
        if (!codec) continue;
        AVCodecContext* ctx = avcodec_alloc_context3(codec);
        ctx->width = w & ~1;
        ctx->height = h & ~1;
        ctx->time_base = {1, fps};
        ctx->framerate = {fps, 1};
        ctx->pix_fmt = AV_PIX_FMT_YUV420P;
        ctx->bit_rate = static_cast<int64_t>(bitrateMbps) * 1000000LL;
        ctx->max_b_frames = 0;
        ctx->gop_size = fps * 10;
        if (std::strcmp(name, "h264_nvenc") == 0) {
            av_opt_set(ctx->priv_data, "preset", "p1", 0);
            av_opt_set(ctx->priv_data, "tune", "ull", 0);
            av_opt_set(ctx->priv_data, "zerolatency", "1", 0);
        } else {
            av_opt_set(ctx->priv_data, "preset", "ultrafast", 0);
            av_opt_set(ctx->priv_data, "tune", "zerolatency", 0);
            av_opt_set(ctx->priv_data, "x264-params", "repeat-headers=1", 0);
        }
        if (avcodec_open2(ctx, codec, nullptr) == 0) {
            chosen = name;
            return ctx;
        }
        avcodec_free_context(&ctx);
    }
    return nullptr;
}

static void captureLoop(uint32_t fps, uint32_t bitrateMbps) {
    XInitThreads();
    Display* dpy = XOpenDisplay(nullptr);
    if (!dpy) {
        std::fprintf(stderr, "[beam-engine-linux] XOpenDisplay failed (set DISPLAY, e.g. DISPLAY=:0)\n");
        return;
    }
    {
        std::lock_guard<std::mutex> lk(g_x11Mu);
        g_dpy = dpy;
    }
    Window root = DefaultRootWindow(dpy);
    XWindowAttributes attr{};
    XGetWindowAttributes(dpy, root, &attr);
    const int w = attr.width & ~1, h = attr.height & ~1;
    g_width.store(w);
    g_height.store(h);

    AVCodecContext* enc = openBestH264Encoder(w, h, static_cast<int>(fps), static_cast<int>(bitrateMbps), g_encoderName);
    if (!enc) {
        std::fprintf(stderr, "[beam-engine-linux] no H.264 encoder available (install libx264/ffmpeg)\n");
        return;
    }
    std::printf("[beam-engine-linux] (experimental) X11 + %s ready: %dx%d @ %u fps\n", g_encoderName.c_str(), w, h, fps);
    std::fflush(stdout);

    SwsContext* sws = sws_getContext(w, h, AV_PIX_FMT_BGRA, w, h, AV_PIX_FMT_YUV420P, SWS_FAST_BILINEAR, nullptr, nullptr, nullptr);
    AVFrame* frame = av_frame_alloc();
    frame->format = AV_PIX_FMT_YUV420P;
    frame->width = w;
    frame->height = h;
    av_frame_get_buffer(frame, 32);
    AVPacket* pkt = av_packet_alloc();

    const int64_t tStartUs = nowUs();
    int64_t pts = 0;
    const int64_t frameIntervalUs = 1000000LL / (fps > 0 ? fps : 60);

    while (g_running.load()) {
        std::shared_ptr<ActiveSession> sess;
        {
            std::lock_guard<std::mutex> lk(g_sessMu);
            sess = g_sess;
        }
        if (!sess || !sess->open.load()) {
            std::this_thread::sleep_for(std::chrono::milliseconds(20));
            continue;
        }
        const int64_t t0 = nowUs();
        XImage* img = nullptr;
        {
            std::lock_guard<std::mutex> lk(g_x11Mu);
            img = XGetImage(dpy, root, 0, 0, w, h, AllPlanes, ZPixmap);
        }
        if (!img) {
            std::this_thread::sleep_for(std::chrono::milliseconds(50));
            continue;
        }
        const uint8_t* srcSlice[1] = {reinterpret_cast<const uint8_t*>(img->data)};
        int srcStride[1] = {img->bytes_per_line};
        av_frame_make_writable(frame);
        sws_scale(sws, srcSlice, srcStride, 0, h, frame->data, frame->linesize);
        XDestroyImage(img);

        frame->pts = pts++;
        frame->pict_type = sess->forceIdr.exchange(false) ? AV_PICTURE_TYPE_I : AV_PICTURE_TYPE_NONE;

        if (avcodec_send_frame(enc, frame) == 0) {
            while (avcodec_receive_packet(enc, pkt) == 0) {
                if (sess->video && sess->video->isOpen() && pkt->size > 0) {
                    const double elapsedSec = static_cast<double>(t0 - tStartUs) / 1e6;
                    sess->rtpCfg->timestamp = sess->rtpCfg->startTimestamp + sess->rtpCfg->secondsToTimestamp(elapsedSec);
                    rtc::binary payload(pkt->size);
                    std::memcpy(payload.data(), pkt->data, pkt->size);
                    try { sess->video->send(payload); } catch (...) {}
                    g_encodeUs.store(static_cast<uint32_t>(nowUs() - t0));
                    g_frameBytes.store(static_cast<uint32_t>(pkt->size));
                    g_framesSent.fetch_add(1);
                }
                av_packet_unref(pkt);
            }
        }
        const int64_t spent = nowUs() - t0;
        if (spent < frameIntervalUs) {
            std::this_thread::sleep_for(std::chrono::microseconds(frameIntervalUs - spent));
        }
    }

    av_packet_free(&pkt);
    av_frame_free(&frame);
    sws_freeContext(sws);
    avcodec_free_context(&enc);
    XCloseDisplay(dpy);
}

} // namespace

int main(int argc, char** argv) {
    uint16_t port = 47810;
    std::string bindAddr = "127.0.0.1";
    std::string webDir = "web";
    std::string stunUrl = "stun:stun.cloudflare.com:3478";
    uint32_t fps = 60, bitrateMbps = 20;

    for (int i = 1; i < argc; ++i) {
        std::string a = argv[i];
        auto next = [&]() -> std::string { return (i + 1 < argc) ? argv[++i] : ""; };
        if (a == "--port") port = static_cast<uint16_t>(std::atoi(next().c_str()));
        else if (a == "--bind") bindAddr = next();
        else if (a == "--web") webDir = next();
        else if (a == "--stun") stunUrl = next();
        else if (a == "--fps") fps = static_cast<uint32_t>(std::atoi(next().c_str()));
        else if (a == "--bitrate") bitrateMbps = static_cast<uint32_t>(std::atoi(next().c_str()));
    }

    std::thread capThread(captureLoop, fps, bitrateMbps);

    int srv = socket(AF_INET, SOCK_STREAM, 0);
    int yes = 1;
    setsockopt(srv, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));
    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_port = htons(port);
    inet_pton(AF_INET, bindAddr.c_str(), &addr.sin_addr);
    if (bind(srv, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) != 0 || listen(srv, 16) != 0) {
        std::fprintf(stderr, "[beam-engine-linux] failed to listen on %s:%u\n", bindAddr.c_str(), port);
        g_running.store(false);
        capThread.join();
        return 1;
    }

    std::printf("[beam-engine-linux] listening on http://%s:%u\n", bindAddr.c_str(), port);
    std::fflush(stdout);

    while (g_running.load()) {
        int cli = accept(srv, nullptr, nullptr);
        if (cli < 0) break;
        std::thread([cli, webDir, stunUrl]() {
            std::string req;
            char buf[4096];
            size_t headerEnd = std::string::npos, contentLen = 0;
            while (req.size() < 256 * 1024) {
                ssize_t n = recv(cli, buf, sizeof(buf), 0);
                if (n <= 0) break;
                req.append(buf, n);
                if (headerEnd == std::string::npos) {
                    headerEnd = req.find("\r\n\r\n");
                    if (headerEnd != std::string::npos) {
                        std::string hdrs = req.substr(0, headerEnd);
                        auto clPos = hdrs.find("Content-Length:");
                        if (clPos == std::string::npos) clPos = hdrs.find("content-length:");
                        if (clPos != std::string::npos) contentLen = std::strtoul(hdrs.c_str() + clPos + 15, nullptr, 10);
                    }
                }
                if (headerEnd != std::string::npos && req.size() >= headerEnd + 4 + contentLen) break;
            }
            if (headerEnd != std::string::npos) {
                std::istringstream rl(req.substr(0, req.find("\r\n")));
                std::string method, path;
                rl >> method >> path;
                std::string body = req.substr(headerEnd + 4, contentLen);
                if (method == "GET" && (path == "/" || path == "/index.html")) {
                    std::string html = readFileStr(webDir + "/index.html");
                    sendHttp(cli, html.empty() ? 404 : 200, html.empty() ? "Not Found" : "OK", "text/html; charset=utf-8", html);
                } else if (method == "GET" && path == "/api/stats") {
                    char j[256];
                    std::snprintf(j, sizeof(j),
                        "{\"width\":%u,\"height\":%u,\"encoder\":\"%s\",\"encodeUs\":%u,\"frameBytes\":%u,\"framesSent\":%llu,\"streaming\":%s}",
                        g_width.load(), g_height.load(), g_encoderName.c_str(), g_encodeUs.load(),
                        g_frameBytes.load(), static_cast<unsigned long long>(g_framesSent.load()),
                        g_streaming.load() ? "true" : "false");
                    sendHttp(cli, 200, "OK", "application/json", j);
                } else if (method == "POST" && path == "/api/offer") {
                    std::string ans = handleOffer(body, stunUrl);
                    sendHttp(cli, ans.empty() ? 500 : 200, ans.empty() ? "Error" : "OK", "application/sdp", ans);
                } else {
                    sendHttp(cli, 404, "Not Found", "text/plain", "not found");
                }
            }
            close(cli);
        }).detach();
    }
    close(srv);
    g_running.store(false);
    capThread.join();
    return 0;
}
