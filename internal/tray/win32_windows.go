package tray

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	pAppendMenu            = user32.NewProc("AppendMenuW")
	pCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	pCreateWindowEx        = user32.NewProc("CreateWindowExW")
	pDefWindowProc         = user32.NewProc("DefWindowProcW")
	pDestroyIcon           = user32.NewProc("DestroyIcon")
	pDestroyMenu           = user32.NewProc("DestroyMenu")
	pDestroyWindow         = user32.NewProc("DestroyWindow")
	pDispatchMessage       = user32.NewProc("DispatchMessageW")
	pEndMenu               = user32.NewProc("EndMenu")
	pGetDpiForWindow       = user32.NewProc("GetDpiForWindow")
	pGetMessage            = user32.NewProc("GetMessageW")
	pGetSystemMetricsDpi   = user32.NewProc("GetSystemMetricsForDpi")
	pKillTimer             = user32.NewProc("KillTimer")
	pLoadIcon              = user32.NewProc("LoadIconW")
	pLoadImage             = user32.NewProc("LoadImageW")
	pPostMessage           = user32.NewProc("PostMessageW")
	pPostQuitMessage       = user32.NewProc("PostQuitMessage")
	pRegisterClassEx       = user32.NewProc("RegisterClassExW")
	pRegisterWindowMessage = user32.NewProc("RegisterWindowMessageW")
	pSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	pSetMenuDefaultItem    = user32.NewProc("SetMenuDefaultItem")
	pSetTimer              = user32.NewProc("SetTimer")
	pTrackPopupMenuEx      = user32.NewProc("TrackPopupMenuEx")
	pTranslateMessage      = user32.NewProc("TranslateMessage")
	pShellNotifyIcon       = shell32.NewProc("Shell_NotifyIconW")
)

const className = "OptimusSentinelTray"

// Replaced in tests, which touch neither the desktop nor its notification area.
var (
	shellNotify = func(message uint32, d *notifyIconData) bool {
		ok, _, _ := pShellNotifyIcon.Call(uintptr(message), uintptr(unsafe.Pointer(d)))
		return ok != 0
	}
	registerTaskbarCreated = func() uint32 {
		name, _ := windows.UTF16PtrFromString("TaskbarCreated")
		id, _, _ := pRegisterWindowMessage.Call(uintptr(unsafe.Pointer(name)))
		return uint32(id)
	}
	createWindow  = create
	messageLoop   = loop
	loadIcon      = load
	showMenu      = menu
	destroyIcon   = func(icon uintptr) { pDestroyIcon.Call(icon) }
	destroyWindow = func(hwnd uintptr) { pDestroyWindow.Call(hwnd) }
	endMenu       = func() { pEndMenu.Call() }
	postMessage   = func(hwnd uintptr, message uint32) { pPostMessage.Call(hwnd, uintptr(message), 0, 0) }
	postQuit      = func() { pPostQuitMessage.Call(0) }
	setTimer      = func(hwnd uintptr) { pSetTimer.Call(hwnd, 1, retryMilliseconds, 0) }
	killTimer     = func(hwnd uintptr) { pKillTimer.Call(hwnd, 1) }
	defWindowProc = func(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
		r, _, _ := pDefWindowProc.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}

	// urgentSetting reads the switch for important notifications of this program in the
	// Settings of Windows. The value is not documented. On Windows 11 build 26300 it was 0
	// after the first urgent toast, and 1 after the user had allowed them.
	urgentSetting = func() (uint64, error) {
		k, err := registry.OpenKey(registry.CURRENT_USER,
			`Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\`+AppID, registry.QUERY_VALUE)
		if err != nil {
			return 0, err
		}
		defer k.Close()
		value, _, err := k.GetIntegerValue("AllowUrgentNotifications")
		return value, err
	}
)

type wndClassEx struct {
	size, style                        uint32
	wndProc                            uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	iconSmall                          uintptr
}

// current is the tray of the window. A process has one, and callbacks are never freed.
var (
	current  *Tray
	register = sync.OnceValue(func() error {
		name, _ := windows.UTF16PtrFromString(className)
		c := wndClassEx{instance: instance(), className: name,
			wndProc: windows.NewCallback(func(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
				return current.handle(hwnd, message, wParam, lParam)
			})}
		c.size = uint32(unsafe.Sizeof(c))
		if atom, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&c))); atom == 0 {
			return fmt.Errorf("RegisterClassEx: %w", err)
		}
		return nil
	})
)

func instance() uintptr {
	var h windows.Handle
	windows.GetModuleHandleEx(0, nil, &h)
	return uintptr(h)
}

// create makes the window that receives the messages. It is never visible, but no
// message-only window: those get neither TaskbarCreated nor the end of the session.
func create(t *Tray) (uintptr, error) {
	current = t
	if err := register(); err != nil {
		return 0, err
	}
	const toolWindow, popup = 0x80, 0x80000000
	name, _ := windows.UTF16PtrFromString(className)
	hwnd, _, err := pCreateWindowEx.Call(toolWindow, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)),
		popup, 0, 0, 0, 0, 0, 0, instance(), 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowEx: %w", err)
	}
	return hwnd, nil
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

// load returns the icon of the program in the size of the notification area on the
// primary display, where the window is.
func load(hwnd uintptr) uintptr {
	const smallWidth, smallHeight, imageIcon, applicationIcon = 49, 50, 1, 32512
	dpi, _, _ := pGetDpiForWindow.Call(hwnd)
	w, _, _ := pGetSystemMetricsDpi.Call(smallWidth, dpi)
	h, _, _ := pGetSystemMetricsDpi.Call(smallHeight, dpi)
	name, _ := windows.UTF16PtrFromString("APP") // in cmd/sentinel/winres
	icon, _, _ := pLoadImage.Call(instance(), uintptr(unsafe.Pointer(name)), imageIcon, w, h, 0)
	if icon == 0 { // DestroyIcon leaves this one, which is shared, alone
		icon, _, _ = pLoadIcon.Call(0, applicationIcon)
	}
	return icon
}

// UrgentBlocked tells whether Windows keeps critical alerts in the notification list
// while Do Not Disturb is on, because the user has not allowed them yet. Without a clear
// answer it is false.
func UrgentBlocked() bool {
	value, err := urgentSetting()
	return err == nil && value == 0
}

type entry struct {
	id   uintptr
	text string
}

func entries(blocked bool) []entry {
	list := []entry{{menuOpen, "Buka Optimus Sentinel"}}
	if blocked {
		list = append(list, entry{menuAllow, "Izinkan alert kritis saat Jangan Ganggu..."})
	}
	return append(list, entry{menuQuit, "Keluar"})
}

func menu(hwnd uintptr, x, y int, blocked bool) uintptr {
	const rightButton, noNotify, returnCommand = 0x02, 0x80, 0x100
	m, _, _ := pCreatePopupMenu.Call()
	if m == 0 {
		return 0
	}
	defer pDestroyMenu.Call(m)
	for _, e := range entries(blocked) {
		p, _ := windows.UTF16PtrFromString(e.text)
		pAppendMenu.Call(m, 0, e.id, uintptr(unsafe.Pointer(p)))
	}
	pSetMenuDefaultItem.Call(m, menuOpen, 0)
	// Without these two a click elsewhere does not close the menu.
	pSetForegroundWindow.Call(hwnd)
	chosen, _, _ := pTrackPopupMenuEx.Call(m, rightButton|noNotify|returnCommand, uintptr(x), uintptr(y), hwnd, 0)
	postMessage(hwnd, 0)
	return chosen
}
