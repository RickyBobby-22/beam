//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	trayKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32    = syscall.NewLazyDLL("user32.dll")
	modGdi32     = syscall.NewLazyDLL("gdi32.dll")
	modShell32   = syscall.NewLazyDLL("shell32.dll")
	modDwmapi    = syscall.NewLazyDLL("dwmapi.dll")

	procGetModuleHandleW        = trayKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW            = trayKernel32.NewProc("CreateMutexW")
	procFreeConsole             = trayKernel32.NewProc("FreeConsole")
	procSetProcessDpiAwareCtx   = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForWindow         = modUser32.NewProc("GetDpiForWindow")
	procRegisterClassExW        = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW          = modUser32.NewProc("DefWindowProcW")
	procShowWindow              = modUser32.NewProc("ShowWindow")
	procSetWindowPos            = modUser32.NewProc("SetWindowPos")
	procSetForegroundWindow     = modUser32.NewProc("SetForegroundWindow")
	procInvalidateRect          = modUser32.NewProc("InvalidateRect")
	procUpdateWindow            = modUser32.NewProc("UpdateWindow")
	procGetMessageW             = modUser32.NewProc("GetMessageW")
	procTranslateMessage        = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = modUser32.NewProc("DispatchMessageW")
	procPostMessageW            = modUser32.NewProc("PostMessageW")
	procPostQuitMessage         = modUser32.NewProc("PostQuitMessage")
	procDestroyWindow           = modUser32.NewProc("DestroyWindow")
	procBeginPaint              = modUser32.NewProc("BeginPaint")
	procEndPaint                = modUser32.NewProc("EndPaint")
	procGetClientRect           = modUser32.NewProc("GetClientRect")
	procGetCursorPos            = modUser32.NewProc("GetCursorPos")
	procSystemParametersInfoW   = modUser32.NewProc("SystemParametersInfoW")
	procCreatePopupMenu         = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW             = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu          = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu             = modUser32.NewProc("DestroyMenu")
	procDrawTextW               = modUser32.NewProc("DrawTextW")
	procFillRect                = modUser32.NewProc("FillRect")
	procGetDC                   = modUser32.NewProc("GetDC")
	procReleaseDC               = modUser32.NewProc("ReleaseDC")
	procCreateIconIndirect      = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon             = modUser32.NewProc("DestroyIcon")
	procLoadCursorW             = modUser32.NewProc("LoadCursorW")
	procSetCursor               = modUser32.NewProc("SetCursor")
	procTrackMouseEvent         = modUser32.NewProc("TrackMouseEvent")
	procIsWindowVisible         = modUser32.NewProc("IsWindowVisible")
	procSetTimer                = modUser32.NewProc("SetTimer")
	procKillTimer               = modUser32.NewProc("KillTimer")
	procRegisterWindowMessageW  = modUser32.NewProc("RegisterWindowMessageW")

	procCreateCompatibleDC = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBM = modGdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC           = modGdi32.NewProc("DeleteDC")
	procBitBlt             = modGdi32.NewProc("BitBlt")
	procCreateSolidBrush   = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen          = modGdi32.NewProc("CreatePen")
	procSelectObject       = modGdi32.NewProc("SelectObject")
	procDeleteObject       = modGdi32.NewProc("DeleteObject")
	procRoundRect          = modGdi32.NewProc("RoundRect")
	procEllipse            = modGdi32.NewProc("Ellipse")
	procSetBkMode          = modGdi32.NewProc("SetBkMode")
	procSetTextColor       = modGdi32.NewProc("SetTextColor")
	procCreateFontW        = modGdi32.NewProc("CreateFontW")
	procCreateDIBSection   = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap       = modGdi32.NewProc("CreateBitmap")
	procGetStockObject     = modGdi32.NewProc("GetStockObject")

	procShellNotifyIconW = modShell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW    = modShell32.NewProc("ShellExecuteW")
	procDwmSetWindowAttr = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wsPopup           = 0x80000000
	wsExTopmost       = 0x00000008
	wsExToolWindow    = 0x00000080
	swHide            = 0
	swShow            = 5
	swpNoActivate     = 0x0010
	swpShowWindow     = 0x0040
	hwndTopmost       = ^uintptr(0)

	wmDestroy       = 0x0002
	wmActivate      = 0x0006
	wmPaint         = 0x000F
	wmEraseBkgnd    = 0x0014
	wmKeyDown       = 0x0100
	wmCommand       = 0x0111
	wmTimer         = 0x0113
	wmMouseMove     = 0x0200
	wmLButtonDown   = 0x0201
	wmLButtonUp     = 0x0202
	wmRButtonUp     = 0x0205
	wmMouseLeave    = 0x02A3
	wmApp           = 0x8000
	wmTrayIcon      = wmApp + 1
	wmStatusUpdated = wmApp + 2

	vkEscape = 0x1B

	nimAdd        = 0x00000000
	nimModify     = 0x00000001
	nimDelete     = 0x00000002
	nifMessage    = 0x00000001
	nifIcon       = 0x00000002
	nifTip        = 0x00000004
	spiGetWorkArea = 0x0030

	mfString    = 0x0000
	mfSeparator = 0x0800
	mfChecked   = 0x0008
	tpmRightBtn = 0x0002
	tpmBottomAl = 0x0020

	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000

	psSolid   = 0
	nullPen   = 8
	nullBrush = 5
	srcCopy   = 0x00CC0020
	biBitfields = 3

	idcArrow = 32512
	idcHand  = 32649
	tmeLeave = 0x00000002

	dwmwaUseImmersiveDarkMode = 20
	dwmwaWindowCornerPref     = 33
	dwmwaBorderColor          = 34
	dwmwcpRound               = 2
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type paintStruct struct {
	HDC         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

type bitmapV5Header struct {
	bV5Size          uint32
	bV5Width         int32
	bV5Height        int32
	bV5Planes        uint16
	bV5BitCount      uint16
	bV5Compression   uint32
	bV5SizeImage     uint32
	bV5XPelsPerMeter int32
	bV5YPelsPerMeter int32
	bV5ClrUsed       uint32
	bV5ClrImportant  uint32
	bV5RedMask       uint32
	bV5GreenMask     uint32
	bV5BlueMask      uint32
	bV5AlphaMask     uint32
	bV5CSType        uint32
	bV5Endpoints     [36]byte
	bV5GammaRed      uint32
	bV5GammaGreen    uint32
	bV5GammaBlue     uint32
	bV5Intent        uint32
	bV5ProfileData   uint32
	bV5ProfileSize   uint32
	bV5Reserved      uint32
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func rgb(r, g, b uint8) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

func shellOpen(target string) {
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(target))), 0, 0, swShow)
}

func ptInRect(r rect, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}
