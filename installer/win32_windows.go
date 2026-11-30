//go:build windows

package main

import (
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")

	procGetModuleHandleW       = modKernel32.NewProc("GetModuleHandleW")
	procGlobalLock             = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock           = modKernel32.NewProc("GlobalUnlock")
	procGetTokenInformation    = modAdvapi32.NewProc("GetTokenInformation")
	procSetProcessDpiAwareCtx  = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForWindow        = modUser32.NewProc("GetDpiForWindow")
	procRegisterClassExW       = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW        = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW         = modUser32.NewProc("DefWindowProcW")
	procShowWindow             = modUser32.NewProc("ShowWindow")
	procUpdateWindow           = modUser32.NewProc("UpdateWindow")
	procGetMessageW            = modUser32.NewProc("GetMessageW")
	procTranslateMessage       = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW       = modUser32.NewProc("DispatchMessageW")
	procIsDialogMessageW       = modUser32.NewProc("IsDialogMessageW")
	procPostMessageW           = modUser32.NewProc("PostMessageW")
	procSendMessageW           = modUser32.NewProc("SendMessageW")
	procPostQuitMessage        = modUser32.NewProc("PostQuitMessage")
	procDestroyWindow          = modUser32.NewProc("DestroyWindow")
	procBeginPaint             = modUser32.NewProc("BeginPaint")
	procEndPaint               = modUser32.NewProc("EndPaint")
	procGetClientRect          = modUser32.NewProc("GetClientRect")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
	procInvalidateRect         = modUser32.NewProc("InvalidateRect")
	procDrawTextW              = modUser32.NewProc("DrawTextW")
	procFillRect               = modUser32.NewProc("FillRect")
	procLoadCursorW            = modUser32.NewProc("LoadCursorW")
	procSetCursor              = modUser32.NewProc("SetCursor")
	procTrackMouseEvent        = modUser32.NewProc("TrackMouseEvent")
	procGetWindowTextLengthW   = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW         = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW         = modUser32.NewProc("SetWindowTextW")
	procEnableWindow           = modUser32.NewProc("EnableWindow")
	procOpenClipboard          = modUser32.NewProc("OpenClipboard")
	procCloseClipboard         = modUser32.NewProc("CloseClipboard")
	procGetClipboardData       = modUser32.NewProc("GetClipboardData")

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
	procSetBkColor         = modGdi32.NewProc("SetBkColor")
	procSetTextColor       = modGdi32.NewProc("SetTextColor")
	procCreateFontW        = modGdi32.NewProc("CreateFontW")
	procGetStockObject     = modGdi32.NewProc("GetStockObject")

	procShellExecuteW    = modShell32.NewProc("ShellExecuteW")
	procDwmSetWindowAttr = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsChild        = 0x40000000
	wsVisible      = 0x10000000
	wsTabStop      = 0x00010000
	esAutoHScroll  = 0x0080
	swShow         = 5
	swHide         = 0

	wmDestroy       = 0x0002
	wmPaint         = 0x000F
	wmEraseBkgnd    = 0x0014
	wmSetFont       = 0x0030
	wmCtlColorEdit  = 0x0133
	wmCtlColorStat  = 0x0138
	wmMouseMove     = 0x0200
	wmLButtonUp     = 0x0202
	wmMouseLeave    = 0x02A3
	wmAppProgress   = 0x8001

	emSetMargins = 0x00D3
	ecLeftMargin = 0x0001
	ecRightMargin = 0x0002

	smCxScreen = 0
	smCyScreen = 1

	cfUnicodeText = 13

	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtRight       = 0x00000002
	dtVCenter     = 0x00000004
	dtWordBreak   = 0x00000010
	dtSingleLine  = 0x00000020
	dtEndEllipsis = 0x00008000

	psSolid = 0
	nullPen = 8
	srcCopy = 0x00CC0020

	idcArrow = 32512
	idcHand  = 32649
	tmeLeave = 0x00000002

	dwmwaUseImmersiveDarkMode = 20
	dwmwaCaptionColor         = 35
	dwmwaBorderColor          = 34
)

type rect struct {
	Left, Top, Right, Bottom int32
}

type point struct {
	X, Y int32
}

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

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func rgb(r, g, b uint8) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

func ptInRect(r rect, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func shellOpen(target string) {
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(target))), 0, 0, swShow)
}

func getEditText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func setEditText(hwnd uintptr, s string) {
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(utf16Ptr(s))))
}

func readClipboardText() string {
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	buf := (*[1024]uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr)))
	var n int
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(utf16.Decode(buf[:n]))
}

func isElevated() bool {
	hProc, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}
	var tok syscall.Token
	if err := syscall.OpenProcessToken(hProc, syscall.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	var elev uint32
	var retLen uint32
	const tokenElevationClass = 20
	r, _, _ := procGetTokenInformation.Call(
		uintptr(tok),
		tokenElevationClass,
		uintptr(unsafe.Pointer(&elev)),
		unsafe.Sizeof(elev),
		uintptr(unsafe.Pointer(&retLen)),
	)
	return r != 0 && elev != 0
}
