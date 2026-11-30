//go:build windows

package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	btnInstall = 1
	btnPaste   = 2
	btnOpen    = 3
	btnClose   = 4
)

type btnHit struct {
	id   int
	rect rect
}

type uiPhase int

const (
	phaseReady uiPhase = iota
	phaseInstalling
	phaseDone
)

type setupUI struct {
	mu            sync.Mutex
	hwnd          uintptr
	editURL       uintptr
	editCode      uintptr
	editBrush     uintptr
	editFont      uintptr
	phase         uiPhase
	existing      *existingConfig
	pct           int
	status        string
	errMsg        string
	result        *installResult
	hoverID       int
	trackingMouse bool
	hits          []btnHit
}

var ui = &setupUI{}

func main() {
	urlFlag := flag.String("url", "", "Beam server URL")
	codeFlag := flag.String("code", "", "One-time setup code")
	flag.Parse()

	// Self-elevate via UAC if not running as Administrator.
	if !isElevated() {
		self, err := os.Executable()
		if err != nil {
			return
		}
		var args []string
		if *urlFlag != "" {
			args = append(args, "-url", syscall.EscapeArg(*urlFlag))
		}
		if *codeFlag != "" {
			args = append(args, "-code", syscall.EscapeArg(*codeFlag))
		}
		r, _, _ := procShellExecuteW.Call(
			0,
			uintptr(unsafe.Pointer(utf16Ptr("runas"))),
			uintptr(unsafe.Pointer(utf16Ptr(self))),
			uintptr(unsafe.Pointer(utf16Ptr(strings.Join(args, " ")))),
			0,
			swShow,
		)
		if r > 32 {
			return
		}
	}

	procSetProcessDpiAwareCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2

	ui.existing = loadExistingConfig()

	initURL := strings.TrimSpace(*urlFlag)
	initCode := strings.TrimSpace(*codeFlag)
	if initURL == "" && initCode == "" {
		if cu, cc := parseClipboardSetup(readClipboardText()); cu != "" {
			initURL, initCode = cu, cc
		}
	}
	if initURL == "" && ui.existing != nil {
		initURL = ui.existing.BeamURL
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName := utf16Ptr("BeamSetupWindow")
	curArrow, _, _ := procLoadCursorW.Call(0, idcArrow)

	var wc wndClassExW
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.LpfnWndProc = syscall.NewCallback(wndProc)
	wc.HInstance = hInst
	wc.HCursor = curArrow
	wc.LpszClassName = clsName
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	// Create hidden first so we can query DPI and center cleanly.
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr("Beam Setup"))),
		wsOverlapped|wsCaption|wsSysMenu|wsMinimizeBox,
		0, 0, 480, 440,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return
	}
	ui.hwnd = hwnd

	dark := int32(1)
	caption := rgb(0x09, 0x0c, 0x14)
	border := rgb(0x25, 0x2c, 0x3e)
	procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	procDwmSetWindowAttr.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&caption)), 4)
	procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4)

	winW := dpi(480)
	winH := dpi(448)
	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	posX := (int32(scrW) - winW) / 2
	posY := (int32(scrH) - winH) / 2
	if posX < 0 {
		posX = 40
	}
	if posY < 0 {
		posY = 40
	}

	// Resize & center window
	modUser32.NewProc("MoveWindow").Call(hwnd, uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH), 0)

	ui.editBrush, _, _ = procCreateSolidBrush.Call(uintptr(rgb(0x13, 0x18, 0x24)))
	ui.editFont = makeFont(dpi(14), 400, "Segoe UI")

	var cr rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	cw := cr.Right - cr.Left
	pad := dpi(28)
	inW := cw - pad*2 - dpi(20)

	ui.editURL, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr("EDIT"))),
		uintptr(unsafe.Pointer(utf16Ptr(initURL))),
		wsChild|wsVisible|wsTabStop|esAutoHScroll,
		uintptr(pad+dpi(10)), uintptr(dpi(142)), uintptr(inW), uintptr(dpi(28)),
		hwnd, 101, hInst, 0,
	)
	ui.editCode, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr("EDIT"))),
		uintptr(unsafe.Pointer(utf16Ptr(initCode))),
		wsChild|wsVisible|wsTabStop|esAutoHScroll,
		uintptr(pad+dpi(10)), uintptr(dpi(216)), uintptr(inW), uintptr(dpi(28)),
		hwnd, 102, hInst, 0,
	)
	for _, eh := range []uintptr{ui.editURL, ui.editCode} {
		procSendMessageW.Call(eh, wmSetFont, ui.editFont, 1)
		procSendMessageW.Call(eh, emSetMargins, ecLeftMargin|ecRightMargin, uintptr(dpi(6))|(uintptr(dpi(6))<<16))
	}

	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		dlg, _, _ := procIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&m)))
		if dlg == 0 {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	if ui.editBrush != 0 {
		procDeleteObject.Call(ui.editBrush)
	}
	if ui.editFont != 0 {
		procDeleteObject.Call(ui.editFont)
	}
}

func dpi(v int32) int32 {
	d, _, _ := procGetDpiForWindow.Call(ui.hwnd)
	if d == 0 {
		d = 96
	}
	return int32(int64(v) * int64(d) / 96)
}

func makeFont(px, weight int32, face string) uintptr {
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

func drawText(hdc uintptr, text string, r rect, font uintptr, col uint32, flags uint32) {
	oldF, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, uintptr(col))
	u, _ := syscall.UTF16FromString(text)
	if len(u) > 1 {
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), uintptr(flags))
	}
	procSelectObject.Call(hdc, oldF)
}

func startInstallWorker() {
	rawURL := getEditText(ui.editURL)
	rawCode := getEditText(ui.editCode)

	ui.mu.Lock()
	if ui.phase == phaseInstalling {
		ui.mu.Unlock()
		return
	}
	ui.phase = phaseInstalling
	ui.pct = 5
	ui.status = "Starting Beam Setup…"
	ui.errMsg = ""
	existing := ui.existing
	ui.mu.Unlock()

	procEnableWindow.Call(ui.editURL, 0)
	procEnableWindow.Call(ui.editCode, 0)
	procInvalidateRect.Call(ui.hwnd, 0, 0)

	go func() {
		res, err := runInstall(rawURL, rawCode, existing, func(pct int, st string) {
			ui.mu.Lock()
			ui.pct = pct
			ui.status = st
			ui.mu.Unlock()
			procPostMessageW.Call(ui.hwnd, wmAppProgress, 0, 0)
		})
		ui.mu.Lock()
		if err != nil {
			ui.phase = phaseReady
			ui.errMsg = err.Error()
			ui.status = ""
			ui.pct = 0
		} else {
			ui.phase = phaseDone
			ui.result = res
			ui.pct = 100
			if res.Upgraded {
				ui.status = fmt.Sprintf("Beam updated to v%s and running in the system tray.", res.Version)
			} else {
				ui.status = fmt.Sprintf("Linked to %s. Confirm this PC in Beam to start streaming.", res.Owner)
			}
		}
		ui.mu.Unlock()
		procPostMessageW.Call(ui.hwnd, wmAppProgress, 1, 0)
	}()
}

func handleButton(id int) {
	switch id {
	case btnInstall:
		startInstallWorker()
	case btnPaste:
		if cu, cc := parseClipboardSetup(readClipboardText()); cu != "" {
			setEditText(ui.editURL, cu)
			setEditText(ui.editCode, cc)
			ui.mu.Lock()
			ui.errMsg = ""
			ui.mu.Unlock()
			procInvalidateRect.Call(ui.hwnd, 0, 0)
		} else {
			ui.mu.Lock()
			ui.errMsg = "Clipboard doesn't contain a Beam setup code. Click Copy in Beam first."
			ui.mu.Unlock()
			procInvalidateRect.Call(ui.hwnd, 0, 0)
		}
	case btnOpen:
		ui.mu.Lock()
		res := ui.result
		ui.mu.Unlock()
		if res != nil && res.BeamURL != "" {
			shellOpen(res.BeamURL)
		}
		procDestroyWindow.Call(ui.hwnd)
	case btnClose:
		procDestroyWindow.Call(ui.hwnd)
	}
}

func wndProc(hwnd uintptr, umsg uint32, wParam, lParam uintptr) uintptr {
	switch umsg {
	case wmCtlColorEdit, wmCtlColorStat:
		procSetTextColor.Call(wParam, uintptr(rgb(0xf5, 0xf7, 0xfc)))
		procSetBkColor.Call(wParam, uintptr(rgb(0x13, 0x18, 0x24)))
		return ui.editBrush

	case wmAppProgress:
		ui.mu.Lock()
		ph := ui.phase
		ui.mu.Unlock()
		if ph == phaseReady {
			procEnableWindow.Call(ui.editURL, 1)
			procEnableWindow.Call(ui.editCode, 1)
		} else if ph == phaseDone {
			procShowWindow.Call(ui.editURL, swHide)
			procShowWindow.Call(ui.editCode, swHide)
		}
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case wmMouseMove:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		if !ui.trackingMouse {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			ui.trackingMouse = true
		}
		hit := 0
		for _, b := range ui.hits {
			if ptInRect(b.rect, x, y) {
				hit = b.id
				break
			}
		}
		if hit != 0 {
			cur, _, _ := procLoadCursorW.Call(0, idcHand)
			procSetCursor.Call(cur)
		} else {
			cur, _, _ := procLoadCursorW.Call(0, idcArrow)
			procSetCursor.Call(cur)
		}
		if hit != ui.hoverID {
			ui.hoverID = hit
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmMouseLeave:
		ui.trackingMouse = false
		if ui.hoverID != 0 {
			ui.hoverID = 0
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmLButtonUp:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		for _, b := range ui.hits {
			if ptInRect(b.rect, x, y) {
				handleButton(b.id)
				return 0
			}
		}
		return 0

	case wmEraseBkgnd:
		return 1

	case wmPaint:
		paintWindow(hwnd)
		return 0

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(umsg), wParam, lParam)
	return r
}

func paintWindow(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var cr rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w, h := cr.Right-cr.Left, cr.Bottom-cr.Top

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	memBM, _, _ := procCreateCompatibleBM.Call(hdc, uintptr(w), uintptr(h))
	oldBM, _, _ := procSelectObject.Call(memDC, memBM)
	defer func() {
		procSelectObject.Call(memDC, oldBM)
		procDeleteObject.Call(memBM)
		procDeleteDC.Call(memDC)
	}()
	procSetBkMode.Call(memDC, 1)

	colBg := rgb(0x09, 0x0c, 0x14)
	colCard := rgb(0x13, 0x18, 0x24)
	colBorder := rgb(0x25, 0x2c, 0x3e)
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
	colBad := rgb(0xff, 0x69, 0x61)

	bgBr, _, _ := procCreateSolidBrush.Call(uintptr(colBg))
	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), bgBr)
	procDeleteObject.Call(bgBr)

	fBrand := makeFont(dpi(28), 700, "Segoe UI")
	fTitle := makeFont(dpi(15), 600, "Segoe UI")
	fBody := makeFont(dpi(13), 400, "Segoe UI")
	fBtn := makeFont(dpi(14), 600, "Segoe UI")
	fMeta := makeFont(dpi(12), 400, "Segoe UI")
	defer func() {
		procDeleteObject.Call(fBrand)
		procDeleteObject.Call(fTitle)
		procDeleteObject.Call(fBody)
		procDeleteObject.Call(fBtn)
		procDeleteObject.Call(fMeta)
	}()

	ui.mu.Lock()
	ph := ui.phase
	existing := ui.existing
	pct := ui.pct
	status := ui.status
	errMsg := ui.errMsg
	res := ui.result
	ui.mu.Unlock()

	pad := dpi(28)
	ui.hits = ui.hits[:0]

	// Header
	drawText(memDC, "Beam", rect{pad, dpi(22), w - pad, dpi(56)}, fBrand, colLabel, dtLeft|dtVCenter|dtSingleLine)
	sub := "Install Beam Engine & Agent on this Windows PC."
	if existing != nil && ph != phaseDone {
		sub = fmt.Sprintf("Existing install found (%s). Leave code blank to update.", existing.Owner)
	} else if ph == phaseDone {
		sub = "Installation complete."
	}
	drawText(memDC, sub, rect{pad, dpi(58), w - pad, dpi(84)}, fBody, colLabel3, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	if ph == phaseDone {
		cardR := rect{pad, dpi(106), w - pad, dpi(266)}
		drawRoundBox(memDC, cardR, dpi(16), colCard, colBorder, true)
		title := "Beam is installed!"
		if res != nil && res.Upgraded {
			title = "Beam is up to date!"
		}
		drawText(memDC, title, rect{cardR.Left + dpi(20), cardR.Top + dpi(24), cardR.Right - dpi(20), cardR.Top + dpi(54)}, fTitle, colOk, dtLeft|dtVCenter|dtSingleLine)
		drawText(memDC, status, rect{cardR.Left + dpi(20), cardR.Top + dpi(62), cardR.Right - dpi(20), cardR.Bottom - dpi(20)}, fBody, colLabel2, dtLeft|dtWordBreak)

		ctaR := rect{pad, h - dpi(72), w - pad - dpi(112), h - dpi(28)}
		fill := colPrimary
		if ui.hoverID == btnOpen {
			fill = colPrimaryHover
		}
		drawRoundBox(memDC, ctaR, dpi(22), fill, fill, false)
		drawText(memDC, "Open Beam", ctaR, fBtn, colPrimaryText, dtCenter|dtVCenter|dtSingleLine)
		ui.hits = append(ui.hits, btnHit{btnOpen, ctaR})

		clsR := rect{w - pad - dpi(100), h - dpi(72), w - pad, h - dpi(28)}
		cFill := colBtn
		if ui.hoverID == btnClose {
			cFill = colBtnHover
		}
		drawRoundBox(memDC, clsR, dpi(22), cFill, colBorder, true)
		drawText(memDC, "Close", clsR, fBody, colLabel2, dtCenter|dtVCenter|dtSingleLine)
		ui.hits = append(ui.hits, btnHit{btnClose, clsR})
	} else {
		// Server URL label & box
		drawText(memDC, "Beam Server URL", rect{pad, dpi(110), w - pad, dpi(130)}, fMeta, colLabel2, dtLeft|dtVCenter|dtSingleLine)
		drawRoundBox(memDC, rect{pad, dpi(134), w - pad, dpi(176)}, dpi(10), colCard, colBorder, true)

		// Setup Code label & box
		codeLabel := "One-Time Setup Code (from Add a device in Beam)"
		if existing != nil {
			codeLabel = "One-Time Setup Code (optional — leave blank to update)"
		}
		drawText(memDC, codeLabel, rect{pad, dpi(186), w - pad, dpi(206)}, fMeta, colLabel2, dtLeft|dtVCenter|dtSingleLine)
		drawRoundBox(memDC, rect{pad, dpi(210), w - pad, dpi(252)}, dpi(10), colCard, colBorder, true)

		// Progress or error area
		if ph == phaseInstalling {
			barR := rect{pad, dpi(274), w - pad, dpi(284)}
			drawRoundBox(memDC, barR, dpi(10), colCard, colBorder, true)
			if pct > 0 {
				pw := int32(int64(barR.Right-barR.Left) * int64(pct) / 100)
				if pw < dpi(10) {
					pw = dpi(10)
				}
				drawRoundBox(memDC, rect{barR.Left, barR.Top, barR.Left + pw, barR.Bottom}, dpi(10), colProg, colProg, false)
			}
			drawText(memDC, status, rect{pad, dpi(292), w - pad, dpi(320)}, fBody, colLabel2, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		} else if errMsg != "" {
			drawText(memDC, errMsg, rect{pad, dpi(268), w - pad, dpi(322)}, fBody, colBad, dtLeft|dtWordBreak)
		} else {
			drawText(memDC, "Installs Beam Agent, Beam Engine, system tray, and Windows uninstaller.", rect{pad, dpi(272), w - pad, dpi(312)}, fMeta, colLabel3, dtLeft|dtWordBreak)
		}

		// Bottom CTA buttons
		btnLabel := "Install Beam"
		if existing != nil && strings.TrimSpace(getEditText(ui.editCode)) == "" {
			btnLabel = "Update Beam"
		}
		if ph == phaseInstalling {
			btnLabel = "Installing…"
		}
		ctaR := rect{pad, h - dpi(72), w - pad - dpi(136), h - dpi(28)}
		fill := colPrimary
		if ph == phaseInstalling {
			fill = colBtn
		} else if ui.hoverID == btnInstall {
			fill = colPrimaryHover
		}
		txtCol := colPrimaryText
		if ph == phaseInstalling {
			txtCol = colLabel3
		}
		drawRoundBox(memDC, ctaR, dpi(22), fill, fill, false)
		drawText(memDC, btnLabel, ctaR, fBtn, txtCol, dtCenter|dtVCenter|dtSingleLine)
		if ph != phaseInstalling {
			ui.hits = append(ui.hits, btnHit{btnInstall, ctaR})
		}

		pasteR := rect{w - pad - dpi(124), h - dpi(72), w - pad, h - dpi(28)}
		pFill := colBtn
		if ui.hoverID == btnPaste && ph != phaseInstalling {
			pFill = colBtnHover
		}
		drawRoundBox(memDC, pasteR, dpi(22), pFill, colBorder, true)
		drawText(memDC, "Paste Code", pasteR, fBody, colLabel2, dtCenter|dtVCenter|dtSingleLine)
		if ph != phaseInstalling {
			ui.hits = append(ui.hits, btnHit{btnPaste, pasteR})
		}
	}

	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}
