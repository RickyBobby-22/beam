#pragma once
#include <d3d11.h>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace beam {

enum class VideoCodec : uint8_t {
    H264 = 0,
    HEVC = 1,
    AV1  = 2,
};

inline const char* codecName(VideoCodec c) {
    switch (c) {
    case VideoCodec::HEVC: return "HEVC";
    case VideoCodec::AV1:  return "AV1";
    default:               return "H264";
    }
}

struct EncodedFrame {
    std::vector<uint8_t> annexB; // H.264/HEVC Annex-B NALUs or AV1 OBUs
    bool isIdr = false;
    int64_t captureUs = 0;
    int64_t encodeUs = 0;        // time spent inside encoder in microseconds
};

class IVideoEncoder {
public:
    virtual ~IVideoEncoder() = default;
    virtual bool init(ID3D11Device* device, ID3D11Texture2D* inputTex,
                      uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
                      std::string& err) = 0;
    virtual void shutdown() = 0;
    virtual bool encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) = 0;
    virtual const char* name() const = 0;
    virtual VideoCodec codec() const { return VideoCodec::H264; }
};

// Probes hardware codecs supported by this GPU (always includes H264 via MF fallback).
std::vector<VideoCodec> probeSupportedCodecs(ID3D11Device* device);

// Tries NVENC (zero-copy D3D11) first for the requested codec, then falls back to H.264 NVENC/MF.
std::unique_ptr<IVideoEncoder> createVideoEncoder(
    ID3D11Device* device, ID3D11Texture2D* inputTex,
    uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
    std::string& err, VideoCodec codec = VideoCodec::H264);

} // namespace beam
