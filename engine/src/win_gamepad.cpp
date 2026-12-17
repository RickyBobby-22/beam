#include "win_gamepad.hpp"
#include <windows.h>
#include <cstdio>
#include <cstring>
#include <mutex>

namespace beam {
namespace {

constexpr uint32_t kVigemErrorNone = 0x20000000;
constexpr size_t kMaxPads = 4;

#pragma pack(push, 1)
struct XusbReport {
    uint16_t wButtons;
    uint8_t  bLeftTrigger;
    uint8_t  bRightTrigger;
    int16_t  sThumbLX;
    int16_t  sThumbLY;
    int16_t  sThumbRX;
    int16_t  sThumbRY;
};
#pragma pack(pop)

using FnAlloc        = void* (__cdecl *)();
using FnFree         = void  (__cdecl *)(void*);
using FnConnect      = uint32_t (__cdecl *)(void*);
using FnDisconnect   = void  (__cdecl *)(void*);
using FnX360Alloc    = void* (__cdecl *)();
using FnTargetFree   = void  (__cdecl *)(void*);
using FnTargetAdd    = uint32_t (__cdecl *)(void*, void*);
using FnTargetRemove = uint32_t (__cdecl *)(void*, void*);
using FnX360Update   = uint32_t (__cdecl *)(void*, void*, XusbReport);

struct VigemState {
    std::mutex mu;
    bool tried = false;
    bool ok = false;
    HMODULE dll = nullptr;
    void* client = nullptr;
    void* pads[kMaxPads]{};

    FnAlloc        alloc = nullptr;
    FnFree         freeClient = nullptr;
    FnConnect      connect = nullptr;
    FnDisconnect   disconnect = nullptr;
    FnX360Alloc    x360Alloc = nullptr;
    FnTargetFree   targetFree = nullptr;
    FnTargetAdd    targetAdd = nullptr;
    FnTargetRemove targetRemove = nullptr;
    FnX360Update   x360Update = nullptr;

    bool ensureInit() {
        if (tried) return ok;
        tried = true;
        dll = LoadLibraryA("ViGEmClient.dll");
        if (!dll) {
            std::printf("[beam-engine] gamepad: ViGEmClient.dll not found (virtual gamepad disabled)\n");
            std::fflush(stdout);
            return false;
        }
        alloc        = reinterpret_cast<FnAlloc>(GetProcAddress(dll, "vigem_alloc"));
        freeClient   = reinterpret_cast<FnFree>(GetProcAddress(dll, "vigem_free"));
        connect      = reinterpret_cast<FnConnect>(GetProcAddress(dll, "vigem_connect"));
        disconnect   = reinterpret_cast<FnDisconnect>(GetProcAddress(dll, "vigem_disconnect"));
        x360Alloc    = reinterpret_cast<FnX360Alloc>(GetProcAddress(dll, "vigem_target_x360_alloc"));
        targetFree   = reinterpret_cast<FnTargetFree>(GetProcAddress(dll, "vigem_target_free"));
        targetAdd    = reinterpret_cast<FnTargetAdd>(GetProcAddress(dll, "vigem_target_add"));
        targetRemove = reinterpret_cast<FnTargetRemove>(GetProcAddress(dll, "vigem_target_remove"));
        x360Update   = reinterpret_cast<FnX360Update>(GetProcAddress(dll, "vigem_target_x360_update"));
        if (!alloc || !freeClient || !connect || !disconnect || !x360Alloc ||
            !targetFree || !targetAdd || !targetRemove || !x360Update) {
            FreeLibrary(dll);
            dll = nullptr;
            return false;
        }
        client = alloc();
        if (!client) {
            FreeLibrary(dll);
            dll = nullptr;
            return false;
        }
        uint32_t rc = connect(client);
        if (rc != kVigemErrorNone) {
            std::printf("[beam-engine] gamepad: ViGEmBus not available (0x%08x)\n", rc);
            std::fflush(stdout);
            freeClient(client);
            client = nullptr;
            FreeLibrary(dll);
            dll = nullptr;
            return false;
        }
        ok = true;
        std::printf("[beam-engine] gamepad: ViGEmBus connected (up to %zu X360 controllers)\n", kMaxPads);
        std::fflush(stdout);
        return true;
    }

    void releasePadsLocked() {
        if (!ok || !client) return;
        for (size_t i = 0; i < kMaxPads; ++i) {
            if (pads[i]) {
                targetRemove(client, pads[i]);
                targetFree(pads[i]);
                pads[i] = nullptr;
            }
        }
    }
};

VigemState& state() {
    static VigemState s;
    return s;
}

uint16_t rdU16(const uint8_t* p) { return static_cast<uint16_t>(p[0] | (p[1] << 8)); }
int16_t  rdI16(const uint8_t* p) { return static_cast<int16_t>(rdU16(p)); }

} // namespace

bool handleGamepadPacket(const uint8_t* data, size_t len) {
    if (!data || len != 14 || data[0] != 14) return false;
    const uint8_t idx = data[1];
    if (idx >= kMaxPads) return false;

    auto& s = state();
    std::lock_guard<std::mutex> lk(s.mu);
    if (!s.ensureInit()) return false;

    if (!s.pads[idx]) {
        void* pad = s.x360Alloc();
        if (!pad) return false;
        if (s.targetAdd(s.client, pad) != kVigemErrorNone) {
            s.targetFree(pad);
            return false;
        }
        s.pads[idx] = pad;
        std::printf("[beam-engine] gamepad: plugged in virtual X360 pad %u\n", idx + 1);
        std::fflush(stdout);
    }

    XusbReport rep{};
    rep.wButtons      = rdU16(data + 2);
    rep.bLeftTrigger  = data[4];
    rep.bRightTrigger = data[5];
    rep.sThumbLX      = rdI16(data + 6);
    rep.sThumbLY      = rdI16(data + 8);
    rep.sThumbRX      = rdI16(data + 10);
    rep.sThumbRY      = rdI16(data + 12);
    return s.x360Update(s.client, s.pads[idx], rep) == kVigemErrorNone;
}

void releaseAllGamepads() {
    auto& s = state();
    std::lock_guard<std::mutex> lk(s.mu);
    s.releasePadsLocked();
}

bool gamepadBackendAvailable() {
    auto& s = state();
    std::lock_guard<std::mutex> lk(s.mu);
    return s.ensureInit();
}

} // namespace beam
