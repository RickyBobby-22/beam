//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	agentLocalURL = "http://127.0.0.1:47809"

	cmdOpenBeam      = 1001
	cmdToggleEngine  = 1002
	cmdRestartEngine = 1003
	cmdCheckUpdate   = 1004
	cmdReconnect     = 1005
	cmdOpenLogs      = 1006
	cmdQuit          = 1007
)

type engineInfo struct {
	Width      uint32 `json:"width"`
	Height     uint32 `json:"height"`
	Encoder    string `json:"encoder"`
	EncodeUs   uint32 `json:"encodeUs"`
	Streaming  bool   `json:"streaming"`
	Monitor    int    `json:"monitor"`
	Monitors   []struct {
		Index  int    `json:"index"`
		Width  uint32 `json:"width"`
		Height uint32 `json:"height"`
	} `json:"monitors"`
}

type agentStatus struct {
	Reachable     bool        `json:"-"`
	Version       string      `json:"version"`
	Name          string      `json:"name"`
	Owner         string      `json:"owner"`
	BeamURL       string      `json:"beamUrl"`
	Connected     bool        `json:"connected"`
	EngineEnabled bool        `json:"engineEnabled"`
	Engine        *engineInfo `json:"engine"`
	LogPath       string      `json:"logPath"`
}

type buttonHit struct {
	id   int
	rect rect
}

type appState struct {
	mu            sync.RWMutex
	st            agentStatus
	toast         string
	toastUntil    time.Time
	hwnd          uintptr
	icons         map[trayState]uintptr
	curIconState  trayState
	nid           notifyIconDataW
	hoverID       int
	trackingMouse bool
	hits          []buttonHit
	taskbarMsg    uint32
	client        *http.Client
}

var app = &appState{
	icons:        map[trayState]uintptr{},
	curIconState: stateOffline,
	client:       &http.Client{Timeout: 1200 * time.Millisecond},
}

// patchPEWindowsGUI flips a Windows PE executable's OptionalHeader.Subsystem from
// IMAGE_SUBSYSTEM_WINDOWS_CUI (3) to IMAGE_SUBSYSTEM_WINDOWS_GUI (2) in place so
// launching beam.exe tray from Task Scheduler or Start Menu never opens a console window.
func patchPEWindowsGUI(b []byte) {
	if len(b) < 0x40 || b[0] != 'M' || b[1] != 'Z' {
		return
	}
	lfanew := int(binary.LittleEndian.Uint32(b[0x3C:0x40]))
	opt := lfanew + 24
	if lfanew < 0 || opt+70 > len(b) {
		return
	}
	if b[lfanew] != 'P' || b[lfanew+1] != 'E' || b[lfanew+2] != 0 || b[lfanew+3] != 0 {
		return
	}
	magic := binary.LittleEndian.Uint16(b[opt : opt+2])
	if magic != 0x020b && magic != 0x010b {
		return
	}
	if binary.LittleEndian.Uint16(b[opt+68:opt+70]) == 3 {
		binary.LittleEndian.PutUint16(b[opt+68:opt+70], 2)
		binary.LittleEndian.PutUint32(b[opt+64:opt+68], 0)
	}
}

func syncTrayBinary(self string) {
	pf := os.Getenv("ProgramFiles")
	if pf == "" || self == "" {
		return
	}
	dstDir := filepath.Join(pf, "Beam")
	dst := filepath.Join(dstDir, "beam.exe")
	if filepath.Clean(self) == filepath.Clean(dst) {
		return
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return
	}
	patchPEWindowsGUI(data)
	sum := sha256.Sum256(data)
	wantHash := hex.EncodeToString(sum[:])
	if dstHash, err := fileSHA256(dst); err == nil && dstHash == wantHash {
		return
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return
	}
	// Write a fresh file (not rename from ProgramData) so it inherits Program Files Users:RX ACL.
	old := dst + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, old)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		_ = os.Remove(dst)
		_ = os.Rename(old, dst)
	}
}

func runTray() error {
	// Detach any console window if launched via beam-agent.exe tray directly.
	procFreeConsole.Call()

	// Single instance guard
	hMut, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16Ptr(`Local\BeamTraySingleInstance`))))
	if hMut == 0 || err == syscall.Errno(183) { // ERROR_ALREADY_EXISTS
		return nil
	}

	// Per-Monitor V2 DPI awareness
	procSetProcessDpiAwareCtx.Call(^uintptr(3)) // -4 = DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2

	app.icons[stateOffline] = makeTrayIcon(stateOffline)
	app.icons[stateConnecting] = makeTrayIcon(stateConnecting)
	app.icons[stateOnline] = makeTrayIcon(stateOnline)
	app.icons[stateStreaming] = makeTrayIcon(stateStreaming)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName := utf16Ptr("BeamTrayFlyoutWindow")
	curArrow, _, _ := procLoadCursorW.Call(0, idcArrow)

	var wc wndClassExW
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.LpfnWndProc = syscall.NewCallback(wndProc)
	wc.HInstance = hInst
	wc.HCursor = curArrow
	wc.LpszClassName = clsName
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	rTask, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))
	app.taskbarMsg = uint32(rTask)

	hwnd, _, _ := procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr("Beam"))),
		wsPopup,
		0, 0, 320, 350,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed")
	}
	app.hwnd = hwnd

	// Windows 11 dark mode + rounded corners + subtle border color
	dark := int32(1)
	corner := int32(dwmwcpRound)
	border := rgb(0x28, 0x2f, 0x42)
	procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	procDwmSetWindowAttr.Call(hwnd, dwmwaWindowCornerPref, uintptr(unsafe.Pointer(&corner)), 4)
	procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4)

	addTrayIcon()

	// Initial poll + background poller
	go func() {
		pollStatus()
		t := time.NewTicker(2500 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			pollStatus()
		}
	}()

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&app.nid)))
	for _, ic := range app.icons {
		if ic != 0 {
			procDestroyIcon.Call(ic)
		}
	}
	return nil
}

func addTrayIcon() {
	app.nid = notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(app.nid)),
		HWnd:             app.hwnd,
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: wmTrayIcon,
		HIcon:            app.icons[app.curIconState],
	}
	setTip(&app.nid, "Beam — Connecting…")
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&app.nid)))
}

func setTip(nid *notifyIconDataW, s string) {
	u, _ := syscall.UTF16FromString(s)
	for i := range nid.SzTip {
		nid.SzTip[i] = 0
	}
	n := len(u)
	if n > len(nid.SzTip)-1 {
		n = len(nid.SzTip) - 1
	}
	copy(nid.SzTip[:n], u[:n])
}

func computeTrayState(st agentStatus) trayState {
	if !st.Reachable {
		return stateOffline
	}
	if !st.Connected {
		return stateConnecting
	}
	if st.Engine != nil && st.Engine.Streaming {
		return stateStreaming
	}
	return stateOnline
}

func updateTrayVisuals() {
	app.mu.RLock()
	st := app.st
	app.mu.RUnlock()

	ts := computeTrayState(st)
	tip := "Beam — Agent offline"
	if st.Reachable {
		name := st.Name
		if name == "" {
			name = "This PC"
		}
		switch ts {
		case stateStreaming:
			tip = fmt.Sprintf("Beam — %s · Streaming live", name)
		case stateOnline:
			if st.EngineEnabled && st.Engine != nil && st.Engine.Encoder != "" {
				tip = fmt.Sprintf("Beam — %s · Ready (%s)", name, st.Engine.Encoder)
			} else if st.EngineEnabled {
				tip = fmt.Sprintf("Beam — %s · Ready (Beam Engine)", name)
			} else {
				tip = fmt.Sprintf("Beam — %s · Engine paused", name)
			}
		default:
			tip = fmt.Sprintf("Beam — %s · Connecting…", name)
		}
	}
	app.curIconState = ts
	app.nid.HIcon = app.icons[ts]
	app.nid.UFlags = nifIcon | nifTip
	setTip(&app.nid, tip)
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&app.nid)))
}

func pollStatus() {
	var st agentStatus
	req, err := http.NewRequest("GET", agentLocalURL+"/local/status", nil)
	if err == nil {
		req.Header.Set("X-Beam-Tray", "1")
		if resp, err := app.client.Do(req); err == nil {
			if resp.StatusCode == 200 {
				if json.NewDecoder(resp.Body).Decode(&st) == nil {
					st.Reachable = true
				}
			}
			resp.Body.Close()
		}
	}
	app.mu.Lock()
	app.st = st
	app.mu.Unlock()
	if app.hwnd != 0 {
		procPostMessageW.Call(app.hwnd, wmStatusUpdated, 0, 0)
	}
}

func setToast(msg string) {
	app.mu.Lock()
	app.toast = msg
	app.toastUntil = time.Now().Add(3 * time.Second)
	app.mu.Unlock()
	if app.hwnd != 0 {
		procPostMessageW.Call(app.hwnd, wmStatusUpdated, 0, 0)
		go func() {
			time.Sleep(3100 * time.Millisecond)
			if app.hwnd != 0 {
				procPostMessageW.Call(app.hwnd, wmStatusUpdated, 0, 0)
			}
		}()
	}
}

func runAction(action, pendingMsg, doneMsg string) {
	setToast(pendingMsg)
	go func() {
		payload, _ := json.Marshal(map[string]string{"action": action})
		req, _ := http.NewRequest("POST", agentLocalURL+"/local/action", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Beam-Tray", "1")
		resp, err := app.client.Do(req)
		if err != nil {
			setToast("Agent not reachable")
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			setToast(fmt.Sprintf("Action failed (HTTP %d)", resp.StatusCode))
			return
		}
		if action == "check-update" {
			var out struct {
				Updated bool `json:"updated"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&out)
			if out.Updated {
				setToast("Updating agent…")
			} else {
				setToast("Beam is up to date")
			}
		} else {
			setToast(doneMsg)
		}
		time.Sleep(800 * time.Millisecond)
		pollStatus()
	}()
}

func isSafeBeamURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost"
	}
	return false
}

func isSafeLogPath(p string) bool {
	if p == "" || strings.HasPrefix(p, `\\`) || !filepath.IsAbs(p) {
		return false
	}
	return strings.EqualFold(filepath.Ext(p), ".log")
}

func execCommand(id int) {
	app.mu.RLock()
	st := app.st
	app.mu.RUnlock()

	switch id {
	case cmdOpenBeam:
		if st.BeamURL == "" {
			setToast("Beam agent is offline")
			return
		}
		if !isSafeBeamURL(st.BeamURL) {
			setToast("Invalid Beam URL")
			return
		}
		shellOpen(st.BeamURL)
		hideFlyout()
	case cmdToggleEngine:
		if !st.Reachable {
			setToast("Beam agent is offline")
			return
		}
		if st.EngineEnabled {
			runAction("disable-engine", "Pausing Beam Engine…", "Beam Engine paused")
		} else {
			runAction("enable-engine", "Starting Beam Engine…", "Beam Engine enabled")
		}
	case cmdRestartEngine:
		if !st.Reachable {
			setToast("Beam agent is offline")
			return
		}
		runAction("restart-engine", "Restarting Beam Engine…", "Beam Engine restarted")
	case cmdCheckUpdate:
		if !st.Reachable {
			setToast("Beam agent is offline")
			return
		}
		runAction("check-update", "Checking for updates…", "Checked for updates")
	case cmdReconnect:
		if !st.Reachable {
			setToast("Beam agent is offline")
			return
		}
		runAction("reconnect", "Reconnecting to Beam…", "Reconnected")
	case cmdOpenLogs:
		p := st.LogPath
		if p == "" {
			p = `C:\ProgramData\Beam\agent.log`
		}
		if !isSafeLogPath(p) {
			setToast("Invalid log path")
			return
		}
		shellOpen(p)
		hideFlyout()
	case cmdQuit:
		procDestroyWindow.Call(app.hwnd)
	}
}

func dpiScale(v int32) int32 {
	dpi, _, _ := procGetDpiForWindow.Call(app.hwnd)
	if dpi == 0 {
		dpi = 96
	}
	return int32(int64(v) * int64(dpi) / 96)
}

func showFlyout() {
	go pollStatus()
	w := dpiScale(324)
	h := dpiScale(364)
	var wa rect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	margin := dpiScale(12)
	x := pt.X - w/2
	if x+w > wa.Right-margin {
		x = wa.Right - w - margin
	}
	if x < wa.Left+margin {
		x = wa.Left + margin
	}
	y := wa.Bottom - h - margin
	if y < wa.Top+margin {
		y = wa.Top + margin
	}

	procSetWindowPos.Call(app.hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpShowWindow)
	procSetForegroundWindow.Call(app.hwnd)
	procInvalidateRect.Call(app.hwnd, 0, 0)
	procUpdateWindow.Call(app.hwnd)
}

func hideFlyout() {
	procShowWindow.Call(app.hwnd, swHide)
}

func toggleFlyout() {
	vis, _, _ := procIsWindowVisible.Call(app.hwnd)
	if vis != 0 {
		hideFlyout()
	} else {
		showFlyout()
	}
}

func showContextMenu() {
	app.mu.RLock()
	st := app.st
	app.mu.RUnlock()

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	procAppendMenuW.Call(hMenu, mfString, cmdOpenBeam, uintptr(unsafe.Pointer(utf16Ptr("Open Beam"))))
	engLabel := "Enable Beam Engine"
	engFlags := uintptr(mfString)
	if st.EngineEnabled {
		engLabel = "Beam Engine"
		engFlags |= mfChecked
	}
	procAppendMenuW.Call(hMenu, engFlags, cmdToggleEngine, uintptr(unsafe.Pointer(utf16Ptr(engLabel))))
	procAppendMenuW.Call(hMenu, mfString, cmdRestartEngine, uintptr(unsafe.Pointer(utf16Ptr("Restart Engine"))))
	procAppendMenuW.Call(hMenu, mfString, cmdCheckUpdate, uintptr(unsafe.Pointer(utf16Ptr("Check for Updates"))))
	procAppendMenuW.Call(hMenu, mfString, cmdOpenLogs, uintptr(unsafe.Pointer(utf16Ptr("View Logs"))))
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	procAppendMenuW.Call(hMenu, mfString, cmdQuit, uintptr(unsafe.Pointer(utf16Ptr("Quit Beam Tray"))))

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(app.hwnd)
	procTrackPopupMenu.Call(hMenu, tpmRightBtn|tpmBottomAl, uintptr(pt.X), uintptr(pt.Y), 0, app.hwnd, 0)
}

func wndProc(hwnd uintptr, umsg uint32, wParam, lParam uintptr) uintptr {
	if umsg != 0 && umsg == app.taskbarMsg {
		addTrayIcon()
		updateTrayVisuals()
		return 0
	}
	switch umsg {
	case wmTrayIcon:
		switch uint32(lParam & 0xFFFF) {
		case wmLButtonUp:
			toggleFlyout()
		case wmRButtonUp:
			hideFlyout()
			showContextMenu()
		}
		return 0

	case wmStatusUpdated:
		updateTrayVisuals()
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis != 0 {
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmActivate:
		if (wParam & 0xFFFF) == 0 {
			hideFlyout()
		}
		return 0

	case wmKeyDown:
		if wParam == vkEscape {
			hideFlyout()
			return 0
		}

	case wmCommand:
		execCommand(int(wParam & 0xFFFF))
		return 0

	case wmMouseMove:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		if !app.trackingMouse {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			app.trackingMouse = true
		}
		hit := 0
		for _, b := range app.hits {
			if ptInRect(b.rect, x, y) {
				hit = b.id
				break
			}
		}
		if hit != 0 {
			curHand, _, _ := procLoadCursorW.Call(0, idcHand)
			procSetCursor.Call(curHand)
		} else {
			curArrow, _, _ := procLoadCursorW.Call(0, idcArrow)
			procSetCursor.Call(curArrow)
		}
		if hit != app.hoverID {
			app.hoverID = hit
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmMouseLeave:
		app.trackingMouse = false
		if app.hoverID != 0 {
			app.hoverID = 0
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmLButtonUp:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		for _, b := range app.hits {
			if ptInRect(b.rect, x, y) {
				execCommand(b.id)
				return 0
			}
		}
		return 0

	case wmEraseBkgnd:
		return 1

	case wmPaint:
		paintFlyout(hwnd)
		return 0

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(umsg), wParam, lParam)
	return r
}

func makeFont(px int32, weight int32, face string) uintptr {
	h, _, _ := procCreateFontW.Call(
		uintptr(uint32(-px)), 0, 0, 0,
		uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(utf16Ptr(face))),
	)
	return h
}

func drawRoundBox(hdc uintptr, r rect, rad int32, fill, border uint32, hasBorder bool) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fill))
	var pen uintptr
	if hasBorder {
		pen, _, _ = procCreatePen.Call(psSolid, 1, uintptr(border))
	} else {
		pen, _, _ = procGetStockObject.Call(nullPen)
	}
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	procRoundRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(rad), uintptr(rad))
	procSelectObject.Call(hdc, oldBr)
	procSelectObject.Call(hdc, oldPen)
	procDeleteObject.Call(br)
	if hasBorder {
		procDeleteObject.Call(pen)
	}
}

func drawDot(hdc uintptr, cx, cy, rad int32, col uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(col))
	np, _, _ := procGetStockObject.Call(nullPen)
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, np)
	procEllipse.Call(hdc, uintptr(cx-rad), uintptr(cy-rad), uintptr(cx+rad), uintptr(cy+rad))
	procSelectObject.Call(hdc, oldBr)
	procSelectObject.Call(hdc, oldPen)
	procDeleteObject.Call(br)
}

func drawText(hdc uintptr, text string, r rect, font uintptr, col uint32, flags uint32) {
	oldF, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, uintptr(col))
	u, _ := syscall.UTF16FromString(text)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), uintptr(flags))
	procSelectObject.Call(hdc, oldF)
}

func paintFlyout(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var cr rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w, h := cr.Right-cr.Left, cr.Bottom-cr.Top

	// Double-buffer to avoid any flicker
	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	memBM, _, _ := procCreateCompatibleBM.Call(hdc, uintptr(w), uintptr(h))
	oldBM, _, _ := procSelectObject.Call(memDC, memBM)
	defer func() {
		procSelectObject.Call(memDC, oldBM)
		procDeleteObject.Call(memBM)
		procDeleteDC.Call(memDC)
	}()

	procSetBkMode.Call(memDC, 1) // TRANSPARENT

	// Beam Elevated Liquid Glass palette
	colBg := rgb(0x09, 0x0c, 0x14)
	colCard := rgb(0x13, 0x18, 0x24)
	colCardBorder := rgb(0x25, 0x2c, 0x3e)
	colBtn := rgb(0x1b, 0x21, 0x31)
	colBtnHover := rgb(0x24, 0x2c, 0x41)
	colPrimary := rgb(0xf5, 0xf7, 0xfc)
	colPrimaryHover := rgb(0xff, 0xff, 0xff)
	colPrimaryText := rgb(0x09, 0x0b, 0x10)
	colLabel := rgb(0xf5, 0xf7, 0xfc)
	colLabel2 := rgb(0xc4, 0xce, 0xe4)
	colLabel3 := rgb(0x88, 0x95, 0xb0)
	colOk := rgb(0x32, 0xd7, 0x4b)
	colProg := rgb(0x64, 0xd2, 0xff)
	colWarn := rgb(0xff, 0xd6, 0x0a)
	colBad := rgb(0xff, 0x69, 0x61)

	bgBr, _, _ := procCreateSolidBrush.Call(uintptr(colBg))
	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), bgBr)
	procDeleteObject.Call(bgBr)

	fBrand := makeFont(dpiScale(22), 700, "Segoe UI")
	fTitle := makeFont(dpiScale(14), 600, "Segoe UI")
	fBody := makeFont(dpiScale(13), 400, "Segoe UI")
	fBtn := makeFont(dpiScale(13), 600, "Segoe UI")
	fMeta := makeFont(dpiScale(12), 400, "Segoe UI")
	defer func() {
		procDeleteObject.Call(fBrand)
		procDeleteObject.Call(fTitle)
		procDeleteObject.Call(fBody)
		procDeleteObject.Call(fBtn)
		procDeleteObject.Call(fMeta)
	}()

	app.mu.RLock()
	st := app.st
	toast := ""
	if time.Now().Before(app.toastUntil) {
		toast = app.toast
	}
	app.mu.RUnlock()

	ts := computeTrayState(st)
	pad := dpiScale(16)
	app.hits = app.hits[:0]

	// ---- Header: "Beam" + status pill ----
	hdrR := rect{pad, pad, w - pad, pad + dpiScale(30)}
	drawText(memDC, "Beam", hdrR, fBrand, colLabel, dtLeft|dtVCenter|dtSingleLine)

	stText := "Offline"
	stCol := colBad
	switch ts {
	case stateStreaming:
		stText = "Streaming"
		stCol = colProg
	case stateOnline:
		stText = "Ready"
		stCol = colOk
	case stateConnecting:
		stText = "Connecting"
		stCol = colWarn
	}
	pillW := dpiScale(94)
	pillH := dpiScale(24)
	pillR := rect{w - pad - pillW, pad + dpiScale(3), w - pad, pad + dpiScale(3) + pillH}
	drawRoundBox(memDC, pillR, pillH, colCard, colCardBorder, true)
	drawDot(memDC, pillR.Left+dpiScale(13), pillR.Top+pillH/2, dpiScale(4), stCol)
	drawText(memDC, stText, rect{pillR.Left + dpiScale(22), pillR.Top, pillR.Right - dpiScale(6), pillR.Bottom}, fMeta, colLabel2, dtLeft|dtVCenter|dtSingleLine)

	// ---- Host Info Card ----
	y := pad + dpiScale(40)
	cardH := dpiScale(106)
	cardR := rect{pad, y, w - pad, y + cardH}
	drawRoundBox(memDC, cardR, dpiScale(16), colCard, colCardBorder, true)

	hostName := st.Name
	if hostName == "" {
		hostName = "This PC"
	}
	verStr := "agent offline"
	if st.Reachable {
		verStr = "v" + st.Version
	}
	drawText(memDC, hostName, rect{cardR.Left + dpiScale(14), cardR.Top + dpiScale(12), cardR.Right - dpiScale(70), cardR.Top + dpiScale(34)}, fTitle, colLabel, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	drawText(memDC, verStr, rect{cardR.Right - dpiScale(80), cardR.Top + dpiScale(12), cardR.Right - dpiScale(14), cardR.Top + dpiScale(34)}, fMeta, colLabel3, dtRight|dtVCenter|dtSingleLine)

	ownerStr := st.Owner
	if ownerStr == "" {
		ownerStr = "Start the Beam Agent task to connect"
	}
	drawText(memDC, ownerStr, rect{cardR.Left + dpiScale(14), cardR.Top + dpiScale(35), cardR.Right - dpiScale(14), cardR.Top + dpiScale(55)}, fMeta, colLabel3, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	engLine := "Beam Engine · paused"
	if !st.Reachable {
		engLine = "Agent not responding on localhost"
	} else if st.EngineEnabled {
		if st.Engine != nil && st.Engine.Encoder != "" {
			if st.Engine.Width > 0 && st.Engine.Height > 0 {
				engLine = fmt.Sprintf("Beam Engine · %s · %dx%d", st.Engine.Encoder, st.Engine.Width, st.Engine.Height)
			} else {
				engLine = fmt.Sprintf("Beam Engine · %s", st.Engine.Encoder)
			}
		} else {
			engLine = "Beam Engine · starting…"
		}
	}
	drawText(memDC, engLine, rect{cardR.Left + dpiScale(14), cardR.Top + dpiScale(64), cardR.Right - dpiScale(14), cardR.Top + dpiScale(90)}, fBody, colLabel2, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	// ---- Beam Engine Toggle Row ----
	y = cardR.Bottom + dpiScale(10)
	togH := dpiScale(46)
	togR := rect{pad, y, w - pad, y + togH}
	togBg := colCard
	if app.hoverID == cmdToggleEngine {
		togBg = colBtn
	}
	drawRoundBox(memDC, togR, dpiScale(14), togBg, colCardBorder, true)
	drawText(memDC, "Beam Engine", rect{togR.Left + dpiScale(14), togR.Top, togR.Right - dpiScale(64), togR.Bottom}, fTitle, colLabel, dtLeft|dtVCenter|dtSingleLine)

	swW := dpiScale(40)
	swH := dpiScale(22)
	swR := rect{togR.Right - dpiScale(14) - swW, togR.Top + (togH-swH)/2, togR.Right - dpiScale(14), togR.Top + (togH+swH)/2}
	trackCol := rgb(0x2d, 0x35, 0x4a)
	knobX := swR.Left + swH/2
	if st.EngineEnabled {
		trackCol = colOk
		knobX = swR.Right - swH/2
	}
	drawRoundBox(memDC, swR, swH, trackCol, trackCol, false)
	drawDot(memDC, knobX, swR.Top+swH/2, dpiScale(8), colPrimary)
	app.hits = append(app.hits, buttonHit{cmdToggleEngine, togR})

	// ---- Primary Alabaster CTA: Open Beam ----
	y = togR.Bottom + dpiScale(12)
	ctaH := dpiScale(40)
	ctaR := rect{pad, y, w - pad, y + ctaH}
	ctaFill := colPrimary
	if app.hoverID == cmdOpenBeam {
		ctaFill = colPrimaryHover
	}
	drawRoundBox(memDC, ctaR, dpiScale(20), ctaFill, ctaFill, false)
	drawText(memDC, "Open Beam", ctaR, fBtn, colPrimaryText, dtCenter|dtVCenter|dtSingleLine)
	app.hits = append(app.hits, buttonHit{cmdOpenBeam, ctaR})

	// ---- Secondary 2x2 Action Grid ----
	y = ctaR.Bottom + dpiScale(10)
	gap := dpiScale(8)
	bw := (w - pad*2 - gap) / 2
	bh := dpiScale(34)

	secBtns := []struct {
		id    int
		label string
		col   int32
		row   int32
	}{
		{cmdRestartEngine, "Restart Engine", 0, 0},
		{cmdCheckUpdate, "Check Updates", 1, 0},
		{cmdReconnect, "Reconnect", 0, 1},
		{cmdOpenLogs, "View Logs", 1, 1},
	}
	for _, b := range secBtns {
		bx := pad + b.col*(bw+gap)
		by := y + b.row*(bh+gap)
		br := rect{bx, by, bx + bw, by + bh}
		fill := colBtn
		if app.hoverID == b.id {
			fill = colBtnHover
		}
		drawRoundBox(memDC, br, dpiScale(12), fill, colCardBorder, true)
		drawText(memDC, b.label, br, fMeta, colLabel2, dtCenter|dtVCenter|dtSingleLine)
		app.hits = append(app.hits, buttonHit{b.id, br})
	}

	// ---- Footer toast / subtle quit hint ----
	fy := y + 2*(bh+gap) + dpiScale(2)
	if toast != "" {
		drawText(memDC, toast, rect{pad, fy, w - pad, h - dpiScale(6)}, fMeta, colProg, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
	} else {
		drawText(memDC, "Right-click tray icon to quit", rect{pad, fy, w - pad, h - dpiScale(6)}, fMeta, colLabel3, dtCenter|dtVCenter|dtSingleLine)
	}

	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}
