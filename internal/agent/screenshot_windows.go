//go:build windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The screenshot is taken with plain GDI calls (no cgo, no extra module):
// StretchBlt from the screen into a 32-bit DIB section, scaled by GDI's
// HALFTONE filter, then JPEG-encoded in Go.

var (
	gdi32                  = windows.NewLazySystemDLL("gdi32.dll")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procStretchBlt         = gdi32.NewProc("StretchBlt")
	procSetStretchBltMode  = gdi32.NewProc("SetStretchBltMode")
	procSetBrushOrgEx      = gdi32.NewProc("SetBrushOrgEx")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procGdiFlush           = gdi32.NewProc("GdiFlush")

	procGetDC                        = user32.NewProc("GetDC")
	procReleaseDC                    = user32.NewProc("ReleaseDC")
	procGetSystemMetrics             = user32.NewProc("GetSystemMetrics")
	procOpenInputDesktop             = user32.NewProc("OpenInputDesktop")
	procCloseDesktop                 = user32.NewProc("CloseDesktop")
	procGetUserObjectInformation     = user32.NewProc("GetUserObjectInformationW")
	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
)

const (
	smCXScreen        = 0
	smCYScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
	smCMonitors       = 80

	desktopReadObjects = 0x0001
	uoiName            = 2

	biRGB        = 0
	dibRGBColors = 0
	halftone     = 4
	srcCopy      = 0x00CC0020
	captureBlt   = 0x40000000 // include layered (transparent) windows
)

// dpiAwarenessPerMonitorV2 is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
// the handle value -4.
var dpiAwarenessPerMonitorV2 = ^uintptr(3)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

func metric(index int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(int32(r))
}

// screenVisible reports whether this process may see the screen: the input
// desktop must be the user's "Default" desktop. On the lock screen, the
// sign-in screen, a UAC prompt or Ctrl+Alt+Del it is the Winlogon desktop,
// which a normal user's process can't open.
func screenVisible() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return false
	}
	defer procCloseDesktop.Call(h)
	var name [64]uint16
	var needed uint32
	r, _, _ := procGetUserObjectInformation.Call(h, uoiName,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return false
	}
	return strings.EqualFold(windows.UTF16ToString(name[:]), "Default")
}

// screenshotPlan captures every monitor, or only the main one, as one JPEG.
func screenshotPlan(mainOnly bool) plan {
	return plan{Shot: func(ctx context.Context) (string, []byte, error) {
		img, src, monitors, err := captureScreen(mainOnly)
		if err != nil {
			return "", nil, err
		}
		if ctx.Err() != nil {
			return "", nil, shotError("Stopped: it ran past its time limit.")
		}
		data, sent, err := encodeShot(img, maxShotBytes)
		if err != nil {
			return "", nil, err
		}
		return describeShot(mainOnly, monitors, src, sent, len(data), allBlack(img)), data, nil
	}}
}

// captureScreen copies the screen, scaled to fit maxShotSide, into an RGBA
// image. It returns the captured area's size in physical pixels.
func captureScreen(mainOnly bool) (*image.RGBA, image.Point, int, error) {
	// DPI awareness is per thread: without it, on a scaled display Windows
	// reports a smaller, virtualised screen and only part of it is copied.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwarenessContext.Find() == nil {
		if old, _, _ := procSetThreadDpiAwarenessContext.Call(dpiAwarenessPerMonitorV2); old != 0 {
			defer procSetThreadDpiAwarenessContext.Call(old)
		}
	}

	if !screenVisible() {
		return nil, image.Point{}, 0, errScreenHidden
	}

	monitors := metric(smCMonitors)
	x, y, w, h := metric(smXVirtualScreen), metric(smYVirtualScreen), metric(smCXVirtualScreen), metric(smCYVirtualScreen)
	if mainOnly {
		// The main monitor's top left corner is (0, 0) of the virtual screen.
		x, y, w, h = 0, 0, metric(smCXScreen), metric(smCYScreen)
	}
	if w <= 0 || h <= 0 {
		return nil, image.Point{}, 0, shotError("Windows reports no screen to capture. Is a display connected?")
	}
	dw, dh := fitSize(w, h, maxShotSide)

	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil, image.Point{}, 0, errScreenHidden
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return nil, image.Point{}, 0, errors.New("could not prepare the screenshot (CreateCompatibleDC failed)")
	}
	defer procDeleteDC.Call(mem)

	bi := bitmapInfoHeader{
		Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(dw), Height: -int32(dh), // top-down rows
		Planes: 1, BitCount: 32, Compression: biRGB,
	}
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(mem, uintptr(unsafe.Pointer(&bi)), dibRGBColors,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, image.Point{}, 0, errors.New("could not prepare the screenshot (out of memory?)")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mem, bmp)
	defer procSelectObject.Call(mem, old)

	procSetStretchBltMode.Call(mem, halftone)
	procSetBrushOrgEx.Call(mem, 0, 0, 0)
	ok, _, callErr := procStretchBlt.Call(mem, 0, 0, uintptr(dw), uintptr(dh),
		screen, uintptr(x), uintptr(y), uintptr(w), uintptr(h), srcCopy|captureBlt)
	if ok == 0 {
		// The desktop switched (locked, UAC) between the check and the copy.
		if !screenVisible() {
			return nil, image.Point{}, 0, errScreenHidden
		}
		return nil, image.Point{}, 0, shotError(fmt.Sprintf("Windows refused to copy the screen (%v).", callErr))
	}
	procGdiFlush.Call()

	// The DIB is BGRA; image.RGBA wants RGBA with an opaque alpha.
	px := unsafe.Slice((*byte)(bits), dw*dh*4)
	img := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for i := 0; i < len(px); i += 4 {
		img.Pix[i+0] = px[i+2]
		img.Pix[i+1] = px[i+1]
		img.Pix[i+2] = px[i+0]
		img.Pix[i+3] = 0xff
	}
	return img, image.Pt(w, h), monitors, nil
}
