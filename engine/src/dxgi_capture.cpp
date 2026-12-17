#include "dxgi_capture.hpp"
#include "win_desktop.hpp"
#include <d3d11_4.h>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <cwchar>

namespace beam {

int64_t nowUs() {
    static LARGE_INTEGER freq = []() {
        LARGE_INTEGER f{};
        QueryPerformanceFrequency(&f);
        return f;
    }();
    LARGE_INTEGER t{};
    QueryPerformanceCounter(&t);
    return (t.QuadPart * 1000000LL) / freq.QuadPart;
}

DxgiCapture::~DxgiCapture() {
    restoreDisplayMode();
    shutdown();
}

void DxgiCapture::releaseOutputTarget() {
    if (vpOutView_) { vpOutView_->Release(); vpOutView_ = nullptr; }
    if (vp_) { vp_->Release(); vp_ = nullptr; }
    if (vpEnum_) { vpEnum_->Release(); vpEnum_ = nullptr; }
    if (copyTex_) { copyTex_->Release(); copyTex_ = nullptr; }
}

void DxgiCapture::releaseDuplication() {
    if (dup_) { dup_->Release(); dup_ = nullptr; }
    releaseOutputTarget();
}

void DxgiCapture::shutdown() {
    releaseDuplication();
    if (vidCtx_) { vidCtx_->Release(); vidCtx_ = nullptr; }
    if (vidDev_) { vidDev_->Release(); vidDev_ = nullptr; }
    if (output1_) { output1_->Release(); output1_ = nullptr; }
    if (ctx_) { ctx_->Release(); ctx_ = nullptr; }
    if (dev_) { dev_->Release(); dev_ = nullptr; }
}

std::vector<MonitorInfo> DxgiCapture::listMonitors() const {
    std::vector<MonitorInfo> out;
    IDXGIFactory1* factory = nullptr;
    if (FAILED(CreateDXGIFactory1(__uuidof(IDXGIFactory1), reinterpret_cast<void**>(&factory)))) return out;
    int idx = 0;
    IDXGIAdapter1* adapter = nullptr;
    for (UINT a = 0; SUCCEEDED(factory->EnumAdapters1(a, &adapter)) && adapter; ++a) {
        IDXGIOutput* output = nullptr;
        for (UINT o = 0; SUCCEEDED(adapter->EnumOutputs(o, &output)) && output; ++o) {
            DXGI_OUTPUT_DESC d{};
            if (SUCCEEDED(output->GetDesc(&d)) && d.AttachedToDesktop) {
                char nm[128] = "";
                DISPLAY_DEVICEW dd{};
                dd.cb = sizeof(dd);
                if (EnumDisplayDevicesW(d.DeviceName, 0, &dd, 0) && dd.DeviceString[0]) {
                    WideCharToMultiByte(CP_UTF8, 0, dd.DeviceString, -1, nm, sizeof(nm) - 1, nullptr, nullptr);
                }
                if (!nm[0] || std::strcmp(nm, "Generic PnP Monitor") == 0) {
                    DISPLAY_DEVICEW ad{};
                    ad.cb = sizeof(ad);
                    for (DWORD di = 0; EnumDisplayDevicesW(nullptr, di, &ad, 0); ++di) {
                        if (std::wcscmp(ad.DeviceName, d.DeviceName) == 0 && ad.DeviceString[0]) {
                            WideCharToMultiByte(CP_UTF8, 0, ad.DeviceString, -1, nm, sizeof(nm) - 1, nullptr, nullptr);
                            break;
                        }
                    }
                }
                MonitorInfo mi;
                mi.index = idx++;
                mi.name = nm[0] ? nm : ("Display " + std::to_string(mi.index + 1));
                mi.width = static_cast<uint32_t>(d.DesktopCoordinates.right - d.DesktopCoordinates.left);
                mi.height = static_cast<uint32_t>(d.DesktopCoordinates.bottom - d.DesktopCoordinates.top);
                out.push_back(mi);
            }
            output->Release();
        }
        adapter->Release();
    }
    factory->Release();
    return out;
}

bool DxgiCapture::init(int monitorIndex, std::string& err) {
    shutdown();
    syncThreadToInputDesktop();
    monitorIndex_ = monitorIndex < 0 ? 0 : monitorIndex;

    IDXGIFactory1* factory = nullptr;
    HRESULT hr = CreateDXGIFactory1(__uuidof(IDXGIFactory1), reinterpret_cast<void**>(&factory));
    if (FAILED(hr)) { err = "CreateDXGIFactory1 failed"; return false; }

    IDXGIAdapter1* chosenAdapter = nullptr;
    IDXGIOutput* chosenOutput = nullptr;
    int idx = 0;
    IDXGIAdapter1* adapter = nullptr;
    for (UINT a = 0; SUCCEEDED(factory->EnumAdapters1(a, &adapter)) && adapter; ++a) {
        IDXGIOutput* output = nullptr;
        for (UINT o = 0; SUCCEEDED(adapter->EnumOutputs(o, &output)) && output; ++o) {
            DXGI_OUTPUT_DESC d{};
            if (SUCCEEDED(output->GetDesc(&d)) && d.AttachedToDesktop) {
                if (idx == monitorIndex_ || !chosenOutput) {
                    if (chosenOutput) chosenOutput->Release();
                    if (chosenAdapter) chosenAdapter->Release();
                    chosenAdapter = adapter; chosenAdapter->AddRef();
                    chosenOutput = output;   chosenOutput->AddRef();
                    if (idx == monitorIndex_) { output->Release(); break; }
                }
                ++idx;
            }
            output->Release();
        }
        adapter->Release();
        if (chosenOutput && idx == monitorIndex_) break;
    }
    factory->Release();
    if (!chosenAdapter || !chosenOutput) {
        if (chosenAdapter) chosenAdapter->Release();
        err = "No active DXGI display output found";
        return false;
    }

    D3D_FEATURE_LEVEL fl = D3D_FEATURE_LEVEL_11_0;
    UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
    hr = D3D11CreateDevice(chosenAdapter, D3D_DRIVER_TYPE_UNKNOWN, nullptr, flags, &fl, 1,
                           D3D11_SDK_VERSION, &dev_, nullptr, &ctx_);
    chosenAdapter->Release();
    if (FAILED(hr)) {
        chosenOutput->Release();
        err = "D3D11CreateDevice failed";
        return false;
    }

    ID3D11Multithread* mt = nullptr;
    if (SUCCEEDED(dev_->QueryInterface(__uuidof(ID3D11Multithread), reinterpret_cast<void**>(&mt)))) {
        mt->SetMultithreadProtected(TRUE);
        mt->Release();
    }
    dev_->QueryInterface(__uuidof(ID3D11VideoDevice), reinterpret_cast<void**>(&vidDev_));
    ctx_->QueryInterface(__uuidof(ID3D11VideoContext), reinterpret_cast<void**>(&vidCtx_));

    DXGI_OUTPUT_DESC chosenDesc{};
    if (SUCCEEDED(chosenOutput->GetDesc(&chosenDesc))) {
        deviceName_ = chosenDesc.DeviceName;
    }

    hr = chosenOutput->QueryInterface(__uuidof(IDXGIOutput1), reinterpret_cast<void**>(&output1_));
    chosenOutput->Release();
    if (FAILED(hr)) {
        err = "QueryInterface(IDXGIOutput1) failed";
        return false;
    }

    return initDuplication(err);
}

bool DxgiCapture::setDisplayMode(uint32_t w, uint32_t h) {
    if (deviceName_.empty()) return false;
    if (w == 0 || h == 0) {
        restoreDisplayMode();
        return true;
    }
    if (!modeChanged_) {
        DEVMODEW cur{};
        cur.dmSize = sizeof(cur);
        if (EnumDisplaySettingsW(deviceName_.c_str(), ENUM_CURRENT_SETTINGS, &cur)) {
            origMode_ = cur;
        }
    }
    DEVMODEW best{};
    bool found = false;
    for (DWORD i = 0;; ++i) {
        DEVMODEW dm{};
        dm.dmSize = sizeof(dm);
        if (!EnumDisplaySettingsW(deviceName_.c_str(), i, &dm)) break;
        if (dm.dmPelsWidth == w && dm.dmPelsHeight == h && dm.dmBitsPerPel == 32) {
            if (!found || dm.dmDisplayFrequency > best.dmDisplayFrequency) {
                best = dm;
                found = true;
            }
        }
    }
    if (!found) {
        // Fall back to the closest supported 32bpp mode with matching aspect ratio (within ~4.5%).
        const double targetAr = static_cast<double>(w) / static_cast<double>(h);
        double bestScore = 1e18;
        for (DWORD i = 0;; ++i) {
            DEVMODEW dm{};
            dm.dmSize = sizeof(dm);
            if (!EnumDisplaySettingsW(deviceName_.c_str(), i, &dm)) break;
            if (dm.dmBitsPerPel != 32 || dm.dmPelsWidth < 640 || dm.dmPelsHeight < 360) continue;
            double ar = static_cast<double>(dm.dmPelsWidth) / static_cast<double>(dm.dmPelsHeight);
            double arDiff = (ar > targetAr) ? (ar - targetAr) / targetAr : (targetAr - ar) / targetAr;
            if (arDiff > 0.045) continue;
            double hDiff = std::abs(static_cast<double>(dm.dmPelsHeight) - static_cast<double>(h));
            double score = arDiff * 10000.0 + hDiff;
            if (!found || score < bestScore - 0.5 ||
                (std::abs(score - bestScore) <= 0.5 && dm.dmDisplayFrequency > best.dmDisplayFrequency)) {
                best = dm;
                bestScore = score;
                found = true;
            }
        }
    }
    if (!found) {
        std::fprintf(stderr, "[beam-engine] no supported display mode for %ux%u\n", w, h);
        return false;
    }
    best.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_BITSPERPEL | DM_DISPLAYFREQUENCY;
    LONG r = ChangeDisplaySettingsExW(deviceName_.c_str(), &best, nullptr, 0, nullptr);
    if (r != DISP_CHANGE_SUCCESSFUL) {
        std::fprintf(stderr, "[beam-engine] ChangeDisplaySettingsExW(%lux%lu) failed: %ld\n",
                     best.dmPelsWidth, best.dmPelsHeight, r);
        return false;
    }
    modeChanged_ = true;
    std::printf("[beam-engine] switched host display to %lux%lu @ %luHz (requested %ux%u)\n",
                best.dmPelsWidth, best.dmPelsHeight, best.dmDisplayFrequency, w, h);
    std::fflush(stdout);
    return true;
}

void DxgiCapture::restoreDisplayMode() {
    if (!modeChanged_ || deviceName_.empty() || origMode_.dmPelsWidth == 0) return;
    origMode_.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_BITSPERPEL | DM_DISPLAYFREQUENCY;
    ChangeDisplaySettingsExW(deviceName_.c_str(), &origMode_, nullptr, 0, nullptr);
    modeChanged_ = false;
    std::printf("[beam-engine] restored host display to %lux%lu @ %luHz\n",
                origMode_.dmPelsWidth, origMode_.dmPelsHeight, origMode_.dmDisplayFrequency);
    std::fflush(stdout);
}

bool DxgiCapture::switchMonitor(int monitorIndex, std::string& err) {
    return init(monitorIndex, err);
}

bool DxgiCapture::setTargetBounds(uint32_t maxW, uint32_t maxH) {
    maxWidth_ = maxW;
    maxHeight_ = maxH;
    if (!dev_ || !srcWidth_ || !srcHeight_) return false;
    uint32_t prevW = width_, prevH = height_;
    if (!rebuildOutputTarget()) return false;
    return width_ != prevW || height_ != prevH || !copyTex_;
}

bool DxgiCapture::rebuildOutputTarget() {
    releaseOutputTarget();
    uint32_t dstW = srcWidth_;
    uint32_t dstH = srcHeight_;
    if (maxWidth_ > 0 && maxHeight_ > 0 && (srcWidth_ > maxWidth_ || srcHeight_ > maxHeight_)) {
        double sx = static_cast<double>(maxWidth_) / static_cast<double>(srcWidth_);
        double sy = static_cast<double>(maxHeight_) / static_cast<double>(srcHeight_);
        double s = sx < sy ? sx : sy;
        dstW = static_cast<uint32_t>(srcWidth_ * s) & ~1U;
        dstH = static_cast<uint32_t>(srcHeight_ * s) & ~1U;
        if (dstW < 320) dstW = 320;
        if (dstH < 180) dstH = 180;
    }

    auto makeTex = [&](uint32_t w, uint32_t h) -> bool {
        D3D11_TEXTURE2D_DESC td{};
        td.Width = w;
        td.Height = h;
        td.MipLevels = 1;
        td.ArraySize = 1;
        td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        td.SampleDesc.Count = 1;
        td.Usage = D3D11_USAGE_DEFAULT;
        td.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
        return SUCCEEDED(dev_->CreateTexture2D(&td, nullptr, &copyTex_));
    };

    if ((dstW != srcWidth_ || dstH != srcHeight_) && vidDev_ && vidCtx_) {
        if (makeTex(dstW, dstH)) {
            D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd{};
            cd.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
            cd.InputWidth = srcWidth_;
            cd.InputHeight = srcHeight_;
            cd.OutputWidth = dstW;
            cd.OutputHeight = dstH;
            cd.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
            if (SUCCEEDED(vidDev_->CreateVideoProcessorEnumerator(&cd, &vpEnum_)) &&
                SUCCEEDED(vidDev_->CreateVideoProcessor(vpEnum_, 0, &vp_))) {
                D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ovd{};
                ovd.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
                ovd.Texture2D.MipSlice = 0;
                if (SUCCEEDED(vidDev_->CreateVideoProcessorOutputView(copyTex_, vpEnum_, &ovd, &vpOutView_))) {
                    RECT srcRect{0, 0, static_cast<LONG>(srcWidth_), static_cast<LONG>(srcHeight_)};
                    RECT dstRect{0, 0, static_cast<LONG>(dstW), static_cast<LONG>(dstH)};
                    vidCtx_->VideoProcessorSetStreamSourceRect(vp_, 0, TRUE, &srcRect);
                    vidCtx_->VideoProcessorSetStreamDestRect(vp_, 0, TRUE, &dstRect);
                    vidCtx_->VideoProcessorSetOutputTargetRect(vp_, TRUE, &dstRect);
                    width_ = dstW;
                    height_ = dstH;
                    return true;
                }
            }
            releaseOutputTarget();
        }
    }

    if (!makeTex(srcWidth_, srcHeight_)) return false;
    width_ = srcWidth_;
    height_ = srcHeight_;
    return true;
}

bool DxgiCapture::initDuplication(std::string& err) {
    releaseDuplication();
    if (!output1_ || !dev_) {
        return init(monitorIndex_, err);
    }
    syncThreadToInputDesktop();

    HRESULT hr = output1_->DuplicateOutput(dev_, &dup_);
    if (FAILED(hr)) {
        char buf[128];
        std::snprintf(buf, sizeof(buf), "DuplicateOutput failed (0x%08lx)", static_cast<unsigned long>(hr));
        err = buf;
        return false;
    }

    DXGI_OUTDUPL_DESC desc{};
    dup_->GetDesc(&desc);
    srcWidth_ = desc.ModeDesc.Width;
    srcHeight_ = desc.ModeDesc.Height;

    if (!rebuildOutputTarget()) {
        err = "CreateTexture2D for GPU copy failed";
        return false;
    }
    return true;
}

bool DxgiCapture::acquire(uint32_t timeoutMs, CapturedFrame& out, std::string& err) {
    out = {};
    if (syncThreadToInputDesktop() || !dup_) {
        if (!initDuplication(err)) return false;
        out.reinitialized = true;
    }

    DXGI_OUTDUPL_FRAME_INFO info{};
    IDXGIResource* res = nullptr;
    HRESULT hr = dup_->AcquireNextFrame(timeoutMs, &info, &res);
    if (hr == DXGI_ERROR_WAIT_TIMEOUT) {
        out.texture = copyTex_;
        out.captureUs = nowUs();
        out.updated = false;
        return true;
    }
    if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_INVALID_CALL || hr == E_ACCESSDENIED) {
        syncThreadToInputDesktop();
        if (!initDuplication(err)) return false;
        out.reinitialized = true;
        out.updated = false;
        return true;
    }
    if (FAILED(hr)) {
        releaseDuplication();
        char buf[128];
        std::snprintf(buf, sizeof(buf), "AcquireNextFrame failed (0x%08lx)", static_cast<unsigned long>(hr));
        err = buf;
        return false;
    }

    if (info.LastPresentTime.QuadPart == 0 && info.AccumulatedFrames == 0) {
        res->Release();
        dup_->ReleaseFrame();
        out.texture = copyTex_;
        out.captureUs = nowUs();
        out.updated = false;
        return true;
    }

    ID3D11Texture2D* src = nullptr;
    hr = res->QueryInterface(__uuidof(ID3D11Texture2D), reinterpret_cast<void**>(&src));
    res->Release();
    if (SUCCEEDED(hr) && src) {
        if (vp_ && vpOutView_ && vidDev_ && vidCtx_) {
            D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC ivd{};
            ivd.FourCC = 0;
            ivd.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
            ivd.Texture2D.MipSlice = 0;
            ivd.Texture2D.ArraySlice = 0;
            ID3D11VideoProcessorInputView* inView = nullptr;
            if (SUCCEEDED(vidDev_->CreateVideoProcessorInputView(src, vpEnum_, &ivd, &inView))) {
                D3D11_VIDEO_PROCESSOR_STREAM stream{};
                stream.Enable = TRUE;
                stream.pInputSurface = inView;
                vidCtx_->VideoProcessorBlt(vp_, vpOutView_, 0, 1, &stream);
                inView->Release();
            }
        } else {
            ctx_->CopyResource(copyTex_, src);
        }
        src->Release();
        out.texture = copyTex_;
        out.captureUs = nowUs();
        out.updated = true;
    }
    dup_->ReleaseFrame();
    return true;
}

} // namespace beam
