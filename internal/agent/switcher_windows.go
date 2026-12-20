//go:build windows

package agent

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The window switcher on Windows: the Alt-Tab list (top-level windows in
// Z-order, filtered the way Alt-Tab filters them), each window's icon as a
// PNG, and bringing one of them to the front in spite of the foreground
// lock that makes SetForegroundWindow from a background program fail.

var (
	procGetWindowLongPtr   = user32.NewProc("GetWindowLongPtrW")
	procGetWindow          = user32.NewProc("GetWindow")
	procGetAncestor        = user32.NewProc("GetAncestor")
	procGetLastActivePopup = user32.NewProc("GetLastActivePopup")
	procGetWindowTextW     = user32.NewProc("GetWindowTextW")
	procGetWindowTextLenW  = user32.NewProc("GetWindowTextLengthW")
	procIsIconic           = user32.NewProc("IsIconic")
	procShowWindow         = user32.NewProc("ShowWindow")
	procBringWindowToTop   = user32.NewProc("BringWindowToTop")
	procSetForegroundWnd   = user32.NewProc("SetForegroundWindow")
	procAttachThreadInput  = user32.NewProc("AttachThreadInput")
	procSwitchToThisWindow = user32.NewProc("SwitchToThisWindow")
	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
	procGetClassLongPtr    = user32.NewProc("GetClassLongPtrW")
	procGetIconInfo        = user32.NewProc("GetIconInfo")
	procDestroyIcon        = user32.NewProc("DestroyIcon")
	procGetObject          = gdi32.NewProc("GetObjectW")
	procGetDIBits          = gdi32.NewProc("GetDIBits")
	shell32                = windows.NewLazySystemDLL("shell32.dll")
	procExtractIconEx      = shell32.NewProc("ExtractIconExW")
)

const (
	gwlExStyle       = ^uintptr(19) // -20
	gclpHIcon        = ^uintptr(13) // -14
	gwOwner          = 4
	gaRootOwner      = 3
	wsExToolWindow   = 0x00000080
	wsExAppWindow    = 0x00040000
	wsExNoActivate   = 0x08000000
	dwmwaCloaked     = 14
	swRestore        = 9
	wmGetIcon        = 0x007F
	iconBig          = 1
	smtoAbortIfHung  = 0x0002
	smtoBlock        = 0x0001
	vkMenu           = 0x12
	maxTitleRunes    = 200
	iconCacheEntries = 64
)

// Windows Alt-Tab never shows even though they are visible top-level
// windows without a tool style.
var notInAltTab = map[string]bool{
	"Progman":                    true, // the desktop
	"WorkerW":                    true,
	"Shell_TrayWnd":              true,
	"Shell_SecondaryTrayWnd":     true,
	"Windows.UI.Core.CoreWindow": true,
}

// enumState collects the windows of one EnumWindows call. The callback is
// made once (Windows allows only so many) and EnumWindows calls it on the
// calling thread, so one walk at a time, under enumMu.
var (
	enumMu       sync.Mutex
	enumFound    []windows.HWND
	enumCallback = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		enumFound = append(enumFound, h)
		return 1
	})
)

func topLevelWindows() []windows.HWND {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFound = enumFound[:0]
	windows.EnumWindows(enumCallback, nil)
	return append([]windows.HWND(nil), enumFound...)
}

func windowLong(h windows.HWND, index uintptr) uintptr {
	r, _, _ := procGetWindowLongPtr.Call(uintptr(h), index)
	return r
}

func ancestor(h windows.HWND, flag uintptr) windows.HWND {
	r, _, _ := procGetAncestor.Call(uintptr(h), flag)
	return windows.HWND(r)
}

func windowTitle(h windows.HWND) string {
	n, _, _ := procGetWindowTextLenW.Call(uintptr(h))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func className(h windows.HWND) string {
	buf := make([]uint16, 256)
	n, err := windows.GetClassName(h, &buf[0], int32(len(buf)))
	if err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func cloaked(h windows.HWND) bool {
	var v uint32
	if err := windows.DwmGetWindowAttribute(h, dwmwaCloaked, unsafe.Pointer(&v), 4); err != nil {
		return false
	}
	return v != 0
}

// inAltTab is the test Alt-Tab applies (after Raymond Chen, "Which windows
// appear in the Alt+Tab list?"): visible, not cloaked (another virtual
// desktop, a suspended app), not a tool window unless it asks to be an app
// window, and the last active popup of its root owner.
func inAltTab(h windows.HWND) bool {
	if !windows.IsWindowVisible(h) || cloaked(h) {
		return false
	}
	ex := windowLong(h, gwlExStyle)
	if ex&wsExAppWindow == 0 {
		if ex&(wsExToolWindow|wsExNoActivate) != 0 {
			return false
		}
		if owner, _, _ := procGetWindow.Call(uintptr(h), gwOwner); owner != 0 {
			return false
		}
	}
	walk := ancestor(h, gaRootOwner)
	for {
		r, _, _ := procGetLastActivePopup.Call(uintptr(walk))
		try := windows.HWND(r)
		if try == walk || windows.IsWindowVisible(try) {
			break
		}
		walk = try
	}
	if walk != h && ex&wsExAppWindow == 0 {
		return false
	}
	return !notInAltTab[className(h)]
}

// processPath is the program a window belongs to. A UWP app's frame belongs
// to ApplicationFrameHost; its content window, a child, to the app itself.
func processPath(h windows.HWND) string {
	path := pathOfWindowProcess(h)
	if !strings.EqualFold(filepath.Base(path), "ApplicationFrameHost.exe") {
		return path
	}
	var framePID uint32
	windows.GetWindowThreadProcessId(h, &framePID)
	for _, child := range childWindows(h) {
		var pid uint32
		windows.GetWindowThreadProcessId(child, &pid)
		if pid != 0 && pid != framePID {
			if p := pathOfWindowProcess(child); p != "" {
				return p
			}
		}
	}
	return path
}

var (
	childMu       sync.Mutex
	childFound    []windows.HWND
	childCallback = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		childFound = append(childFound, h)
		return 1
	})
)

func childWindows(h windows.HWND) []windows.HWND {
	childMu.Lock()
	defer childMu.Unlock()
	childFound = childFound[:0]
	windows.EnumChildWindows(h, childCallback, nil)
	return append([]windows.HWND(nil), childFound...)
}

func pathOfWindowProcess(h windows.HWND) string {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(h, &pid); err != nil || pid == 0 {
		return ""
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(p)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(p, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func appName(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// cleanTitle keeps a title to one line of printable text, at most
// maxTitleRunes long.
func cleanTitle(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxTitleRunes {
			b.WriteString("…")
			break
		}
		if r < 0x20 || r == 0x7f || (r >= 0x200b && r <= 0x200f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// winIcons remembers each window's icon, so a walk every second doesn't
// draw icons again; entries of windows that are gone are dropped.
var (
	winIconsMu sync.Mutex
	winIcons   = map[windows.HWND][]byte{}
)

// altTabWindows lists the first max windows of the Alt-Tab list, in its
// order (the most recently used first), with their icons.
func altTabWindows(max int) ([]window, error) {
	var (
		out   []window
		hwnds []windows.HWND
		paths []string
	)
	for _, h := range topLevelWindows() {
		if len(out) >= max {
			break
		}
		if !inAltTab(h) {
			continue
		}
		title := cleanTitle(windowTitle(h))
		if title == "" {
			continue
		}
		path := processPath(h)
		out = append(out, window{ID: strconv.FormatUint(uint64(h), 10), Title: title, App: appName(path)})
		hwnds, paths = append(hwnds, h), append(paths, path)
	}
	winIconsMu.Lock()
	defer winIconsMu.Unlock()
	keep := map[windows.HWND][]byte{}
	for i := range out {
		h := hwnds[i]
		icon, ok := winIcons[h]
		if !ok {
			icon = windowIconPNG(h, paths[i])
		}
		keep[h] = icon
		out[i].Icon = icon
	}
	if len(keep) <= iconCacheEntries {
		winIcons = keep
	}
	return out, nil
}

// windowIconPNG is the icon Alt-Tab shows for a window: the one the window
// gives (WM_GETICON), its class's, or its program's.
func windowIconPNG(h windows.HWND, path string) []byte {
	var icon uintptr
	procSendMessageTimeout.Call(uintptr(h), wmGetIcon, iconBig, 0, smtoAbortIfHung|smtoBlock, 200, uintptr(unsafe.Pointer(&icon)))
	if icon == 0 {
		icon, _, _ = procGetClassLongPtr.Call(uintptr(h), gclpHIcon)
	}
	if icon != 0 {
		if b := iconPNG(icon); b != nil {
			return b
		}
	}
	if path == "" {
		return nil
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var large uintptr
	if n, _, _ := procExtractIconEx.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&large)), 0, 1); n == 0 || large == 0 {
		return nil
	}
	defer procDestroyIcon.Call(large)
	return iconPNG(large)
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  windows.Handle
	HbmColor windows.Handle
}

type bitmapObject struct {
	Type       int32
	Width      int32
	Height     int32
	WidthBytes int32
	Planes     uint16
	BitsPixel  uint16
	Bits       uintptr
}

// iconPNG draws an icon handle into a PNG with its transparency: the colour
// bitmap's alpha, or for an icon without one, its mask.
func iconPNG(icon uintptr) []byte {
	var ii iconInfo
	if r, _, _ := procGetIconInfo.Call(icon, uintptr(unsafe.Pointer(&ii))); r == 0 {
		return nil
	}
	defer procDeleteObject.Call(uintptr(ii.HbmMask))
	if ii.HbmColor == 0 { // a monochrome icon: rare, not worth drawing
		return nil
	}
	defer procDeleteObject.Call(uintptr(ii.HbmColor))
	var bm bitmapObject
	if r, _, _ := procGetObject.Call(uintptr(ii.HbmColor), unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil
	}
	w, h := int(bm.Width), int(bm.Height)
	if w <= 0 || h <= 0 || w > 256 || h > 256 {
		return nil
	}
	color, ok := dibits(ii.HbmColor, w, h)
	if !ok {
		return nil
	}
	hasAlpha := false
	for i := 3; i < len(color); i += 4 {
		if color[i] != 0 {
			hasAlpha = true
			break
		}
	}
	var mask []byte
	if !hasAlpha {
		if mask, ok = dibits(ii.HbmMask, w, h); !ok {
			return nil
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		b, g, r, a := color[4*i], color[4*i+1], color[4*i+2], color[4*i+3]
		if !hasAlpha {
			a = 255
			if mask[4*i] != 0 { // a set mask bit is transparent
				a = 0
			}
		}
		img.Pix[4*i], img.Pix[4*i+1], img.Pix[4*i+2], img.Pix[4*i+3] = r, g, b, a
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil
	}
	return out.Bytes()
}

// dibits reads a bitmap as 32-bit BGRA rows, top to bottom.
func dibits(bmp windows.Handle, w, h int) ([]byte, bool) {
	dc, _, _ := procGetDC.Call(0)
	if dc == 0 {
		return nil, false
	}
	defer procReleaseDC.Call(0, dc)
	bi := bitmapInfoHeader{Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32, Compression: biRGB}
	bi.Size = uint32(unsafe.Sizeof(bi))
	// BITMAPINFO: the header and room for a colour table GetDIBits may write.
	info := struct {
		Header bitmapInfoHeader
		Colors [256]uint32
	}{Header: bi}
	buf := make([]byte, 4*w*h)
	r, _, _ := procGetDIBits.Call(dc, uintptr(bmp), 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&info)), dibRGBColors)
	return buf, int(r) == h
}

// isFront reports whether h (or a popup it owns, like its own dialog) is
// the foreground window.
func isFront(h windows.HWND) bool {
	fg := windows.GetForegroundWindow()
	return fg == h || (fg != 0 && ancestor(fg, gaRootOwner) == h)
}

// bringToFront makes h the foreground window and checks that it is.
//
// Windows lets a program take the foreground only in some cases (it got
// the last input, or it is the foreground program), so a plain
// SetForegroundWindow from the agent mostly makes the taskbar button flash
// and leaves the old window in front. Steps, each checked: restore a
// minimized window; the plain call; the same while attached to the input
// of the foreground thread; then after two taps of Alt (the agent sent the
// last input, which lifts the lock; two so no menu bar stays active in the
// old window), attached again; last SwitchToThisWindow, Alt-Tab's own call.
//
// It returns the step that worked.
func bringToFront(h windows.HWND) (string, error) {
	if !windows.IsWindow(h) {
		return "", errors.New("that window is gone")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if r, _, _ := procIsIconic.Call(uintptr(h)); r != 0 {
		procShowWindow.Call(uintptr(h), swRestore)
	}
	settle := func() bool {
		for i := 0; i < 6; i++ {
			if isFront(h) {
				return true
			}
			time.Sleep(25 * time.Millisecond)
		}
		return false
	}
	set := func(attach bool) bool {
		if attach {
			me := windows.GetCurrentThreadId()
			if fgThread, _ := windows.GetWindowThreadProcessId(windows.GetForegroundWindow(), nil); fgThread != 0 && fgThread != me {
				if r, _, _ := procAttachThreadInput.Call(uintptr(me), uintptr(fgThread), 1); r != 0 {
					defer procAttachThreadInput.Call(uintptr(me), uintptr(fgThread), 0)
				}
			}
		}
		procBringWindowToTop.Call(uintptr(h))
		procSetForegroundWnd.Call(uintptr(h))
		return settle()
	}
	switch {
	case isFront(h):
		return "already", nil
	case set(false):
		return "plain", nil
	case set(true):
		return "attached", nil
	}
	for i := 0; i < 2; i++ {
		keyEvent(vkMenu, false, false)
		keyEvent(vkMenu, false, true)
	}
	if set(true) {
		return "alt", nil
	}
	procSwitchToThisWindow.Call(uintptr(h), 1)
	if settle() {
		return "switch", nil
	}
	return "", fmt.Errorf("windows did not let %q come to the front", windowTitle(h))
}

func platformListWindows(max int) ([]window, error) { return altTabWindows(max) }

func platformFocusWindow(w window) error {
	h, err := strconv.ParseUint(w.ID, 10, 64)
	if err != nil {
		return fmt.Errorf("not a window id: %q", w.ID)
	}
	_, err = bringToFront(windows.HWND(uintptr(h)))
	return err
}
