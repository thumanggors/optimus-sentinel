package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/tray"
	"optimus-sentinel/internal/window"
)

// desktop stands in for everything that touches the real one.
type desktop struct {
	taken    map[string]bool // mutexes that another process holds
	visible  bool            // the window of another process
	started  [][]string
	startErr error
	raised   int
	windows  []window.Options
	windErr  error
	trays    []*tray.Tray
	runTray  func(context.Context, *tray.Tray) error
	told     []string

	identified int
}

func setup(t *testing.T) *desktop {
	t.Helper()
	d := &desktop{taken: map[string]bool{}}
	d.runTray = func(context.Context, *tray.Tray) error { return nil }
	t.Setenv("LOCALAPPDATA", t.TempDir())
	replace(t, &claim, func(name string) (func(), error) {
		if d.taken[name] {
			return nil, errTaken
		}
		return func() {}, nil
	})
	replace(t, &isTaken, func(name string) bool { return d.taken[name] })
	replace(t, &start, func(args ...string) error { d.started = append(d.started, args); return d.startErr })
	replace(t, &raiseWindow, func() bool {
		if d.visible {
			d.raised++
		}
		return d.visible
	})
	replace(t, &runWindow, func(o window.Options) error { d.windows = append(d.windows, o); return d.windErr })
	replace(t, &runTray, func(tr *tray.Tray, ctx context.Context) error {
		d.trays = append(d.trays, tr)
		return d.runTray(ctx, tr)
	})
	replace(t, &allowForeground, func() {})
	replace(t, &identify, func() { d.identified++ })
	replace(t, &tell, func(text string) { d.told = append(d.told, text) })
	return d
}

func replace[T any](t *testing.T, target *T, value T) {
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func invoke(t *testing.T, args ...string) int {
	t.Helper()
	var stdout, stderr bytes.Buffer
	return run(context.Background(), args, &stdout, &stderr)
}

func TestWindowStartsTheTray(t *testing.T) {
	d := setup(t)
	data := filepath.Join(t.TempDir(), "folder data")
	if code := invoke(t, "--port", "47801", "--data", data); code != 0 || d.identified != 1 {
		t.Errorf("code %d, AppUserModelID set %d times", code, d.identified)
	}
	if len(d.started) != 1 || !slices.Equal(d.started[0], []string{"tray", "--port", "47801", "--data", data}) {
		t.Errorf("started %q", d.started)
	}
	if len(d.windows) != 1 || d.windows[0].Title != "Optimus Sentinel" ||
		d.windows[0].DataPath != filepath.Join(os.Getenv("LOCALAPPDATA"), "OptimusSentinel", "webview") {
		t.Errorf("%+v", d.windows)
	}
}

func TestWindowWithATrayAlready(t *testing.T) {
	d := setup(t)
	d.taken[trayMutex] = true
	if code := invoke(t); code != 0 || len(d.started) != 0 || len(d.windows) != 1 {
		t.Errorf("code %d, %+v", code, d)
	}
}

func TestSecondWindowRaisesTheFirst(t *testing.T) {
	d := setup(t)
	d.taken[windowMutex], d.visible = true, true
	if code := invoke(t); code != 0 || d.raised != 1 || len(d.windows) != 0 || len(d.started) != 1 {
		t.Errorf("code %d, %+v", code, d)
	}
}

func TestFirstWindowThatIsStillStartingOrClosing(t *testing.T) {
	setup(t)
	tries := 0
	replace(t, &raiseWindow, func() bool { tries++; return tries == 3 })
	replace(t, &claim, func(string) (func(), error) { return nil, errTaken })
	synctest.Test(t, func(t *testing.T) {
		if code := invoke(t); code != 0 || tries != 3 {
			t.Errorf("code %d after %d tries", code, tries)
		}
	})

	d := setup(t)
	tries = 0
	replace(t, &claim, func(string) (func(), error) {
		if tries++; tries < 3 {
			return nil, errTaken
		}
		return func() {}, nil
	})
	synctest.Test(t, func(t *testing.T) {
		if code := invoke(t); code != 0 || len(d.windows) != 1 {
			t.Errorf("code %d, %d windows", code, len(d.windows))
		}
	})
}

func TestWindowThatNeverShowsUp(t *testing.T) {
	d := setup(t)
	d.taken[windowMutex] = true
	synctest.Test(t, func(t *testing.T) {
		if code := invoke(t); code != 1 || len(d.told) != 1 {
			t.Errorf("code %d, told %q", code, d.told)
		}
	})
}

func TestProblemsAreTold(t *testing.T) {
	d := setup(t)
	d.windErr = window.ErrNoRuntime
	if code := invoke(t); code != 1 || len(d.told) != 1 || !strings.Contains(d.told[0], "https://") {
		t.Errorf("code %d, told %q", code, d.told)
	}

	d = setup(t)
	d.windErr = errors.New("sebab lain")
	if code := invoke(t); code != 1 || len(d.told) != 1 || !strings.Contains(d.told[0], "sebab lain") {
		t.Errorf("code %d, told %q", code, d.told)
	}

	d = setup(t)
	d.startErr = errors.New("x")
	if code := invoke(t); code != 0 || len(d.told) != 1 || len(d.windows) != 1 {
		t.Errorf("without the tray: code %d, told %q, %d windows", code, d.told, len(d.windows))
	}

	d = setup(t)
	t.Setenv("LOCALAPPDATA", "")
	if code := invoke(t); code != 1 || len(d.told) != 1 || len(d.windows) != 0 {
		t.Errorf("code %d, told %q", code, d.told)
	}
}

func TestOneTray(t *testing.T) {
	d := setup(t)
	d.taken[trayMutex] = true
	if code := invoke(t, "tray"); code != 0 || len(d.trays) != 0 {
		t.Errorf("code %d, %d trays", code, len(d.trays))
	}
}

func TestTrayWithoutATokenIsQuiet(t *testing.T) {
	d := setup(t)
	if code := invoke(t, "tray", "--data", t.TempDir()); code != 0 || len(d.trays) != 0 || len(d.told) != 0 {
		t.Errorf("code %d, %d trays, told %q", code, len(d.trays), d.told)
	}
}

// At logon the service may not have started yet.
func TestTrayWaitsForTheService(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, session.TokenFile), []byte(session.Random()), 0o600); err != nil {
		t.Fatal(err)
	}
	d := setup(t)
	d.runTray = func(ctx context.Context, tr *tray.Tray) error {
		if ctx.Err() != nil {
			t.Error("stopped")
		}
		tr.OnOpen()
		tr.OnQuit()
		<-ctx.Done()
		return nil
	}
	if code := invoke(t, "tray", "--port", port, "--data", data); code != 0 || len(d.trays) != 1 {
		t.Fatalf("code %d, %d trays", code, len(d.trays))
	}
	if got := d.trays[0].Tooltip; got != "Optimus Sentinel: tidak terhubung" {
		t.Error(got)
	}
	if len(d.started) != 1 || !slices.Equal(d.started[0], []string{"--port", port, "--data", data}) {
		t.Errorf("started %q", d.started)
	}
}
