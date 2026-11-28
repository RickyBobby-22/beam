#include "dxgi_capture.hpp"
#include "win_desktop.hpp"
#include <d3d11_4.h>
#include <cstdio>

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
    shutdown();
}

void DxgiCapture::releaseDuplication() {
    if (dup_) { dup_->Release(); dup_ = nullptr; }
    if (copyTex_) { copyTex_->Release(); copyTex_ = nullptr; }
}

void DxgiCapture::shutdown() {
    releaseDuplication();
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
    for (UINT a = 0; factory->EnumAdapters1(a, &adapter) != DXGI_ERROR_NOT_FOUND; ++a) {
        IDXGIOutput* output = nullptr;
        for (UINT o = 0; adapter->EnumOutputs(o, &output) != DXGI_ERROR_NOT_FOUND; ++o) {
            DXGI_OUTPUT_DESC d{};
            if (SUCCEEDED(output->GetDesc(&d)) && d.AttachedToDesktop) {
                char nm[64] = "";
                WideCharToMultiByte(CP_UTF8, 0, d.DeviceName, -1, nm, sizeof(nm) - 1, nullptr, nullptr);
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
    for (UINT a = 0; factory->EnumAdapters1(a, &adapter) != DXGI_ERROR_NOT_FOUND; ++a) {
        IDXGIOutput* output = nullptr;
        for (UINT o = 0; adapter->EnumOutputs(o, &output) != DXGI_ERROR_NOT_FOUND; ++o) {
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

    hr = chosenOutput->QueryInterface(__uuidof(IDXGIOutput1), reinterpret_cast<void**>(&output1_));
    chosenOutput->Release();
    if (FAILED(hr)) {
        err = "QueryInterface(IDXGIOutput1) failed";
        return false;
    }

    return initDuplication(err);
}

bool DxgiCapture::switchMonitor(int monitorIndex, std::string& err) {
    return init(monitorIndex, err);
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
    width_ = desc.ModeDesc.Width;
    height_ = desc.ModeDesc.Height;

    D3D11_TEXTURE2D_DESC td{};
    td.Width = width_;
    td.Height = height_;
    td.MipLevels = 1;
    td.ArraySize = 1;
    td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    td.SampleDesc.Count = 1;
    td.Usage = D3D11_USAGE_DEFAULT;
    td.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
    hr = dev_->CreateTexture2D(&td, nullptr, &copyTex_);
    if (FAILED(hr)) {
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
        char buf[128];
        std::snprintf(buf, sizeof(buf), "AcquireNextFrame failed (0x%08lx)", static_cast<unsigned long>(hr));
        err = buf;
        return false;
    }

    ID3D11Texture2D* src = nullptr;
    hr = res->QueryInterface(__uuidof(ID3D11Texture2D), reinterpret_cast<void**>(&src));
    res->Release();
    if (SUCCEEDED(hr) && src) {
        ctx_->CopyResource(copyTex_, src);
        src->Release();
        out.texture = copyTex_;
        out.captureUs = nowUs();
        out.updated = true;
    }
    dup_->ReleaseFrame();
    return true;
}

} // namespace beam
