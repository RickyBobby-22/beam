#pragma once
#include <windows.h>
#include <cstring>

namespace beam {

// Attaches the calling thread to whichever Windows desktop is currently receiving input
// (Default user desktop, Winlogon lock screen, or UAC secure desktop).
// Safe to call frequently; only calls SetThreadDesktop when the active desktop changes.
inline bool syncThreadToInputDesktop() {
    thread_local char curName[128] = "";
    HDESK hDesk = OpenInputDesktop(0, FALSE, GENERIC_ALL);
    if (!hDesk) {
        hDesk = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_SWITCHDESKTOP);
    }
    if (!hDesk) return false;

    char name[128] = "";
    DWORD needed = 0;
    GetUserObjectInformationA(hDesk, UOI_NAME, name, sizeof(name) - 1, &needed);

    if (name[0] && std::strcmp(name, curName) == 0) {
        CloseDesktop(hDesk);
        return false; // unchanged
    }
    bool switched = (SetThreadDesktop(hDesk) != 0);
    if (switched) {
        std::strncpy(curName, name, sizeof(curName) - 1);
        curName[sizeof(curName) - 1] = '\0';
    }
    CloseDesktop(hDesk);
    return switched;
}

} // namespace beam
