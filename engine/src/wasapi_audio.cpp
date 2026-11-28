#include "wasapi_audio.hpp"

#include <windows.h>
#include <mmdeviceapi.h>
#include <audioclient.h>
#include <ksmedia.h>
#include <opus/opus.h>

#include <cmath>
#include <cstdio>
#include <vector>

namespace beam {

WasapiOpusCapture::~WasapiOpusCapture() {
    stop();
}

void WasapiOpusCapture::start(PacketCallback cb) {
    stop();
    cb_ = std::move(cb);
    running_.store(true, std::memory_order_release);
    th_ = std::thread(&WasapiOpusCapture::loop, this);
}

void WasapiOpusCapture::stop() {
    running_.store(false, std::memory_order_release);
    if (th_.joinable()) th_.join();
}

void WasapiOpusCapture::loop() {
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);

    int opusErr = 0;
    OpusEncoder* enc = opus_encoder_create(48000, 2, OPUS_APPLICATION_RESTRICTED_LOWDELAY, &opusErr);
    if (!enc || opusErr != OPUS_OK) {
        std::fprintf(stderr, "[beam-engine] opus_encoder_create failed (%d)\n", opusErr);
        CoUninitialize();
        return;
    }
    opus_encoder_ctl(enc, OPUS_SET_BITRATE(128000));
    opus_encoder_ctl(enc, OPUS_SET_INBAND_FEC(1));

    constexpr int kFrameSamples = 960; // 20ms @ 48kHz
    std::vector<float> fifo;
    fifo.reserve(kFrameSamples * 8);
    uint8_t opusOut[1500];

    while (running_.load(std::memory_order_acquire)) {
        IMMDeviceEnumerator* en = nullptr;
        IMMDevice* dev = nullptr;
        IAudioClient* ac = nullptr;
        IAudioCaptureClient* cap = nullptr;
        WAVEFORMATEX* wf = nullptr;

        HRESULT hr = CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
                                      __uuidof(IMMDeviceEnumerator), reinterpret_cast<void**>(&en));
        if (SUCCEEDED(hr) && en) {
            hr = en->GetDefaultAudioEndpoint(eRender, eConsole, &dev);
        }
        if (SUCCEEDED(hr) && dev) {
            hr = dev->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(&ac));
        }
        if (SUCCEEDED(hr) && ac) {
            hr = ac->GetMixFormat(&wf);
        }
        if (SUCCEEDED(hr) && wf) {
            // 20ms buffer in 100ns units
            hr = ac->Initialize(AUDCLNT_SHAREMODE_SHARED, AUDCLNT_STREAMFLAGS_LOOPBACK, 200000, 0, wf, nullptr);
        }
        if (SUCCEEDED(hr) && ac) {
            hr = ac->GetService(__uuidof(IAudioCaptureClient), reinterpret_cast<void**>(&cap));
        }
        if (SUCCEEDED(hr) && ac && cap) {
            hr = ac->Start();
        }
        if (FAILED(hr) || !cap || !wf) {
            if (wf) CoTaskMemFree(wf);
            if (cap) cap->Release();
            if (ac) ac->Release();
            if (dev) dev->Release();
            if (en) en->Release();
            Sleep(1000);
            continue;
        }

        const uint32_t srcRate = wf->nSamplesPerSec;
        const uint16_t srcCh = wf->nChannels;
        static constexpr GUID kIeeeFloat = {0x00000003, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}};
        const bool isFloat = (wf->wFormatTag == WAVE_FORMAT_IEEE_FLOAT) ||
                             (wf->wFormatTag == WAVE_FORMAT_EXTENSIBLE &&
                              reinterpret_cast<WAVEFORMATEXTENSIBLE*>(wf)->SubFormat == kIeeeFloat);
        const uint16_t bits = wf->wBitsPerSample;

        std::printf("[beam-engine] WASAPI loopback active (%u Hz, %u ch, %s)\n",
                    srcRate, srcCh, isFloat ? "float32" : "pcm16");
        std::fflush(stdout);

        double phase = 0.0;
        const double step = static_cast<double>(srcRate) / 48000.0;

        while (running_.load(std::memory_order_acquire)) {
            UINT32 pktLen = 0;
            hr = cap->GetNextPacketSize(&pktLen);
            if (FAILED(hr)) break;
            if (pktLen == 0) {
                Sleep(4);
                continue;
            }
            BYTE* data = nullptr;
            UINT32 numFrames = 0;
            DWORD flags = 0;
            hr = cap->GetBuffer(&data, &numFrames, &flags, nullptr, nullptr);
            if (FAILED(hr)) break;

            if (numFrames > 0) {
                auto sampleAt = [&](uint32_t f, uint16_t c) -> float {
                    if (flags & AUDCLNT_BUFFERFLAGS_SILENT) return 0.0f;
                    const uint16_t ch = c < srcCh ? c : 0;
                    const size_t idx = static_cast<size_t>(f) * srcCh + ch;
                    if (isFloat && bits == 32) return reinterpret_cast<const float*>(data)[idx];
                    if (!isFloat && bits == 16) return reinterpret_cast<const int16_t*>(data)[idx] / 32768.0f;
                    return 0.0f;
                };

                if (srcRate == 48000) {
                    for (uint32_t f = 0; f < numFrames; ++f) {
                        fifo.push_back(sampleAt(f, 0));
                        fifo.push_back(sampleAt(f, srcCh > 1 ? 1 : 0));
                    }
                } else {
                    while (phase < static_cast<double>(numFrames)) {
                        const uint32_t f0 = static_cast<uint32_t>(phase);
                        const uint32_t f1 = (f0 + 1 < numFrames) ? (f0 + 1) : f0;
                        const float frac = static_cast<float>(phase - f0);
                        const float l = sampleAt(f0, 0) * (1.0f - frac) + sampleAt(f1, 0) * frac;
                        const float r = sampleAt(f0, srcCh > 1 ? 1 : 0) * (1.0f - frac) + sampleAt(f1, srcCh > 1 ? 1 : 0) * frac;
                        fifo.push_back(l);
                        fifo.push_back(r);
                        phase += step;
                    }
                    phase -= static_cast<double>(numFrames);
                }
            }
            cap->ReleaseBuffer(numFrames);

            while (fifo.size() >= static_cast<size_t>(kFrameSamples * 2)) {
                int n = opus_encode_float(enc, fifo.data(), kFrameSamples, opusOut, sizeof(opusOut));
                fifo.erase(fifo.begin(), fifo.begin() + kFrameSamples * 2);
                if (n > 0 && cb_) cb_(opusOut, static_cast<size_t>(n));
            }
        }

        ac->Stop();
        CoTaskMemFree(wf);
        cap->Release();
        ac->Release();
        dev->Release();
        en->Release();
        Sleep(250);
    }

    opus_encoder_destroy(enc);
    CoUninitialize();
}

} // namespace beam
