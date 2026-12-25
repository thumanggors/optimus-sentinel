package tray

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/notify"
)

func TestSizeOfTheStructure(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("another layout")
	}
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Errorf("%d bytes, want 976", got)
	}
}

func TestPutText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"abc", "abc"},
		{"abcdefg", "abcdefg"},
		{"abcdefgh", "abcdef…"},
		{"abcde😀", "abcde😀"},
		{"abcdef😀", "abcdef…"},
		{"abcde😀x", "abcde…"}, // not half of the character
		{"😀😀😀😀", "😀😀😀…"},
		{"a\x00b", "a b"},
	} {
		var field [8]uint16
		for i := range field {
			field[i] = 'z'
		}
		put(field[:], tc.in)
		if got := windows.UTF16ToString(field[:]); got != tc.want || !slices.Contains(field[:], 0) {
			t.Errorf("%q: %q", tc.in, got)
		}
	}
}

// shell stands in for the notification area.
type shell struct {
	calls   []uint32
	last    notifyIconData
	present bool
	down    bool
}

func (s *shell) notify(message uint32, d *notifyIconData) bool {
	s.calls, s.last = append(s.calls, message), *d
	switch {
	case s.down:
		return false
	case message == nimAdd:
		ok := !s.present
		s.present = true
		return ok
	case message == nimDelete:
		s.present = false
		return true
	}
	return s.present
}

type desktop struct {
	shell
	timer   bool
	destroy int
	menu    uintptr
	offered bool // the menu had the entry about the permission
}

// setup replaces every call to Windows and returns a tray whose window is there.
func setup(t *testing.T) (*Tray, *desktop, *[]string) {
	t.Helper()
	d := &desktop{}
	replace(t, &shellNotify, d.notify)
	replace(t, &setTimer, func(uintptr) { d.timer = true })
	replace(t, &killTimer, func(uintptr) { d.timer = false })
	replace(t, &destroyWindow, func(uintptr) { d.destroy++ })
	replace(t, &postQuit, func() {})
	replace(t, &endMenu, func() {})
	replace(t, &loadIcon, func(uintptr) uintptr { return 5 })
	replace(t, &destroyIcon, func(uintptr) {})
	replace(t, &showMenu, func(_ uintptr, _, _ int, blocked bool) uintptr { d.offered = blocked; return d.menu })
	replace(t, &urgentSetting, func() (uint64, error) { return 1, nil })
	replace(t, &prepareToast, func(notify.Message, bool, func(), func()) (*preparedToast, error) {
		return nil, errors.New("no toasts")
	})
	replace(t, &defWindowProc, func(uintptr, uint32, uintptr, uintptr) uintptr { return 77 })
	var events []string
	tr := &Tray{Tooltip: "Optimus Sentinel",
		OnOpen: func() { events = append(events, "open") }, OnQuit: func() { events = append(events, "quit") },
		OnAllow: func() { events = append(events, "allow") }}
	tr.hwnd, tr.taskbarCreated = 9, 0xC123
	return tr, d, &events
}

func replace[T any](t *testing.T, target *T, value T) {
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func text(field []uint16) string { return windows.UTF16ToString(field) }

func TestNotifyBeforeTheIconIsReady(t *testing.T) {
	_, d, _ := setup(t)
	if err := (&Tray{}).Notify(notify.Message{Title: "a", Body: "b"}); err == nil {
		t.Error("no error")
	}
	if len(d.calls) != 0 {
		t.Error("Windows was called")
	}
}

func TestIconIsAdded(t *testing.T) {
	tr, d, _ := setup(t)
	tr.add()
	if !slices.Equal(d.calls, []uint32{nimAdd, nimSetVersion}) || d.last.version != 4 || d.timer {
		t.Errorf("%v, version %d", d.calls, d.last.version)
	}
	if d.last.hwnd != 9 || d.last.icon != 5 || text(d.last.tip[:]) != "Optimus Sentinel" ||
		d.last.flags != nifMessage|nifIcon|nifTip|nifShowTip || d.last.size != uint32(unsafe.Sizeof(d.last)) {
		t.Errorf("%+v", d.last)
	}
}

func TestAddingIsRepeatedUntilTheTaskbarIsThere(t *testing.T) {
	tr, d, _ := setup(t)
	d.down = true
	tr.add()
	if !d.timer {
		t.Fatal("no second attempt")
	}
	if tr.Notify(notify.Message{Title: "a", Body: "b"}) == nil {
		t.Error("Notify claims success")
	}
	tr.handle(9, wmTimer, 0, 0)
	if !d.timer {
		t.Error("gave up")
	}
	d.down = false
	tr.handle(9, wmTimer, 0, 0)
	if d.timer || !d.present {
		t.Error("not added")
	}
	if err := tr.Notify(notify.Message{Title: "a", Body: "b"}); err != nil {
		t.Error(err)
	}
}

// Shell_NotifyIcon can report a failure although the icon is there, and the message
// TaskbarCreated also comes when the scale of the display changes.
func TestIconThatIsAlreadyThere(t *testing.T) {
	tr, d, _ := setup(t)
	d.present = true
	tr.add()
	if d.timer || tr.Notify(notify.Message{Title: "a", Body: "b"}) != nil {
		t.Error("not recognised")
	}
}

func TestReadyIsTold(t *testing.T) {
	tr, d, _ := setup(t)
	ready := 0
	tr.OnReady = func() {
		tr.SetTooltip("dari OnReady") // the lock is free
		ready++
	}
	d.down = true
	if tr.add(); ready != 0 {
		t.Error("told without an icon")
	}
	d.down = false
	if tr.handle(9, wmTimer, 0, 0); ready != 1 {
		t.Errorf("told %d times", ready)
	}
}

func TestTaskbarCreated(t *testing.T) {
	tr, d, _ := setup(t)
	tr.add()
	d.present, d.calls = false, nil // Explorer has ended
	tr.SetTooltip("baru")
	d.calls = nil
	tr.handle(9, 0xC123, 0, 0)
	if !d.present || !slices.Equal(d.calls, []uint32{nimAdd, nimSetVersion}) || text(d.last.tip[:]) != "baru" {
		t.Errorf("%v", d.calls)
	}
}

func TestBalloon(t *testing.T) {
	tr, d, _ := setup(t)
	tr.add()
	for _, tc := range []struct {
		critical bool
		flags    uint32
	}{{true, 0x3}, {false, 0x2 | 0x80}} {
		m := notify.Message{Title: strings.Repeat("j", 100), Body: strings.Repeat("😀", 200), Critical: tc.critical}
		if err := tr.Notify(m); err != nil {
			t.Fatal(err)
		}
		title, body := utf16.Encode([]rune(text(d.last.infoTitle[:]))), utf16.Encode([]rune(text(d.last.info[:])))
		if len(title) != 63 || len(body) != 255 || slices.Contains(body, 0xFFFD) {
			t.Errorf("title of %d and body of %d units", len(title), len(body))
		}
		if d.last.infoFlags != tc.flags || d.last.flags != nifInfo || d.calls[len(d.calls)-1] != nimModify {
			t.Errorf("critical %v: flags %x, %x", tc.critical, d.last.flags, d.last.infoFlags)
		}
	}
	d.down = true
	if tr.Notify(notify.Message{Title: "a", Body: "b"}) == nil {
		t.Error("a failure of Shell_NotifyIcon is not reported")
	}
}

func TestTooltip(t *testing.T) {
	tr, d, _ := setup(t)
	tr.SetTooltip("awal") // before there is an icon
	if len(d.calls) != 0 {
		t.Error("Windows was called")
	}
	tr.add()
	if text(d.last.tip[:]) != "awal" {
		t.Error(text(d.last.tip[:]))
	}
	d.calls = nil
	tr.SetTooltip("Optimus Sentinel: tidak terhubung")
	tr.SetTooltip("Optimus Sentinel: tidak terhubung")
	if !slices.Equal(d.calls, []uint32{nimModify}) || text(d.last.tip[:]) != "Optimus Sentinel: tidak terhubung" ||
		d.last.flags != nifTip|nifShowTip {
		t.Errorf("%v, %x", d.calls, d.last.flags)
	}
}

func TestClicks(t *testing.T) {
	const mouseMove, balloonShow = 0x200, 0x402
	for _, tc := range []struct {
		event uintptr
		menu  uintptr
		want  string
	}{
		{ninSelect, 0, "open"},
		{ninKeySelect, 0, "open"},
		{ninBalloonClick, 0, "open"},
		{wmContextMenu, menuOpen, "open"},
		{wmContextMenu, menuQuit, "quit"},
		{wmContextMenu, menuAllow, "allow"},
		{wmContextMenu, 0, ""},
		{mouseMove, 0, ""},
		{balloonShow, 0, ""},
	} {
		tr, d, events := setup(t)
		d.menu = tc.menu
		tr.handle(9, wmIcon, 0, 1<<16|tc.event) // the ID of the icon is in the high word
		if got := strings.Join(*events, " "); got != tc.want {
			t.Errorf("event %#x, menu %d: %q", tc.event, tc.menu, got)
		}
	}
}

func TestMissingPermission(t *testing.T) {
	tr, d, _ := setup(t)
	for _, tc := range []struct {
		value   uint64
		err     error
		blocked bool
	}{
		{0, nil, true},
		{1, nil, false}, // read again: the user has allowed it since
		{2, nil, false},
		{0, errors.New("no value"), false},
	} {
		urgentSetting = func() (uint64, error) { return tc.value, tc.err }
		tr.handle(9, wmIcon, 0, wmContextMenu)
		if UrgentBlocked() != tc.blocked || d.offered != tc.blocked {
			t.Errorf("%d, %v: blocked %v, in the menu %v", tc.value, tc.err, UrgentBlocked(), d.offered)
		}
	}
}

func TestMenuEntries(t *testing.T) {
	open, allow, quit := entry{menuOpen, "Buka Optimus Sentinel"}, entry{menuAllow, "Izinkan alert kritis saat Jangan Ganggu..."}, entry{menuQuit, "Keluar"}
	if got := entries(false); !slices.Equal(got, []entry{open, quit}) {
		t.Errorf("%v", got)
	}
	if got := entries(true); !slices.Equal(got, []entry{open, allow, quit}) {
		t.Errorf("%v", got)
	}
}

// The coordinates are signed: a display can be to the left of the primary one.
func TestMenuPosition(t *testing.T) {
	tr, _, _ := setup(t)
	var x, y int
	showMenu = func(_ uintptr, a, b int, _ bool) uintptr { x, y = a, b; return 0 }
	tr.handle(9, wmIcon, 0xFFF6_0000|0xFFFB, wmContextMenu)
	if x != -5 || y != -10 {
		t.Error(x, y)
	}
}

func TestStopAndLogoff(t *testing.T) {
	tr, d, events := setup(t)
	tr.add()
	tr.handle(9, wmStop, 0, 0)
	if d.destroy != 1 {
		t.Error("the window stays")
	}
	tr.handle(9, wmDestroy, 0, 0)
	if d.present {
		t.Error("the icon stays")
	}
	if tr.Notify(notify.Message{Title: "a", Body: "b"}) == nil {
		t.Error("Notify claims success without an icon")
	}

	tr, d, events = setup(t)
	tr.add()
	if tr.handle(9, wmQueryEndSession, 0, 0) != 1 {
		t.Error("keeps the user from logging off")
	}
	tr.handle(9, wmEndSession, 0, 0) // somebody else did
	if len(*events) != 0 || !d.present {
		t.Error("ended although the session goes on")
	}
	tr.handle(9, wmEndSession, 1, 0)
	if strings.Join(*events, " ") != "quit" || d.present {
		t.Errorf("%v", *events)
	}
}

func TestOtherMessagesGoToWindows(t *testing.T) {
	tr, _, _ := setup(t)
	if tr.handle(9, 0x31, 0, 0) != 77 {
		t.Error("not passed on")
	}
}

func TestRunEndsWithTheContext(t *testing.T) {
	_, d, _ := setup(t)
	stopped := make(chan struct{})
	replace(t, &createWindow, func(*Tray) (uintptr, error) { return 9, nil })
	replace(t, &registerTaskbarCreated, func() uint32 { return 0xC123 })
	replace(t, &postMessage, func(_ uintptr, message uint32) {
		if message != wmStop {
			t.Errorf("message %#x", message)
		}
		close(stopped)
	})
	replace(t, &messageLoop, func() error { <-stopped; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	tr := &Tray{Tooltip: "x"}
	go func() { done <- tr.Run(ctx) }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still running")
	}
	if d.present {
		t.Error("the icon stays")
	}

	createWindow = func(*Tray) (uintptr, error) { return 0, errors.New("x") }
	if (&Tray{}).Run(context.Background()) == nil {
		t.Error("no error without a window")
	}
}
