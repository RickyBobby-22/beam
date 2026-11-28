#pragma once
#include "video_encoder.hpp"

namespace beam {

class NvencEncoder final : public IVideoEncoder {
public:
    NvencEncoder() = default;
    ~NvencEncoder() override;

    bool init(ID3D11Device* device, ID3D11Texture2D* inputTex,
              uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
              std::string& err) override;
    void shutdown() override;
    bool encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) override;
    const char* name() const override { return "nvenc"; }

private:
    struct Impl;
    Impl* impl_ = nullptr;
};

} // namespace beam
