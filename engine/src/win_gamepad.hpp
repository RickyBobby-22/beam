#pragma once
#include <cstdint>
#include <cstddef>

namespace beam {

// Handles binary gamepad packet type 14 (14 bytes):
// [14][u8 padIdx 0..3][u16 xusbButtons][u8 lt][u8 rt][i16 lx][i16 ly][i16 rx][i16 ry]
// Dynamically uses ViGEmClient.dll if installed on the Windows host; safe no-op otherwise.
bool handleGamepadPacket(const uint8_t* data, size_t len);
void releaseAllGamepads();
bool gamepadBackendAvailable();

} // namespace beam
