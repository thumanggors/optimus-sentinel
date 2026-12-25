package tray

import (
	"errors"
	"runtime"
	"sync/atomic"
	"time"

	"optimus-sentinel/internal/notify"
)

// AppID is the AppUserModelID of the program. The shortcut that the installer puts in
// the Start Menu has the same one: Windows shows toasts only for an id that it knows
// from there, and takes the name of the sender from the shortcut.
const AppID = "OptimusSentinel.OptimusSentinel"

// Scheme is the URL scheme that the installer registers. An address of it opens the
// window, whatever else it says.
const Scheme = "optimus-sentinel"

// toastTimeout is how long a message may wait for the toast. The first one
// after logon can take a while.
const toastTimeout = 10 * time.Second

// preparedToast is ready to be shown. All three run on the thread that made it.
type preparedToast struct {
	show        func() error
	hide, close func()
}

// prepareToast is replaced in tests, which show nothing.
var prepareToast = prepareWindowsToast

// Who brings a message to the user. It changes from undecided to one of the
// others, and from byToast to byBalloon if the toast fails later.
const (
	undecided = iota
	byToast
	byBalloon
)

// toast shows m as a toast. It returns false if the caller has to show the balloon. Windows can keep a call waiting, so it runs on a
// goroutine of its own; while one hangs, there are no further toasts.
func (t *Tray) toast(m notify.Message) bool {
	if !t.toasting.CompareAndSwap(false, true) {
		return false
	}
	var by atomic.Int32
	clicked := func() { postMessage(t.hwnd, wmOpen) }
	failed := func() {
		if by.Swap(byBalloon) != byBalloon {
			t.mu.Lock()
			t.late = append(t.late, m) // lost if the tray ends before the balloon is out
			t.mu.Unlock()
			postMessage(t.hwnd, wmLate)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer t.toasting.Store(false) // before done: the next message may come at once
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, err := prepareToast(m, t.Link, clicked, failed)
		if err != nil {
			if errors.Is(err, errSwitchedOff) && !m.Critical { // see Notify
				by.CompareAndSwap(undecided, byToast)
			}
			return
		}
		defer p.close()
		if by.Load() != undecided || p.show() != nil {
			return
		}
		if !by.CompareAndSwap(undecided, byToast) { // too late: the user has the balloon
			p.hide() // until then both can be on the screen
		}
	}()
	timeout := time.NewTimer(toastTimeout)
	defer timeout.Stop()
	select {
	case <-done:
	case <-timeout.C:
	case <-t.ended:
	}
	return !by.CompareAndSwap(undecided, byBalloon)
}

// showLate shows balloons for toasts that failed after Windows had taken them. What
// Windows refuses is tried again with the timer. It runs on the thread of the icon,
// with t.mu locked.
func (t *Tray) showLate() {
	for t.ready && len(t.late) > 0 {
		if t.balloon(t.late[0]) != nil {
			setTimer(t.hwnd)
			return
		}
		t.late = t.late[1:]
	}
}
