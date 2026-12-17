#include "win_input.hpp"
#include "win_desktop.hpp"
#include <windows.h>
#include <cstring>
#include <vector>

namespace beam {

static uint16_t rdU16(const uint8_t* p) { return static_cast<uint16_t>(p[0] | (p[1] << 8)); }
static int16_t  rdI16(const uint8_t* p) { return static_cast<int16_t>(rdU16(p)); }

bool handleInputPacket(const uint8_t* data, size_t len) {
    if (!data || len < 1) return false;
    syncThreadToInputDesktop();
    INPUT in{};
    switch (data[0]) {
    case 1: { // mouse move absolute
        if (len != 5) return false;
        in.type = INPUT_MOUSE;
        in.mi.dx = rdU16(data + 1);
        in.mi.dy = rdU16(data + 3);
        in.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE;
        SendInput(1, &in, sizeof(INPUT));
        return true;
    }
    case 2: { // mouse move relative
        if (len != 5) return false;
        in.type = INPUT_MOUSE;
        in.mi.dx = rdI16(data + 1);
        in.mi.dy = rdI16(data + 3);
        in.mi.dwFlags = MOUSEEVENTF_MOVE;
        SendInput(1, &in, sizeof(INPUT));
        return true;
    }
    case 3: { // mouse button
        if (len != 3) return false;
        const uint8_t btn = data[1], down = data[2];
        in.type = INPUT_MOUSE;
        switch (btn) {
        case 0: in.mi.dwFlags = down ? MOUSEEVENTF_LEFTDOWN : MOUSEEVENTF_LEFTUP; break;
        case 1: in.mi.dwFlags = down ? MOUSEEVENTF_MIDDLEDOWN : MOUSEEVENTF_MIDDLEUP; break;
        case 2: in.mi.dwFlags = down ? MOUSEEVENTF_RIGHTDOWN : MOUSEEVENTF_RIGHTUP; break;
        case 3: in.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP; in.mi.mouseData = XBUTTON1; break;
        case 4: in.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP; in.mi.mouseData = XBUTTON2; break;
        default: return false;
        }
        SendInput(1, &in, sizeof(INPUT));
        return true;
    }
    case 4: { // mouse wheel
        if (len != 5) return false;
        const int16_t dx = rdI16(data + 1), dy = rdI16(data + 3);
        in.type = INPUT_MOUSE;
        if (dy != 0) {
            in.mi.dwFlags = MOUSEEVENTF_WHEEL;
            in.mi.mouseData = static_cast<DWORD>(dy);
            SendInput(1, &in, sizeof(INPUT));
        }
        if (dx != 0) {
            in.mi.dwFlags = MOUSEEVENTF_HWHEEL;
            in.mi.mouseData = static_cast<DWORD>(dx);
            SendInput(1, &in, sizeof(INPUT));
        }
        return true;
    }
    case 5: { // key scancode
        if (len != 5) return false;
        in.type = INPUT_KEYBOARD;
        in.ki.wScan = rdU16(data + 1);
        in.ki.dwFlags = KEYEVENTF_SCANCODE;
        if (!data[3]) in.ki.dwFlags |= KEYEVENTF_KEYUP;
        if (data[4])  in.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
        SendInput(1, &in, sizeof(INPUT));
        return true;
    }
    default:
        return false;
    }
}

void releaseAllModifiers() {
    syncThreadToInputDesktop();
    struct Mod { uint16_t sc; bool ext; };
    static constexpr Mod kMods[] = {
        {0x1D, false}, {0x1D, true},
        {0x2A, false}, {0x36, false},
        {0x38, false}, {0x38, true},
        {0x5B, true},  {0x5C, true},
    };
    INPUT ins[8]{};
    for (int i = 0; i < 8; ++i) {
        ins[i].type = INPUT_KEYBOARD;
        ins[i].ki.wScan = kMods[i].sc;
        ins[i].ki.dwFlags = KEYEVENTF_SCANCODE | KEYEVENTF_KEYUP | (kMods[i].ext ? KEYEVENTF_EXTENDEDKEY : 0);
    }
    SendInput(8, ins, sizeof(INPUT));
}

bool setClipboardUtf8(const std::string& utf8) {
    if (utf8.size() > 64 * 1024) return false;
    syncThreadToInputDesktop();
    int wlen = MultiByteToWideChar(CP_UTF8, 0, utf8.data(), static_cast<int>(utf8.size()), nullptr, 0);
    if (wlen <= 0) return false;
    HGLOBAL hg = GlobalAlloc(GMEM_MOVEABLE, static_cast<size_t>(wlen + 1) * sizeof(wchar_t));
    if (!hg) return false;
    auto* dst = static_cast<wchar_t*>(GlobalLock(hg));
    if (!dst) { GlobalFree(hg); return false; }
    MultiByteToWideChar(CP_UTF8, 0, utf8.data(), static_cast<int>(utf8.size()), dst, wlen);
    dst[wlen] = 0;
    GlobalUnlock(hg);
    if (!OpenClipboard(nullptr)) { GlobalFree(hg); return false; }
    EmptyClipboard();
    if (!SetClipboardData(CF_UNICODETEXT, hg)) {
        CloseClipboard();
        GlobalFree(hg);
        return false;
    }
    CloseClipboard();
    return true;
}

bool tryGetClipboardUtf8(std::string& out) {
    out.clear();
    syncThreadToInputDesktop();
    if (!OpenClipboard(nullptr)) return false;
    if (IsClipboardFormatAvailable(CF_UNICODETEXT)) {
        HANDLE h = GetClipboardData(CF_UNICODETEXT);
        if (h) {
            auto* src = static_cast<const wchar_t*>(GlobalLock(h));
            if (src) {
                int n = WideCharToMultiByte(CP_UTF8, 0, src, -1, nullptr, 0, nullptr, nullptr);
                if (n > 1 && n <= 64 * 1024) {
                    std::vector<char> tmp(static_cast<size_t>(n));
                    if (WideCharToMultiByte(CP_UTF8, 0, src, -1, tmp.data(), n, nullptr, nullptr) > 1) {
                        out.assign(tmp.data(), static_cast<size_t>(n - 1));
                    }
                }
                GlobalUnlock(h);
            }
        }
    }
    CloseClipboard();
    return true;
}

std::string getClipboardUtf8() {
    std::string out;
    tryGetClipboardUtf8(out);
    return out;
}

} // namespace beam
