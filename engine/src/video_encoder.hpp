#pragma once
#include <d3d11.h>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace beam {

struct EncodedFrame {
    std::vector<uint8_t> annexB; // H.264 Annex-B NALUs (SPS/PPS + slice on IDR)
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
};

// Tries NVENC (zero-copy D3D11) first, then Media Foundation H.264 (AMD/Intel HW -> Microsoft SW fallback).
std::unique_ptr<IVideoEncoder> createVideoEncoder(
    ID3D11Device* device, ID3D11Texture2D* inputTex,
    uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
    std::string& err);

} // namespace beam
