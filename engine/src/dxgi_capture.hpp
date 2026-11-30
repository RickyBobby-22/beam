#pragma once
#include <d3d11.h>
#include <dxgi1_2.h>
#include <cstdint>
#include <string>
#include <vector>

namespace beam {

struct MonitorInfo {
    int index = 0;
    std::string name;
    uint32_t width = 0;
    uint32_t height = 0;
};

struct CapturedFrame {
    ID3D11Texture2D* texture = nullptr; // owned by DxgiCapture (GPU-only)
    int64_t captureUs = 0;
    bool updated = false;
    bool reinitialized = false;         // true if resolution or texture changed (re-init encoder!)
};

class DxgiCapture {
public:
    DxgiCapture() = default;
    ~DxgiCapture();

    bool init(int monitorIndex, std::string& err);
    bool switchMonitor(int monitorIndex, std::string& err);
    bool setTargetBounds(uint32_t maxW, uint32_t maxH);
    bool setDisplayMode(uint32_t w, uint32_t h);
    void restoreDisplayMode();
    void shutdown();

    bool acquire(uint32_t timeoutMs, CapturedFrame& out, std::string& err);

    std::vector<MonitorInfo> listMonitors() const;
    int monitorIndex() const { return monitorIndex_; }
    ID3D11Device* device() const { return dev_; }
    ID3D11DeviceContext* context() const { return ctx_; }
    ID3D11Texture2D* sharedTexture() const { return copyTex_; }
    uint32_t width() const { return width_; }
    uint32_t height() const { return height_; }

private:
    bool initDuplication(std::string& err);
    bool rebuildOutputTarget();
    void releaseOutputTarget();
    void releaseDuplication();

    ID3D11Device* dev_ = nullptr;
    ID3D11DeviceContext* ctx_ = nullptr;
    ID3D11VideoDevice* vidDev_ = nullptr;
    ID3D11VideoContext* vidCtx_ = nullptr;
    ID3D11VideoProcessorEnumerator* vpEnum_ = nullptr;
    ID3D11VideoProcessor* vp_ = nullptr;
    ID3D11VideoProcessorOutputView* vpOutView_ = nullptr;
    IDXGIOutput1* output1_ = nullptr;
    IDXGIOutputDuplication* dup_ = nullptr;
    ID3D11Texture2D* copyTex_ = nullptr;
    int monitorIndex_ = 0;
    uint32_t srcWidth_ = 0;
    uint32_t srcHeight_ = 0;
    uint32_t maxWidth_ = 0;
    uint32_t maxHeight_ = 0;
    uint32_t width_ = 0;
    uint32_t height_ = 0;
    std::wstring deviceName_;
    DEVMODEW origMode_{};
    bool modeChanged_ = false;
};

int64_t nowUs();

} // namespace beam
