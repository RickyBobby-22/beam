//go:build windows

package main

import (
	"math"
	"unsafe"
)

type trayState int

const (
	stateOffline trayState = iota
	stateConnecting
	stateOnline
	stateStreaming
)

type rgba struct{ r, g, b, a uint8 }

func blend(dst, src rgba) rgba {
	sa := float64(src.a) / 255.0
	da := float64(dst.a) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return rgba{}
	}
	mix := func(d, s uint8) uint8 {
		v := (float64(s)*sa + float64(d)*da*(1-sa)) / outA
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v + 0.5)
	}
	return rgba{mix(dst.r, src.r), mix(dst.g, src.g), mix(dst.b, src.b), uint8(outA*255 + 0.5)}
}

func roundedRectDist(x, y, x0, y0, x1, y1, r float64) float64 {
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hx := (x1-x0)*0.5 - r
	hy := (y1-y0)*0.5 - r
	dx := math.Abs(x-cx) - hx
	dy := math.Abs(y-cy) - hy
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
}

func pointInTri(px, py, ax, ay, bx, by, cx, cy float64) bool {
	sign := func(x1, y1, x2, y2, x3, y3 float64) float64 {
		return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3)
	}
	d1 := sign(px, py, ax, ay, bx, by)
	d2 := sign(px, py, bx, by, cx, cy)
	d3 := sign(px, py, cx, cy, ax, ay)
	hasNeg := (d1 < 0) || (d2 < 0) || (d3 < 0)
	hasPos := (d1 > 0) || (d2 > 0) || (d3 > 0)
	return !(hasNeg && hasPos)
}

// makeTrayIcon renders Beam's monitor+play icon (matching web/icon.svg) with a live status dot.
func makeTrayIcon(st trayState) uintptr {
	const sz = 32
	pixels := make([]uint32, sz*sz)

	var dotCol rgba
	switch st {
	case stateStreaming:
		dotCol = rgba{0x64, 0xd2, 0xff, 0xff}
	case stateOnline:
		dotCol = rgba{0x32, 0xd7, 0x4b, 0xff}
	case stateConnecting:
		dotCol = rgba{0xff, 0xd6, 0x0a, 0xff}
	default:
		dotCol = rgba{0xff, 0x69, 0x61, 0xff}
	}

	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			fx := float64(x) + 0.5
			fy := float64(y) + 0.5
			var c rgba

			// 1. Dark rounded obsidian tile (#0b0e16)
			dBg := roundedRectDist(fx, fy, 1, 1, 31, 31, 7.5)
			if dBg < 0.7 {
				a := uint8(255 * math.Max(0, math.Min(1, 0.7-dBg)))
				c = blend(c, rgba{0x0b, 0x0e, 0x16, a})
			}
			// Subtle hairline rim
			if math.Abs(dBg+0.6) < 0.75 {
				a := uint8(60 * (1 - math.Abs(dBg+0.6)/0.75))
				c = blend(c, rgba{0xff, 0xff, 0xff, a})
			}

			// 2. Gradient monitor outline (#5ac8fa -> #5856d6)
			dMon := roundedRectDist(fx, fy, 5.5, 7.5, 26.5, 21.0, 2.5)
			if math.Abs(dMon) < 1.25 {
				t := math.Max(0, math.Min(1, (fx+fy-12.0)/36.0))
				mr := uint8(0x5a*(1-t) + 0x58*t)
				mg := uint8(0xc8*(1-t) + 0x56*t)
				mb := uint8(0xfa*(1-t) + 0xd6*t)
				a := uint8(255 * math.Max(0, math.Min(1, 1.25-math.Abs(dMon))))
				c = blend(c, rgba{mr, mg, mb, a})
			}

			// 3. Stand line (#e9edf5)
			dStand := roundedRectDist(fx, fy, 11.5, 24.0, 20.5, 26.0, 1.0)
			if dStand < 0.6 {
				a := uint8(255 * math.Max(0, math.Min(1, 0.6-dStand)))
				c = blend(c, rgba{0xe9, 0xed, 0xf5, a})
			}

			// 4. Play triangle (#e9edf5)
			if pointInTri(fx, fy, 13.5, 11.4, 19.2, 14.25, 13.5, 17.1) {
				c = blend(c, rgba{0xe9, 0xed, 0xf5, 0xff})
			}

			// 5. Status dot in bottom-right corner with dark halo
			dd := math.Hypot(fx-25.5, fy-25.5)
			if dd < 6.0 {
				a := uint8(245 * math.Max(0, math.Min(1, 6.0-dd)))
				c = blend(c, rgba{0x07, 0x09, 0x0f, a})
			}
			if dd < 4.3 {
				a := uint8(255 * math.Max(0, math.Min(1, 4.3-dd)))
				c = blend(c, rgba{dotCol.r, dotCol.g, dotCol.b, a})
			}

			// BGRA premultiplied for 32-bit DIB
			pixels[y*sz+x] = uint32(c.a)<<24 | uint32(c.r)<<16 | uint32(c.g)<<8 | uint32(c.b)
		}
	}

	var bi bitmapV5Header
	bi.bV5Size = uint32(unsafe.Sizeof(bi))
	bi.bV5Width = sz
	bi.bV5Height = -sz // top-down
	bi.bV5Planes = 1
	bi.bV5BitCount = 32
	bi.bV5Compression = biBitfields
	bi.bV5RedMask = 0x00FF0000
	bi.bV5GreenMask = 0x0000FF00
	bi.bV5BlueMask = 0x000000FF
	bi.bV5AlphaMask = 0xFF000000

	hdc, _, _ := procGetDC.Call(0)
	var bits unsafe.Pointer
	hColor, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	procReleaseDC.Call(0, hdc)
	if hColor == 0 || bits == nil {
		return 0
	}
	dst := unsafe.Slice((*uint32)(bits), sz*sz)
	copy(dst, pixels)

	hMask, _, _ := procCreateBitmap.Call(sz, sz, 1, 1, 0)
	var ii iconInfo
	ii.fIcon = 1
	ii.hbmMask = hMask
	ii.hbmColor = hColor
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	procDeleteObject.Call(hColor)
	procDeleteObject.Call(hMask)
	return hIcon
}
