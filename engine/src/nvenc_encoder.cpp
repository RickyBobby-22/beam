#include "nvenc_encoder.hpp"
#include "dxgi_capture.hpp"
#include <windows.h>
#include <ffnvcodec/nvEncodeAPI.h>
#include <cstring>
#include <cstdio>

namespace beam {

struct NvencEncoder::Impl {
    HMODULE dll = nullptr;
    NV_ENCODE_API_FUNCTION_LIST api{};
    void* session = nullptr;
    NV_ENC_REGISTERED_PTR registeredRes = nullptr;
    NV_ENC_OUTPUT_PTR bitstreamBuf = nullptr;
    ID3D11Texture2D* inputTex = nullptr;
    uint32_t width = 0;
    uint32_t height = 0;
    uint32_t frameIdx = 0;
};

NvencEncoder::~NvencEncoder() {
    shutdown();
}

void NvencEncoder::shutdown() {
    if (!impl_) return;
    if (impl_->session) {
        if (impl_->bitstreamBuf) {
            impl_->api.nvEncDestroyBitstreamBuffer(impl_->session, impl_->bitstreamBuf);
            impl_->bitstreamBuf = nullptr;
        }
        if (impl_->registeredRes) {
            impl_->api.nvEncUnregisterResource(impl_->session, impl_->registeredRes);
            impl_->registeredRes = nullptr;
        }
        impl_->api.nvEncDestroyEncoder(impl_->session);
        impl_->session = nullptr;
    }
    if (impl_->dll) {
        FreeLibrary(impl_->dll);
        impl_->dll = nullptr;
    }
    delete impl_;
    impl_ = nullptr;
}

static std::string nvErr(const char* step, NVENCSTATUS st) {
    char buf[128];
    std::snprintf(buf, sizeof(buf), "%s failed (NVENCSTATUS=%d)", step, static_cast<int>(st));
    return buf;
}

static GUID codecGuid(VideoCodec c) {
    switch (c) {
    case VideoCodec::HEVC: return NV_ENC_CODEC_HEVC_GUID;
    case VideoCodec::AV1:  return NV_ENC_CODEC_AV1_GUID;
    default:               return NV_ENC_CODEC_H264_GUID;
    }
}

std::vector<VideoCodec> NvencEncoder::probeCodecs(ID3D11Device* device) {
    std::vector<VideoCodec> out;
    if (!device) return out;
    HMODULE dll = LoadLibraryA("nvEncodeAPI64.dll");
    if (!dll) return out;
    using CreateInstanceFn = NVENCSTATUS(NVENCAPI*)(NV_ENCODE_API_FUNCTION_LIST*);
    auto createInstance = reinterpret_cast<CreateInstanceFn>(
        GetProcAddress(dll, "NvEncodeAPICreateInstance"));
    if (!createInstance) { FreeLibrary(dll); return out; }
    NV_ENCODE_API_FUNCTION_LIST api{};
    api.version = NV_ENCODE_API_FUNCTION_LIST_VER;
    if (createInstance(&api) != NV_ENC_SUCCESS) { FreeLibrary(dll); return out; }
    NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS openParams{};
    openParams.version = NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS_VER;
    openParams.deviceType = NV_ENC_DEVICE_TYPE_DIRECTX;
    openParams.device = device;
    openParams.apiVersion = NVENCAPI_VERSION;
    void* sess = nullptr;
    if (api.nvEncOpenEncodeSessionEx(&openParams, &sess) == NV_ENC_SUCCESS && sess) {
        uint32_t count = 0;
        if (api.nvEncGetEncodeGUIDCount(sess, &count) == NV_ENC_SUCCESS && count > 0) {
            std::vector<GUID> guids(count);
            uint32_t got = 0;
            if (api.nvEncGetEncodeGUIDs(sess, guids.data(), count, &got) == NV_ENC_SUCCESS) {
                auto has = [&](const GUID& g) {
                    for (uint32_t i = 0; i < got; ++i) {
                        if (std::memcmp(&guids[i], &g, sizeof(GUID)) == 0) return true;
                    }
                    return false;
                };
                if (has(NV_ENC_CODEC_H264_GUID)) out.push_back(VideoCodec::H264);
                if (has(NV_ENC_CODEC_HEVC_GUID)) out.push_back(VideoCodec::HEVC);
                if (has(NV_ENC_CODEC_AV1_GUID))  out.push_back(VideoCodec::AV1);
            }
        }
        api.nvEncDestroyEncoder(sess);
    }
    FreeLibrary(dll);
    return out;
}

bool NvencEncoder::init(ID3D11Device* device, ID3D11Texture2D* inputTex,
                        uint32_t width, uint32_t height, uint32_t fps, uint32_t bitrateBps,
                        std::string& err) {
    shutdown();
    impl_ = new Impl();
    impl_->inputTex = inputTex;
    impl_->width = width & ~1U;
    impl_->height = height & ~1U;

    impl_->dll = LoadLibraryA("nvEncodeAPI64.dll");
    if (!impl_->dll) {
        err = "LoadLibraryA(nvEncodeAPI64.dll) failed — NVIDIA driver not found";
        shutdown();
        return false;
    }

    using CreateInstanceFn = NVENCSTATUS(NVENCAPI*)(NV_ENCODE_API_FUNCTION_LIST*);
    auto createInstance = reinterpret_cast<CreateInstanceFn>(
        GetProcAddress(impl_->dll, "NvEncodeAPICreateInstance"));
    if (!createInstance) {
        err = "NvEncodeAPICreateInstance symbol not found";
        shutdown();
        return false;
    }

    impl_->api.version = NV_ENCODE_API_FUNCTION_LIST_VER;
    NVENCSTATUS st = createInstance(&impl_->api);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("NvEncodeAPICreateInstance", st);
        shutdown();
        return false;
    }

    NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS openParams{};
    openParams.version = NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS_VER;
    openParams.deviceType = NV_ENC_DEVICE_TYPE_DIRECTX;
    openParams.device = device;
    openParams.apiVersion = NVENCAPI_VERSION;
    st = impl_->api.nvEncOpenEncodeSessionEx(&openParams, &impl_->session);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("nvEncOpenEncodeSessionEx", st);
        shutdown();
        return false;
    }

    const GUID encGuid = codecGuid(codec_);
    NV_ENC_PRESET_CONFIG presetCfg{};
    presetCfg.version = NV_ENC_PRESET_CONFIG_VER;
    presetCfg.presetCfg.version = NV_ENC_CONFIG_VER;
    st = impl_->api.nvEncGetEncodePresetConfigEx(
        impl_->session, encGuid, NV_ENC_PRESET_P1_GUID,
        NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY, &presetCfg);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("nvEncGetEncodePresetConfigEx", st);
        shutdown();
        return false;
    }

    NV_ENC_CONFIG cfg = presetCfg.presetCfg;
    cfg.version = NV_ENC_CONFIG_VER;
    cfg.gopLength = NVENC_INFINITE_GOPLENGTH;
    cfg.frameIntervalP = 1; // zero B-frames
    cfg.rcParams.rateControlMode = NV_ENC_PARAMS_RC_CBR;
    cfg.rcParams.averageBitRate = bitrateBps;
    cfg.rcParams.maxBitRate = bitrateBps;
    cfg.rcParams.vbvBufferSize = bitrateBps / (fps > 0 ? fps : 60);
    cfg.rcParams.vbvInitialDelay = cfg.rcParams.vbvBufferSize;
    cfg.rcParams.lowDelayKeyFrameScale = 1;
    cfg.rcParams.enableLookahead = 0;
    cfg.rcParams.zeroReorderDelay = 1;
    cfg.rcParams.multiPass = NV_ENC_MULTI_PASS_DISABLED;

    if (codec_ == VideoCodec::HEVC) {
        cfg.profileGUID = NV_ENC_HEVC_PROFILE_MAIN_GUID;
        cfg.encodeCodecConfig.hevcConfig.idrPeriod = NVENC_INFINITE_GOPLENGTH;
        cfg.encodeCodecConfig.hevcConfig.repeatSPSPPS = 1;
        cfg.encodeCodecConfig.hevcConfig.disableSPSPPS = 0;
        cfg.encodeCodecConfig.hevcConfig.maxNumRefFramesInDPB = 1;
    } else if (codec_ == VideoCodec::AV1) {
        cfg.profileGUID = NV_ENC_AV1_PROFILE_MAIN_GUID;
        cfg.encodeCodecConfig.av1Config.idrPeriod = NVENC_INFINITE_GOPLENGTH;
        cfg.encodeCodecConfig.av1Config.repeatSeqHdr = 1;
        cfg.encodeCodecConfig.av1Config.disableSeqHdr = 0;
        cfg.encodeCodecConfig.av1Config.outputAnnexBFormat = 0;
    } else {
        cfg.profileGUID = NV_ENC_H264_PROFILE_HIGH_GUID;
        cfg.encodeCodecConfig.h264Config.idrPeriod = NVENC_INFINITE_GOPLENGTH;
        cfg.encodeCodecConfig.h264Config.repeatSPSPPS = 1;
        cfg.encodeCodecConfig.h264Config.disableSPSPPS = 0;
        cfg.encodeCodecConfig.h264Config.maxNumRefFrames = 1;
        cfg.encodeCodecConfig.h264Config.entropyCodingMode = NV_ENC_H264_ENTROPY_CODING_MODE_CABAC;
        cfg.encodeCodecConfig.h264Config.h264VUIParameters.bitstreamRestrictionFlag = 1;
    }

    NV_ENC_INITIALIZE_PARAMS initParams{};
    initParams.version = NV_ENC_INITIALIZE_PARAMS_VER;
    initParams.encodeGUID = encGuid;
    initParams.presetGUID = NV_ENC_PRESET_P1_GUID;
    initParams.tuningInfo = NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY;
    initParams.encodeWidth = width;
    initParams.encodeHeight = height;
    initParams.darWidth = width;
    initParams.darHeight = height;
    initParams.frameRateNum = fps;
    initParams.frameRateDen = 1;
    initParams.enablePTD = 1;
    initParams.enableEncodeAsync = 0;
    initParams.encodeConfig = &cfg;

    st = impl_->api.nvEncInitializeEncoder(impl_->session, &initParams);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("nvEncInitializeEncoder", st);
        shutdown();
        return false;
    }

    NV_ENC_REGISTER_RESOURCE reg{};
    reg.version = NV_ENC_REGISTER_RESOURCE_VER;
    reg.resourceType = NV_ENC_INPUT_RESOURCE_TYPE_DIRECTX;
    reg.width = width;
    reg.height = height;
    reg.resourceToRegister = inputTex;
    reg.bufferFormat = NV_ENC_BUFFER_FORMAT_ARGB; // matches DXGI_FORMAT_B8G8R8A8_UNORM
    reg.bufferUsage = NV_ENC_INPUT_IMAGE;
    st = impl_->api.nvEncRegisterResource(impl_->session, &reg);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("nvEncRegisterResource", st);
        shutdown();
        return false;
    }
    impl_->registeredRes = reg.registeredResource;

    NV_ENC_CREATE_BITSTREAM_BUFFER createBuf{};
    createBuf.version = NV_ENC_CREATE_BITSTREAM_BUFFER_VER;
    st = impl_->api.nvEncCreateBitstreamBuffer(impl_->session, &createBuf);
    if (st != NV_ENC_SUCCESS) {
        err = nvErr("nvEncCreateBitstreamBuffer", st);
        shutdown();
        return false;
    }
    impl_->bitstreamBuf = createBuf.bitstreamBuffer;
    return true;
}

bool NvencEncoder::encode(int64_t captureUs, bool forceIdr, EncodedFrame& out, std::string& err) {
    out = {};
    out.captureUs = captureUs;
    if (!impl_ || !impl_->session) { err = "encoder not initialized"; return false; }

    const int64_t t0 = nowUs();

    NV_ENC_MAP_INPUT_RESOURCE map{};
    map.version = NV_ENC_MAP_INPUT_RESOURCE_VER;
    map.registeredResource = impl_->registeredRes;
    NVENCSTATUS st = impl_->api.nvEncMapInputResource(impl_->session, &map);
    if (st != NV_ENC_SUCCESS) { err = nvErr("nvEncMapInputResource", st); return false; }

    NV_ENC_PIC_PARAMS pic{};
    pic.version = NV_ENC_PIC_PARAMS_VER;
    pic.inputWidth = impl_->width;
    pic.inputHeight = impl_->height;
    pic.inputPitch = 0; // NVENC SDK: 0 for DirectX textures
    pic.inputBuffer = map.mappedResource;
    pic.outputBitstream = impl_->bitstreamBuf;
    pic.bufferFmt = map.mappedBufferFmt;
    pic.pictureStruct = NV_ENC_PIC_STRUCT_FRAME;
    pic.frameIdx = impl_->frameIdx++;
    pic.inputTimeStamp = static_cast<uint64_t>(captureUs);
    if (forceIdr || pic.frameIdx == 0) {
        pic.encodePicFlags = NV_ENC_PIC_FLAG_FORCEIDR | NV_ENC_PIC_FLAG_OUTPUT_SPSPPS;
    }

    st = impl_->api.nvEncEncodePicture(impl_->session, &pic);
    if (st != NV_ENC_SUCCESS) {
        impl_->api.nvEncUnmapInputResource(impl_->session, map.mappedResource);
        err = nvErr("nvEncEncodePicture", st);
        return false;
    }

    NV_ENC_LOCK_BITSTREAM lock{};
    lock.version = NV_ENC_LOCK_BITSTREAM_VER;
    lock.outputBitstream = impl_->bitstreamBuf;
    st = impl_->api.nvEncLockBitstream(impl_->session, &lock);
    if (st != NV_ENC_SUCCESS) {
        impl_->api.nvEncUnmapInputResource(impl_->session, map.mappedResource);
        err = nvErr("nvEncLockBitstream", st);
        return false;
    }

    const auto* ptr = static_cast<const uint8_t*>(lock.bitstreamBufferPtr);
    out.annexB.assign(ptr, ptr + lock.bitstreamSizeInBytes);
    out.isIdr = (lock.pictureType == NV_ENC_PIC_TYPE_IDR);
    out.encodeUs = nowUs() - t0;

    impl_->api.nvEncUnlockBitstream(impl_->session, impl_->bitstreamBuf);
    impl_->api.nvEncUnmapInputResource(impl_->session, map.mappedResource);
    return true;
}

} // namespace beam
