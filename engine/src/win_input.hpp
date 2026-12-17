#pragma once
#include <cstdint>
#include <cstddef>
#include <string>

namespace beam {

// Small, strictly bounds-checked input packet parser (runs on DataChannel messages).
// Binary format (little-endian, fixed header):
//   byte 0: type
//     1 = mouse move absolute: [1][u16 x 0..65535][u16 y 0..65535] (5 bytes)
//     2 = mouse move relative: [2][i16 dx][i16 dy]                (5 bytes)
//     3 = mouse button:        [3][u8 btn 0=L 1=M 2=R 3=X1 4=X2][u8 down 0/1] (3 bytes)
//     4 = mouse wheel:         [4][i16 dx][i16 dy]                (5 bytes)
//     5 = key scancode:        [5][u16 scancode][u8 down 0/1][u8 extended 0/1] (5 bytes)
//     6 = ping (benchmark):    [6][u64 clientTsUs]                (9 bytes) -> echoed back
//     8 = clipboard utf8 text: [8][utf8 bytes...]
//     9 = switch monitor:      [9][u8 monitorIndex]               (2 bytes)
bool handleInputPacket(const uint8_t* data, size_t len);
void releaseAllModifiers();

bool setClipboardUtf8(const std::string& utf8);
bool tryGetClipboardUtf8(std::string& out);
std::string getClipboardUtf8();

} // namespace beam
