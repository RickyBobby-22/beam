#pragma once
#include "video_encoder.hpp"

namespace beam {

// Windows Media Foundation H.264 encoder: covers AMD AMF, Intel QuickSync (HW MFT),
// and Microsoft's built-in software H.264 MFT on GPU-less VMs.
class MfH264Encoder final : public IVideoEncoder {
public:
    MfH264Encoder() = default;
    ~MfH264Encoder() override;

    bool init(ID3D11Device* device, ID3D11Texture2D* inputTex,
              uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
              std::string& err) override;
    void shutdown() override;
    bool encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) override;
    const char* name() const override { return isHardware_ ? "mf-hw" : "mf-sw"; }

private:
    struct Impl;
    Impl* impl_ = nullptr;
    bool isHardware_ = false;
};

} // namespace beam
