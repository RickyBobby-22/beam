#pragma once
#include <atomic>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <thread>

namespace beam {

// Captures Windows system audio via WASAPI Loopback and encodes 20ms 48kHz stereo Opus packets.
class WasapiOpusCapture {
public:
    using PacketCallback = std::function<void(const uint8_t* data, size_t len)>;

    WasapiOpusCapture() = default;
    ~WasapiOpusCapture();

    void start(PacketCallback cb);
    void stop();

private:
    void loop();
    std::atomic<bool> running_{false};
    std::thread th_;
    PacketCallback cb_;
};

} // namespace beam
