#include "mf_encoder.hpp"
#include "nvenc_encoder.hpp"
#include "dxgi_capture.hpp"

#include <windows.h>
#include <initguid.h>
#include <strmif.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mferror.h>
#include <codecapi.h>
#include <cstdio>
#include <cstring>

namespace beam {

struct MfH264Encoder::Impl {
    bool mfStarted = false;
    IMFTransform* mft = nullptr;
    ICodecAPI* codecApi = nullptr;
    ID3D11Device* dev = nullptr;
    ID3D11DeviceContext* ctx = nullptr;
    ID3D11Texture2D* inputTex = nullptr;
    ID3D11Texture2D* staging = nullptr;
    uint32_t width = 0;
    uint32_t height = 0;
    uint32_t fps = 60;
    uint64_t frameIdx = 0;
    std::vector<uint8_t> nv12;
    std::vector<uint8_t> outBuf;
    bool outputProvidesSamples = false;
    DWORD outputMinSize = 0;
};

MfH264Encoder::~MfH264Encoder() {
    shutdown();
}

void MfH264Encoder::shutdown() {
    if (!impl_) return;
    if (impl_->mft) {
        impl_->mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
        impl_->mft->Release();
        impl_->mft = nullptr;
    }
    if (impl_->codecApi) { impl_->codecApi->Release(); impl_->codecApi = nullptr; }
    if (impl_->staging) { impl_->staging->Release(); impl_->staging = nullptr; }
    if (impl_->ctx) { impl_->ctx->Release(); impl_->ctx = nullptr; }
    if (impl_->mfStarted) { MFShutdown(); impl_->mfStarted = false; }
    delete impl_;
    impl_ = nullptr;
}

static void bgraToNv12(const uint8_t* bgra, uint32_t srcPitch, uint8_t* nv12, uint32_t w, uint32_t h) {
    uint8_t* yPlane = nv12;
    uint8_t* uvPlane = nv12 + static_cast<size_t>(w) * h;
    for (uint32_t y = 0; y < h; ++y) {
        const uint8_t* row = bgra + static_cast<size_t>(y) * srcPitch;
        uint8_t* yRow = yPlane + static_cast<size_t>(y) * w;
        for (uint32_t x = 0; x < w; ++x) {
            const int b = row[x * 4 + 0], g = row[x * 4 + 1], r = row[x * 4 + 2];
            int Y = ((66 * r + 129 * g + 25 * b + 128) >> 8) + 16;
            yRow[x] = static_cast<uint8_t>(Y < 0 ? 0 : (Y > 255 ? 255 : Y));
        }
        if ((y & 1) == 0 && (y + 1) < h) {
            const uint8_t* row2 = bgra + static_cast<size_t>(y + 1) * srcPitch;
            uint8_t* uvRow = uvPlane + static_cast<size_t>(y >> 1) * w;
            for (uint32_t x = 0; x + 1 < w; x += 2) {
                const int b = (row[x*4] + row[(x+1)*4] + row2[x*4] + row2[(x+1)*4]) >> 2;
                const int g = (row[x*4+1] + row[(x+1)*4+1] + row2[x*4+1] + row2[(x+1)*4+1]) >> 2;
                const int r = (row[x*4+2] + row[(x+1)*4+2] + row2[x*4+2] + row2[(x+1)*4+2]) >> 2;
                int U = ((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128;
                int V = ((112 * r - 94 * g - 18 * b + 128) >> 8) + 128;
                uvRow[x + 0] = static_cast<uint8_t>(U < 0 ? 0 : (U > 255 ? 255 : U));
                uvRow[x + 1] = static_cast<uint8_t>(V < 0 ? 0 : (V > 255 ? 255 : V));
            }
        }
    }
}

bool MfH264Encoder::init(ID3D11Device* device, ID3D11Texture2D* inputTex,
                         uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
                         std::string& err) {
    shutdown();
    impl_ = new Impl();
    impl_->dev = device;
    device->GetImmediateContext(&impl_->ctx);
    impl_->inputTex = inputTex;
    impl_->width = width & ~1U;
    impl_->height = height & ~1U;
    impl_->fps = fps > 0 ? fps : 60;

    if (FAILED(MFStartup(MF_VERSION, MFSTARTUP_LITE))) {
        err = "MFStartup failed";
        shutdown();
        return false;
    }
    impl_->mfStarted = true;

    MFT_REGISTER_TYPE_INFO outInfo{MFMediaType_Video, MFVideoFormat_H264};
    // Try hardware encoders first (AMD/Intel), then fall back to synchronous software MFT (GPU-less VMs) if HW fails.
    auto tryEnumAndConfigure = [&](UINT32 flags, bool hw) -> bool {
        IMFActivate** acts = nullptr;
        UINT32 count = 0;
        HRESULT hr = MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, flags, nullptr, &outInfo, &acts, &count);
        if (FAILED(hr) || count == 0 || !acts) {
            if (acts) CoTaskMemFree(acts);
            return false;
        }
        bool ok = false;
        for (UINT32 i = 0; i < count && !ok; ++i) {
            IMFTransform* cand = nullptr;
            if (FAILED(acts[i]->ActivateObject(__uuidof(IMFTransform), reinterpret_cast<void**>(&cand))) || !cand) continue;
            // Unlock async MFTs if required (common for AMD AMF / Intel QSV HW MFTs).
            IMFAttributes* attrs = nullptr;
            if (SUCCEEDED(cand->GetAttributes(&attrs)) && attrs) {
                UINT32 isAsync = 0;
                if (SUCCEEDED(attrs->GetUINT32(MF_TRANSFORM_ASYNC, &isAsync)) && isAsync) {
                    attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE);
                }
                attrs->Release();
            }
            ICodecAPI* capi = nullptr;
            static constexpr GUID kIID_ICodecAPI = {0x901db4c7, 0x31ce, 0x41a2, {0x85, 0xdc, 0x8f, 0xa0, 0xbf, 0x41, 0xb8, 0xda}};
            if (SUCCEEDED(cand->QueryInterface(kIID_ICodecAPI, reinterpret_cast<void**>(&capi)))) {
                VARIANT v{};
                v.vt = VT_BOOL; v.boolVal = VARIANT_TRUE;
                capi->SetValue(&CODECAPI_AVLowLatencyMode, &v);
                v.vt = VT_UI4; v.ulVal = eAVEncCommonRateControlMode_CBR;
                capi->SetValue(&CODECAPI_AVEncCommonRateControlMode, &v);
                v.vt = VT_UI4; v.ulVal = bitrateBps;
                capi->SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v);
                v.vt = VT_UI4; v.ulVal = 0;
                capi->SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &v);
            }
            IMFMediaType* outType = nullptr;
            MFCreateMediaType(&outType);
            outType->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
            outType->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_H264);
            outType->SetUINT32(MF_MT_AVG_BITRATE, bitrateBps);
            outType->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
            outType->SetUINT32(MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_Base);
            MFSetAttributeSize(outType, MF_MT_FRAME_SIZE, impl_->width, impl_->height);
            MFSetAttributeRatio(outType, MF_MT_FRAME_RATE, impl_->fps, 1);
            MFSetAttributeRatio(outType, MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
            HRESULT hrOut = cand->SetOutputType(0, outType, 0);
            outType->Release();

            IMFMediaType* inType = nullptr;
            HRESULT hrIn = E_FAIL;
            if (SUCCEEDED(hrOut)) {
                MFCreateMediaType(&inType);
                inType->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
                inType->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
                inType->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
                MFSetAttributeSize(inType, MF_MT_FRAME_SIZE, impl_->width, impl_->height);
                MFSetAttributeRatio(inType, MF_MT_FRAME_RATE, impl_->fps, 1);
                MFSetAttributeRatio(inType, MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
                hrIn = cand->SetInputType(0, inType, 0);
                inType->Release();
            }
            if (SUCCEEDED(hrOut) && SUCCEEDED(hrIn)) {
                impl_->mft = cand;
                impl_->codecApi = capi;
                isHardware_ = hw;
                ok = true;
            } else {
                if (capi) capi->Release();
                cand->Release();
            }
        }
        for (UINT32 i = 0; i < count; ++i) acts[i]->Release();
        CoTaskMemFree(acts);
        return ok;
    };

    if (!tryEnumAndConfigure(MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER, true) &&
        !tryEnumAndConfigure(MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER, false)) {
        err = "No working Media Foundation H.264 encoder found";
        shutdown();
        return false;
    }

    MFT_OUTPUT_STREAM_INFO osi{};
    if (SUCCEEDED(impl_->mft->GetOutputStreamInfo(0, &osi))) {
        impl_->outputProvidesSamples = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;
        impl_->outputMinSize = osi.cbSize > 0 ? osi.cbSize : (1024 * 1024);
    }

    impl_->mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    impl_->mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);

    D3D11_TEXTURE2D_DESC td{};
    inputTex->GetDesc(&td);
    td.Usage = D3D11_USAGE_STAGING;
    td.BindFlags = 0;
    td.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    td.MiscFlags = 0;
    if (FAILED(device->CreateTexture2D(&td, nullptr, &impl_->staging))) {
        err = "CreateTexture2D(staging) failed";
        shutdown();
        return false;
    }
    impl_->nv12.resize(static_cast<size_t>(impl_->width) * impl_->height * 3 / 2);
    return true;
}

bool MfH264Encoder::encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) {
    out = {};
    out.captureUs = captureUs;
    if (!impl_ || !impl_->mft) { err = "MF encoder not initialized"; return false; }

    const int64_t t0 = nowUs();

    if (forceIdr && impl_->codecApi) {
        VARIANT v{}; v.vt = VT_UI4; v.ulVal = 1;
        impl_->codecApi->SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &v);
    }

    impl_->ctx->CopyResource(impl_->staging, impl_->inputTex);
    D3D11_MAPPED_SUBRESOURCE mapped{};
    if (FAILED(impl_->ctx->Map(impl_->staging, 0, D3D11_MAP_READ, 0, &mapped))) {
        err = "staging Map failed";
        return false;
    }
    bgraToNv12(static_cast<const uint8_t*>(mapped.pData), mapped.RowPitch,
               impl_->nv12.data(), impl_->width, impl_->height);
    impl_->ctx->Unmap(impl_->staging, 0);

    IMFMediaBuffer* inBuf = nullptr;
    MFCreateMemoryBuffer(static_cast<DWORD>(impl_->nv12.size()), &inBuf);
    BYTE* dst = nullptr;
    inBuf->Lock(&dst, nullptr, nullptr);
    std::memcpy(dst, impl_->nv12.data(), impl_->nv12.size());
    inBuf->Unlock();
    inBuf->SetCurrentLength(static_cast<DWORD>(impl_->nv12.size()));

    IMFSample* inSample = nullptr;
    MFCreateSample(&inSample);
    inSample->AddBuffer(inBuf);
    const LONGLONG dur100ns = 10000000LL / impl_->fps;
    inSample->SetSampleTime(static_cast<LONGLONG>(impl_->frameIdx++) * dur100ns);
    inSample->SetSampleDuration(dur100ns);
    inBuf->Release();

    HRESULT hr = impl_->mft->ProcessInput(0, inSample, 0);
    inSample->Release();
    if (FAILED(hr) && hr != MF_E_NOTACCEPTING) {
        err = "MFT ProcessInput failed";
        return false;
    }

    MFT_OUTPUT_DATA_BUFFER odb{};
    IMFSample* outSample = nullptr;
    if (!impl_->outputProvidesSamples) {
        MFCreateSample(&outSample);
        IMFMediaBuffer* ob = nullptr;
        MFCreateMemoryBuffer(impl_->outputMinSize, &ob);
        outSample->AddBuffer(ob);
        ob->Release();
        odb.pSample = outSample;
    }

    DWORD status = 0;
    hr = impl_->mft->ProcessOutput(0, 1, &odb, &status);
    if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
        if (outSample) outSample->Release();
        out.encodeUs = nowUs() - t0;
        return true;
    }
    if (SUCCEEDED(hr) && odb.pSample) {
        IMFMediaBuffer* contig = nullptr;
        if (SUCCEEDED(odb.pSample->ConvertToContiguousBuffer(&contig))) {
            BYTE* ptr = nullptr;
            DWORD len = 0;
            if (SUCCEEDED(contig->Lock(&ptr, nullptr, &len)) && len > 0) {
                out.annexB.assign(ptr, ptr + len);
                contig->Unlock();
            }
            contig->Release();
        }
        UINT32 cleanPoint = 0;
        if (SUCCEEDED(odb.pSample->GetUINT32(MFSampleExtension_CleanPoint, &cleanPoint))) {
            out.isIdr = (cleanPoint != 0);
        }
        if (odb.pSample) odb.pSample->Release();
    } else if (outSample) {
        outSample->Release();
    }
    if (odb.pEvents) odb.pEvents->Release();

    out.encodeUs = nowUs() - t0;
    return true;
}

std::vector<VideoCodec> probeSupportedCodecs(ID3D11Device* device) {
    auto list = NvencEncoder::probeCodecs(device);
    bool hasH264 = false;
    for (auto c : list) if (c == VideoCodec::H264) hasH264 = true;
    if (!hasH264) list.insert(list.begin(), VideoCodec::H264);
    return list;
}

std::unique_ptr<IVideoEncoder> createVideoEncoder(
    ID3D11Device* device, ID3D11Texture2D* inputTex,
    uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
    std::string& err, VideoCodec codec) {
    std::string nvErr;
    auto nv = std::make_unique<NvencEncoder>(codec);
    if (nv->init(device, inputTex, width, height, fps, bitrateBps, nvErr)) {
        return nv;
    }
    if (codec != VideoCodec::H264) {
        std::fprintf(stderr, "[beam-engine] NVENC %s unavailable (%s); falling back to H.264...\n",
                     codecName(codec), nvErr.c_str());
        auto nv264 = std::make_unique<NvencEncoder>(VideoCodec::H264);
        std::string nv264Err;
        if (nv264->init(device, inputTex, width, height, fps, bitrateBps, nv264Err)) {
            return nv264;
        }
        nvErr = nv264Err;
    }
    std::fprintf(stderr, "[beam-engine] NVENC unavailable (%s); trying Media Foundation H.264...\n", nvErr.c_str());
    std::string mfErr;
    auto mf = std::make_unique<MfH264Encoder>();
    if (mf->init(device, inputTex, width, height, fps, bitrateBps, mfErr)) {
        return mf;
    }
    err = "NVENC: " + nvErr + " | MF: " + mfErr;
    return nullptr;
}

} // namespace beam
