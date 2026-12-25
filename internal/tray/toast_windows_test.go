package tray

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"optimus-sentinel/internal/notify"
)

var (
	critical = notify.Message{Title: "Kritis: Drive", Body: "Sektor rusak", Critical: true}
	warning  = notify.Message{Title: "Peringatan: Drive", Body: "Suhu 71 °C"}
)

// toasts stands in for the toasts of Windows. Messages to the window wait in posted.
type toasts struct {
	shown, hidden, closed int
	message               notify.Message
	link                  bool
	clicked, failed       func()
	showErr               error
	inPrepare, inShow     func()

	mu     sync.Mutex
	posted []uint32
}

func setupToasts(t *testing.T) (*Tray, *desktop, *toasts, *[]string) {
	t.Helper()
	tr, d, events := setup(t)
	w := &toasts{inPrepare: func() {}, inShow: func() {}}
	replace(t, &postMessage, func(_ uintptr, message uint32) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.posted = append(w.posted, message)
	})
	replace(t, &prepareToast, func(m notify.Message, link bool, clicked, failed func()) (*preparedToast, error) {
		w.message, w.link, w.clicked, w.failed = m, link, clicked, failed
		w.inPrepare()
		return &preparedToast{
			show:  func() error { w.inShow(); w.shown++; return w.showErr },
			hide:  func() { w.hidden++ },
			close: func() { w.closed++ },
		}, nil
	})
	tr.add()
	d.calls = nil
	return tr, d, w, events
}

// deliver gives the window the messages that wait for it.
func (w *toasts) deliver(tr *Tray) {
	w.mu.Lock()
	posted := w.posted
	w.posted = nil
	w.mu.Unlock()
	for _, message := range posted {
		tr.handle(9, message, 0, 0)
	}
}

func TestEveryMessageIsAToast(t *testing.T) {
	for _, m := range []notify.Message{critical, warning} {
		tr, d, w, _ := setupToasts(t)
		for range 3 { // directly after each other, as the poller does
			if err := tr.Notify(m); err != nil {
				t.Fatal(err)
			}
		}
		if w.shown != 3 || w.closed != 3 || w.hidden != 0 || w.message != m || len(d.calls) != 0 {
			t.Errorf("%+v, balloons %v", w, d.calls)
		}
	}
}

func TestNoToastBeforeTheIconIsReady(t *testing.T) {
	_, _, w, _ := setupToasts(t)
	if (&Tray{}).Notify(critical) == nil || w.shown != 0 {
		t.Error("shown")
	}
}

func TestBalloonInsteadOfTheToast(t *testing.T) {
	for name, breakIt := range map[string]func(*toasts){
		"prepare": func(*toasts) {
			prepareToast = func(notify.Message, bool, func(), func()) (*preparedToast, error) { return nil, errors.New("x") }
		},
		"show":                  func(w *toasts) { w.showErr = errors.New("x") },
		"failed event and show": func(w *toasts) { w.inShow = func() { w.failed() }; w.showErr = errors.New("x") },
		"failed event in show":  func(w *toasts) { w.inShow = func() { w.failed() } },
	} {
		for m, flags := range map[notify.Message]uint32{critical: niifError, warning: niifWarning | niifRespectQuietTime} {
			tr, d, w, _ := setupToasts(t)
			breakIt(w)
			if err := tr.Notify(m); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			w.deliver(tr)
			if len(d.calls) != 1 || text(d.last.infoTitle[:]) != m.Title || d.last.infoFlags != flags {
				t.Errorf("%s: balloons %v, %+v", name, d.calls, d.last)
			}
		}
	}

	tr, d, w, _ := setupToasts(t)
	w.showErr, d.down = errors.New("x"), true
	if tr.Notify(critical) == nil {
		t.Error("neither was shown, and Notify claims success")
	}
}

// The balloon has another sender in Windows, so it would get around the choice of the user.
func TestSenderSwitchedOff(t *testing.T) {
	for m, balloons := range map[notify.Message]int{critical: 1, warning: 0} {
		tr, d, w, _ := setupToasts(t)
		prepareToast = func(notify.Message, bool, func(), func()) (*preparedToast, error) {
			return nil, fmt.Errorf("x: %w", errSwitchedOff)
		}
		if err := tr.Notify(m); err != nil { // an error would repeat the message for ever
			t.Errorf("%s: %v", m.Title, err)
		}
		if w.deliver(tr); len(d.calls) != balloons {
			t.Errorf("%s: balloons %v", m.Title, d.calls)
		}
	}
}

func TestToastThatFailsLater(t *testing.T) {
	tr, d, w, _ := setupToasts(t)
	if err := tr.Notify(critical); err != nil {
		t.Fatal(err)
	}
	w.failed()
	w.failed()
	if len(d.calls) != 0 {
		t.Error("a balloon from a thread of Windows")
	}
	d.down = true
	w.deliver(tr)
	if !d.timer {
		t.Fatal("no second attempt")
	}
	d.down, d.calls = false, nil
	tr.handle(9, wmTimer, 0, 0)
	if text(d.last.info[:]) != critical.Body || d.timer {
		t.Errorf("%v, %+v", d.calls, d.last)
	}
	d.calls = nil
	w.deliver(tr)
	tr.add()
	if !slices.Equal(d.calls, []uint32{nimAdd, nimModify, nimSetVersion}) { // no balloon after these
		t.Errorf("shown again: %v", d.calls)
	}
}

func TestToastFailsWhileThereIsNoTaskbar(t *testing.T) {
	tr, d, w, _ := setupToasts(t)
	if err := tr.Notify(critical); err != nil {
		t.Fatal(err)
	}
	d.down, d.present = true, false
	tr.add()
	w.failed()
	w.deliver(tr)
	d.down = false
	tr.handle(9, wmTimer, 0, 0)
	if text(d.last.info[:]) != critical.Body {
		t.Errorf("lost: %v", d.calls)
	}
}

func TestClickOnAToast(t *testing.T) {
	tr, _, w, events := setupToasts(t)
	if err := tr.Notify(critical); err != nil {
		t.Fatal(err)
	}
	w.clicked()
	if len(*events) != 0 {
		t.Error("OnOpen on a thread of Windows")
	}
	w.deliver(tr)
	if strings.Join(*events, " ") != "open" {
		t.Errorf("%v", *events)
	}
}

func TestToastWithALink(t *testing.T) {
	for _, link := range []bool{false, true} {
		tr, _, w, _ := setupToasts(t)
		tr.Link = link
		if err := tr.Notify(critical); err != nil || w.link != link {
			t.Errorf("%v: %v, link %v", link, err, w.link)
		}
	}
}

func TestToastThatHangs(t *testing.T) {
	for _, tc := range []struct {
		name          string
		inShow        bool
		shown, hidden int
	}{{"before showing", false, 0, 0}, {"while showing", true, 1, 1}} {
		tr, d, w, _ := setupToasts(t)
		synctest.Test(t, func(t *testing.T) {
			hanging := make(chan struct{})
			if tc.inShow {
				w.inShow = func() { <-hanging }
			} else {
				w.inPrepare = func() { <-hanging }
			}
			result := make(chan error)
			go func() { result <- tr.Notify(critical) }()
			synctest.Wait()
			tr.SetTooltip(tc.name) // the thread of the icon does not wait
			tr.handle(9, wmTimer, 0, 0)
			d.calls = nil
			if err := <-result; err != nil || len(d.calls) != 1 {
				t.Errorf("%s: %v, balloons %v", tc.name, err, d.calls)
			}
			if err := tr.Notify(critical); err != nil || len(d.calls) != 2 { // without waiting
				t.Errorf("%s: the next one: %v, balloons %v", tc.name, err, d.calls)
			}
			close(hanging)
			synctest.Wait()
			if w.shown != tc.shown || w.hidden != tc.hidden || w.closed != 1 {
				t.Errorf("%s: %d shown, %d hidden, %d closed", tc.name, w.shown, w.hidden, w.closed)
			}
			if err := tr.Notify(critical); err != nil || w.shown != tc.shown+1 || len(d.calls) != 2 {
				t.Errorf("%s: no toasts any more: %v, %+v", tc.name, err, w)
			}
		})
	}
}

// The balloon would go away with the icon. An error has the message shown after the
// next start.
func TestQuittingDoesNotWaitForAToast(t *testing.T) {
	tr, d, w, _ := setupToasts(t)
	synctest.Test(t, func(t *testing.T) {
		hanging, ended := make(chan struct{}), make(chan struct{})
		w.inPrepare = func() { <-hanging }
		tr.ended = ended
		result := make(chan error, 1)
		go func() { result <- tr.Notify(critical) }()
		synctest.Wait()
		close(ended)
		synctest.Wait()
		select {
		case err := <-result:
			if err == nil || len(d.calls) != 0 {
				t.Errorf("%v, balloons %v", err, d.calls)
			}
		default:
			t.Error("still waiting")
			<-result
		}
		close(hanging)
	})
}

// Windows shows toasts only for the id that the shortcut in the Start Menu has. The one
// in Startup must not have it: a click could then start the tray in place of the window.
func TestInstallerHasTheSameIDs(t *testing.T) {
	if len(AppID) > 128 || strings.Contains(AppID, " ") {
		t.Error("no valid AppUserModelID")
	}
	data, err := os.ReadFile("../../packaging/windows/setup.iss")
	if err != nil {
		t.Fatal(err)
	}
	line := func(folder string) string {
		return regexp.MustCompile(`(?m)^Name: "\{` + folder + `\}\\Optimus Sentinel";.*$`).FindString(string(data))
	}
	if start := line("commonprograms"); !strings.Contains(start, `AppUserModelID: "`+AppID+`"`) {
		t.Errorf("Start Menu: %q", start)
	}
	if startup := line("commonstartup"); startup == "" || strings.Contains(startup, "AppUserModelID") {
		t.Errorf("Startup: %q", startup)
	}

	root := `(?m)^Root: HKLM; Subkey: "Software\\Classes\\` + Scheme + `";.*; Flags: uninsdeletekey$`
	if n := len(regexp.MustCompile(root).FindAllString(strings.ReplaceAll(string(data), "\r", ""), -1)); n != 1 {
		t.Errorf("%d entries remove the key of the scheme with everything in it", n)
	}
	keys := regexp.MustCompile(`(?m)^Root: HKLM; Subkey: "Software\\Classes\\([^"\\]*)`).FindAllStringSubmatch(string(data), -1)
	if len(keys) != 3 {
		t.Errorf("%d registry entries", len(keys))
	}
	for _, key := range keys {
		if key[1] != Scheme {
			t.Errorf("the installer registers %q", key[1])
		}
	}
}
