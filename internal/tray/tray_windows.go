// Package tray shows the icon of the program in the notification area of Windows,
// and alerts as notifications.
package tray

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/notify"
)

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmContextMenu     = 0x007B
	wmTimer           = 0x0113
	wmIcon            = 0x8001 // WM_APP + 1: something happened to the icon
	wmStop            = 0x8002
	wmOpen            = 0x8003 // a toast was clicked
	wmLate            = 0x8004 // a toast failed that Windows had taken

	// What happened, in version 4 of the interface.
	ninSelect       = 0x0400
	ninKeySelect    = 0x0401
	ninBalloonClick = 0x0405

	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nimSetVersion = 4

	nifMessage = 0x01
	nifIcon    = 0x02
	nifTip     = 0x04
	nifInfo    = 0x10
	nifShowTip = 0x80 // version 4 has no tooltip without it

	niifWarning          = 0x02
	niifError            = 0x03
	niifRespectQuietTime = 0x80

	menuOpen  = 1
	menuQuit  = 2
	menuAllow = 3

	retryMilliseconds = 2000
)

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	size            uint32
	hwnd            uintptr
	id              uint32
	flags           uint32
	callbackMessage uint32
	icon            uintptr
	tip             [128]uint16
	state           uint32
	stateMask       uint32
	info            [256]uint16
	version         uint32
	infoTitle       [64]uint16
	infoFlags       uint32
	guid            windows.GUID
	balloonIcon     uintptr
}

// put writes text into a field of notifyIconData, shortened to what fits.
func put(field []uint16, text string) {
	clear(field[copy(field, shorten(text, len(field)-1)):])
}

// shorten returns at most limit units, and never half of a character.
func shorten(text string, limit int) []uint16 {
	var units []uint16
	for _, r := range text {
		if r == 0 { // would end the text
			r = ' '
		}
		units = utf16.AppendRune(units, r)
	}
	if len(units) > limit {
		units = units[:limit-1]
		if last := units[len(units)-1]; last >= 0xD800 && last < 0xDC00 { // half of a character
			units = units[:len(units)-1]
		}
		units = append(units, '…')
	}
	return units
}

// Tray is the icon. Set the fields before Run. OnOpen, OnQuit and OnAllow run on the
// thread of the icon and must not wait. OnQuit should end the context of Run. OnAllow
// should show where the user can let critical alerts through.
type Tray struct {
	Tooltip                 string
	OnOpen, OnQuit, OnAllow func()

	// Link says that an address of Scheme opens the same window as OnOpen. A click on a
	// toast then works from the notification list too, also after this process
	// has ended. Without it, only a click on the screen is certain to reach OnOpen.
	Link bool

	// OnReady is called each time the icon has been added, also after Explorer has started
	// again. As with the others, it must not wait. It may be nil.
	OnReady func()

	hwnd           uintptr // set by Run before anything else uses it
	taskbarCreated uint32
	ended          <-chan struct{} // as hwnd; closed when Run has to end

	toasting atomic.Bool // a toast is on its way to Windows

	mu    sync.Mutex
	icon  uintptr
	ready bool             // the icon is there
	late  []notify.Message // whose toast failed, and that still need a balloon
}

var errNotReady = errors.New("ikon di area notifikasi belum siap")

// Run shows the icon until ctx ends.
func (t *Tray) Run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.taskbarCreated = registerTaskbarCreated()
	hwnd, err := createWindow(t)
	if err != nil {
		return fmt.Errorf("jendela ikon tidak bisa dibuat: %w", err)
	}
	t.hwnd, t.ended = hwnd, ctx.Done()
	t.add()
	defer t.remove()
	stop := context.AfterFunc(ctx, func() { postMessage(hwnd, wmStop) })
	defer stop()
	return messageLoop()
}

func (t *Tray) add() {
	if t.addIcon() && t.OnReady != nil {
		t.OnReady()
	}
}

// addIcon tells whether the icon is there. When a user logs on, the taskbar may not be
// there yet.
func (t *Tray) addIcon() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.icon != 0 {
		destroyIcon(t.icon)
	}
	t.icon = loadIcon(t.hwnd) // in the size for the present scale of the display
	d := t.data(nifMessage | nifIcon | nifTip | nifShowTip)
	d.callbackMessage, d.icon = wmIcon, t.icon
	put(d.tip[:], t.Tooltip)
	// It cannot be added when it is there already, also when that was not reported.
	t.ready = shellNotify(nimAdd, d) || shellNotify(nimModify, d)
	if t.ready {
		d.version = 4
		t.ready = shellNotify(nimSetVersion, d)
	}
	if t.ready {
		killTimer(t.hwnd)
		t.showLate()
	} else {
		setTimer(t.hwnd)
	}
	return t.ready
}

func (t *Tray) remove() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.icon == 0 {
		return
	}
	shellNotify(nimDelete, t.data(0))
	destroyIcon(t.icon)
	t.icon, t.ready = 0, false
}

func (t *Tray) data(flags uint32) *notifyIconData {
	return &notifyIconData{size: uint32(unsafe.Sizeof(notifyIconData{})), hwnd: t.hwnd, id: 1, flags: flags}
}

// Notify shows m. It can be called from any goroutine. An error means that it was
// not shown. No error means only that Windows took it: it may still keep it back.
//
// Every message is a toast, because a click on a balloon in the notification list does
// not reach this process. A critical one also asks to get past Do Not Disturb. Without a
// toast there is a balloon, which Windows 11 always keeps back in that mode.
//
// If the user has switched off the notifications of this program, only a critical message
// still becomes a balloon. That has another sender in Windows, so for all others it would
// get around the choice of the user, and they count as shown.
func (t *Tray) Notify(m notify.Message) error {
	t.mu.Lock()
	ready := t.ready
	t.mu.Unlock() // the thread of the icon must not wait for a toast
	if !ready {
		return errNotReady
	}
	if t.toast(m) {
		return nil
	}
	select {
	case <-t.ended: // a balloon would go away with the icon
		return errNotReady
	default:
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ready {
		return errNotReady
	}
	return t.balloon(m)
}

// balloon needs t.mu locked, and the icon.
func (t *Tray) balloon(m notify.Message) error {
	d := t.data(nifInfo)
	put(d.infoTitle[:], m.Title)
	put(d.info[:], m.Body)
	d.infoFlags = niifWarning | niifRespectQuietTime
	if m.Critical { // cannot wait: what quiet time holds back is not shown again
		d.infoFlags = niifError
	}
	if !shellNotify(nimModify, d) {
		return errors.New("Windows menolak notifikasi")
	}
	return nil
}

// SetTooltip can be called from any goroutine.
func (t *Tray) SetTooltip(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s == t.Tooltip {
		return
	}
	t.Tooltip = s
	if t.ready {
		d := t.data(nifTip | nifShowTip)
		put(d.tip[:], s)
		shellNotify(nimModify, d)
	}
}

// handle is the window procedure.
func (t *Tray) handle(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case t.taskbarCreated: // Explorer has started again, or the scale has changed
		t.add()
	case wmTimer:
		t.add()
	case wmIcon:
		t.clicked(hwnd, wParam, lParam&0xFFFF)
	case wmOpen:
		t.OnOpen()
	case wmLate:
		t.mu.Lock()
		t.showLate()
		t.mu.Unlock()
	case wmStop, wmClose:
		endMenu()
		destroyWindow(hwnd)
	case wmDestroy:
		t.remove()
		postQuit()
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wParam != 0 { // Windows may end the process as soon as this returns
			t.remove()
			t.OnQuit()
		}
	default:
		return defWindowProc(hwnd, message, wParam, lParam)
	}
	return 0
}

func (t *Tray) clicked(hwnd, position, event uintptr) {
	switch event {
	case ninSelect, ninKeySelect, ninBalloonClick:
		t.OnOpen()
	case wmContextMenu:
		switch showMenu(hwnd, int(int16(position)), int(int16(position>>16)), UrgentBlocked()) {
		case menuOpen:
			t.OnOpen()
		case menuQuit:
			t.OnQuit()
		case menuAllow:
			t.OnAllow()
		}
	}
}
