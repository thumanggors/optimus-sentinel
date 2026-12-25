//go:build amd64

package window

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	className = "OptimusSentinelWindow"

	wmDestroy       = 0x0002
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmGetMinMaxInfo = 0x0024
	wmDPIChanged    = 0x02E0
	wmRun           = 0x8001 // WM_APP + 1

	overlappedWindow = 0x00CF0000
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	pAdjustWindowRectExForDpi = user32.NewProc("AdjustWindowRectExForDpi")
	pCreateWindowEx           = user32.NewProc("CreateWindowExW")
	pDefWindowProc            = user32.NewProc("DefWindowProcW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pDispatchMessage          = user32.NewProc("DispatchMessageW")
	pFindWindow               = user32.NewProc("FindWindowW")
	pGetClientRect            = user32.NewProc("GetClientRect")
	pGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	pGetKeyState              = user32.NewProc("GetKeyState")
	pGetMessage               = user32.NewProc("GetMessageW")
	pGetMonitorInfo           = user32.NewProc("GetMonitorInfoW")
	pGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	pIsIconic                 = user32.NewProc("IsIconic")
	pLoadCursor               = user32.NewProc("LoadCursorW")
	pLoadImage                = user32.NewProc("LoadImageW")
	pMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	pPostMessage              = user32.NewProc("PostMessageW")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pRegisterClassEx          = user32.NewProc("RegisterClassExW")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pSetWindowPos             = user32.NewProc("SetWindowPos")
	pShowWindow               = user32.NewProc("ShowWindow")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pCreateSolidBrush         = gdi32.NewProc("CreateSolidBrush")
	pDwmSetWindowAttribute    = dwmapi.NewProc("DwmSetWindowAttribute")
)

// Replaced in tests.
var (
	findWindow = func() uintptr {
		name, _ := windows.UTF16PtrFromString(className)
		hwnd, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(name)), 0)
		return hwnd
	}
	isMinimised = func(hwnd uintptr) bool {
		r, _, _ := pIsIconic.Call(hwnd)
		return r != 0
	}
	restoreWindow = func(hwnd uintptr) {
		const restore = 9
		pShowWindow.Call(hwnd, restore)
	}
	setForeground = func(hwnd uintptr) { pSetForegroundWindow.Call(hwnd) }
)

func postMessage(hwnd uintptr, message uint32) { pPostMessage.Call(hwnd, uintptr(message), 0, 0) }
func destroyWindow(hwnd uintptr)               { pDestroyWindow.Call(hwnd) }

// Raise brings the window of another process of this program to the front. It returns
// false if there is none.
func Raise() bool {
	hwnd := findWindow()
	if hwnd == 0 {
		return false
	}
	if isMinimised(hwnd) {
		restoreWindow(hwnd)
	}
	setForeground(hwnd)
	return true
}

// isReload is about F5 and Ctrl+R, with any other modifier, and the reload key that
// some keyboards have.
func isReload(key uint32, control bool) bool {
	const f5, browserRefresh = 0x74, 0xA8
	return key == f5 || key == browserRefresh || key == 'R' && control
}

func controlPressed() bool {
	const control = 0x11
	r, _, _ := pGetKeyState.Call(control)
	return int16(r) < 0
}

type rect struct{ left, top, right, bottom int32 }

func (r rect) width() int32  { return r.right - r.left }
func (r rect) height() int32 { return r.bottom - r.top }

func scale(units int, dpi uint32) int32 { return int32(units * int(dpi) / 96) }

// placed returns a window of the size centred in area, and not larger than that.
func placed(width, height int32, area rect) rect {
	width, height = min(width, area.width()), min(height, area.height())
	left, top := area.left+(area.width()-width)/2, area.top+(area.height()-height)/2
	return rect{left, top, left + width, top + height}
}

func clientRect(hwnd uintptr) rect {
	var r rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func dpiOf(hwnd uintptr) uint32 {
	dpi, _, _ := pGetDpiForWindow.Call(hwnd)
	return uint32(dpi)
}

// outer returns the size of a window around content of the given size.
func outer(width, height int, dpi uint32) (int32, int32) {
	r := rect{0, 0, scale(width, dpi), scale(height, dpi)}
	pAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), overlappedWindow, 0, 0, uintptr(dpi))
	return r.width(), r.height()
}

type wndClassEx struct {
	size, style                        uint32
	wndProc                            uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	iconSmall                          uintptr
}

func (w *window) create(title string) error {
	text, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	name, _ := windows.UTF16PtrFromString(className)
	iconName, _ := windows.UTF16PtrFromString("APP") // in cmd/sentinel/winres
	var h windows.Handle
	windows.GetModuleHandleEx(0, nil, &h)
	instance := uintptr(h)
	icon := func(widthMetric, heightMetric uintptr) uintptr {
		const imageIcon = 1
		x, _, _ := pGetSystemMetrics.Call(widthMetric)
		y, _, _ := pGetSystemMetrics.Call(heightMetric)
		i, _, _ := pLoadImage.Call(instance, uintptr(unsafe.Pointer(iconName)), imageIcon, x, y, 0)
		return i
	}
	const arrow = 32512
	cursor, _, _ := pLoadCursor.Call(0, arrow)
	// A COLORREF has blue in front. The colour is there before WebView2 is.
	brush, _, _ := pCreateSolidBrush.Call(background>>16&0xFF | background&0xFF00 | background&0xFF<<16)
	c := wndClassEx{instance: instance, className: name, cursor: cursor, background: brush,
		icon: icon(11, 12), iconSmall: icon(49, 50), wndProc: windows.NewCallback(w.handle)}
	c.size = uint32(unsafe.Sizeof(c))
	if atom, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&c))); atom == 0 {
		return fmt.Errorf("jendela tidak bisa dibuat: RegisterClassEx: %w", err)
	}

	const useDefault = 0x80000000
	w.hwnd, _, err = pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(text)), overlappedWindow,
		useDefault, useDefault, useDefault, useDefault, 0, 0, instance, 0)
	if w.hwnd == 0 {
		return fmt.Errorf("jendela tidak bisa dibuat: CreateWindowEx: %w", err)
	}
	const darkMode = 20 // DWMWA_USE_IMMERSIVE_DARK_MODE, ignored where it is not known
	on := int32(1)
	pDwmSetWindowAttribute.Call(w.hwnd, darkMode, uintptr(unsafe.Pointer(&on)), unsafe.Sizeof(on))

	// Only now is it known on which display it is, with which scale.
	width, height := outer(startWidth, startHeight, dpiOf(w.hwnd))
	w.place(placed(width, height, workArea(w.hwnd)))
	const showNormal = 1
	pShowWindow.Call(w.hwnd, showNormal)
	return nil
}

func workArea(hwnd uintptr) rect {
	const nearest = 2
	monitor, _, _ := pMonitorFromWindow.Call(hwnd, nearest)
	info := struct {
		size          uint32
		monitor, work rect
		flags         uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	pGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info.work
}

func (w *window) place(r rect) {
	const noZOrder, noActivate = 0x4, 0x10
	pSetWindowPos.Call(w.hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.width()), uintptr(r.height()), noZOrder|noActivate)
}

type minMaxInfo struct {
	_, _, _            [2]int32
	minTrack, maxTrack [2]int32
}

func (w *window) handle(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmRun:
		w.runQueue()
	case wmSize:
		w.resize()
	case wmMove:
		w.moved()
	case wmSetFocus:
		w.focus()
	case wmDPIChanged: // Windows suggests the place and size for the new scale
		w.place(**(**rect)(unsafe.Pointer(&lParam)))
	case wmGetMinMaxInfo:
		width, height := outer(minWidth, minHeight, dpiOf(hwnd))
		(*(**minMaxInfo)(unsafe.Pointer(&lParam))).minTrack = [2]int32{width, height}
	case wmDestroy:
		w.destroyed()
		pPostQuitMessage.Call(0)
	default:
		r, _, _ := pDefWindowProc.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	return 0
}

func loop() error {
	var msg struct {
		hwnd           uintptr
		message        uint32
		wParam, lParam uintptr
		time           uint32
		x, y           int32
		private        uint32
	}
	for {
		r, _, err := pGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(r) {
		case 0:
			return nil
		case -1:
			return fmt.Errorf("GetMessage: %w", err)
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
