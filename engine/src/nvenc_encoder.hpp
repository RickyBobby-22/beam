#pragma once
#include "video_encoder.hpp"

namespace beam {

class NvencEncoder final : public IVideoEncoder {
public:
    explicit NvencEncoder(VideoCodec codec = VideoCodec::H264) : codec_(codec) {}
    ~NvencEncoder() override;

    bool init(ID3D11Device* device, ID3D11Texture2D* inputTex,
              uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
              std::string& err) override;
    void shutdown() override;
    bool encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) override;
    const char* name() const override {
        switch (codec_) {
        case VideoCodec::HEVC: return "nvenc-hevc";
        case VideoCodec::AV1:  return "nvenc-av1";
        default:               return "nvenc-h264";
        }
    }
    VideoCodec codec() const override { return codec_; }

    static std::vector<VideoCodec> probeCodecs(ID3D11Device* device);

private:
    struct Impl;
    Impl* impl_ = nullptr;
    VideoCodec codec_ = VideoCodec::H264;
};

} // namespace beam
