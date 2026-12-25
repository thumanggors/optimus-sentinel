package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"optimus-sentinel/internal/notify"
	"optimus-sentinel/internal/platform"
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
	settings   int // times that the settings of Windows were opened
	blocked    bool
	command    string // what Windows runs for a link; an error if empty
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
	replace(t, &openSettings, func() error { d.settings++; return nil })
	replace(t, &urgentBlocked, func() bool { return d.blocked })
	replace(t, &registeredCommand, func(scheme string) (string, error) {
		if scheme != tray.Scheme || d.command == "" {
			return "", errors.New("not registered")
		}
		return d.command, nil
	})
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
		tr.OnAllow()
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
	if d.settings != 1 || d.trays[0].Link {
		t.Errorf("settings opened %d times, link %v", d.settings, d.trays[0].Link)
	}
}

// What comes before the icon is there cannot be shown, and would have to wait for the
// next step.
func TestPollingStartsWithTheIcon(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var asked atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			asked.Add(1)
			c.Close()
		}
	}()
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, session.TokenFile), []byte(session.Random()), 0o600); err != nil {
		t.Fatal(err)
	}
	d := setup(t)
	d.runTray = func(_ context.Context, tr *tray.Tray) error {
		before := asked.Load()
		if before == 0 {
			t.Error("the token was not checked before the icon")
		}
		time.Sleep(200 * time.Millisecond)
		if asked.Load() != before {
			t.Error("polled before the icon was ready")
		}
		if tr.OnReady == nil {
			t.Error("nobody waits for the icon")
			return nil
		}
		tr.OnReady()
		tr.OnReady() // Explorer has started again
		for end := time.Now().Add(iconLimit / 2); asked.Load() == before; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Error("not polled after the icon was ready")
				break
			}
		}
		return nil
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	if code := invoke(t, "tray", "--port", port, "--data", data); code != 0 || len(d.trays) != 1 {
		t.Errorf("code %d, %d trays", code, len(d.trays))
	}
}

func TestWaitingForTheIconEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		waitForIcon(t.Context(), make(chan struct{})) // no taskbar yet
		if waited := time.Since(start); waited != iconLimit {
			t.Errorf("without an icon: %v", waited)
		}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		start = time.Now()
		waitForIcon(ctx, make(chan struct{}))
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("after quitting: %v", waited)
		}
	})
}

// Any website can start this. Whatever comes with it, only the window follows.
func TestLink(t *testing.T) {
	for _, args := range [][]string{
		{"link"},
		{"link", "optimus-sentinel:open"},
		{"link", "optimus-sentinel:x", "--port", "1", "--data", `C:\lain`},
		{"link", "--port", "1"},
		{"link", "tray"},
		{"link", "--help"},
		{"link", "--version", ""},
	} {
		d := setup(t)
		var got options
		replace(t, &commands, map[string]command{"link": func(ctx context.Context, o options, out, errOut io.Writer) int {
			got = o
			return openLink(ctx, o, out, errOut)
		}})
		if code := invoke(t, args...); code != 0 || len(d.windows) != 1 || len(d.started) != 0 || len(d.told) != 0 || d.identified != 1 {
			t.Errorf("%q: code %d, %+v", args, code, d)
		}
		if got != (options{defaultPort, platform.DefaultDataDir()}) {
			t.Errorf("%q: %+v", args, got)
		}

		d = setup(t)
		d.taken[windowMutex], d.visible = true, true
		if code := invoke(t, args...); code != 0 || d.raised != 1 || len(d.windows) != 0 || len(d.started) != 0 {
			t.Errorf("%q with a window: code %d, %+v", args, code, d)
		}
	}
}

func TestLinkIsQuiet(t *testing.T) {
	d := setup(t)
	d.windErr = window.ErrNoRuntime
	if code := invoke(t, "link"); code != 1 || len(d.told) != 0 {
		t.Errorf("code %d, told %q", code, d.told)
	}
	d = setup(t)
	d.taken[windowMutex] = true
	synctest.Test(t, func(t *testing.T) {
		if code := invoke(t, "link"); code != 1 || len(d.told) != 0 {
			t.Errorf("code %d, told %q", code, d.told)
		}
	})
}

func TestWhenToastsHaveALink(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	std := options{defaultPort, platform.DefaultDataDir()}
	ours := `"` + exe + `" link`
	for _, tc := range []struct {
		name    string
		o       options
		command string
		want    bool
	}{
		{"installed", std, ours, true},
		{"another case", std, strings.ToUpper(`"`+exe+`"`) + " link", true},
		{"not registered", std, "", false},
		{"another program", std, `"C:\Program Files\OptimusSentinel\sentinel.exe" link`, false},
		{"another command", std, `"` + exe + `"`, false},
		{"with the address", std, ours + ` "%1"`, false},
		{"another port", options{47821, std.data}, ours, false},
		{"another folder", options{std.port, t.TempDir()}, ours, false},
	} {
		setup(t).command = tc.command
		if got := linkOpensThis(tc.o); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// The installer writes what linkOpensThis expects, and never the address.
func TestInstallerRegistersTheLink(t *testing.T) {
	data, err := os.ReadFile("../../packaging/windows/setup.iss")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Root: HKLM; Subkey: "Software\Classes\` + tray.Scheme + `"; ValueType: string; ValueName: "URL Protocol"; ValueData: ""`,
		`Root: HKLM; Subkey: "Software\Classes\` + tray.Scheme + `\shell\open\command"; ValueType: string; ValueData: """{app}\sentinel.exe"" ` + linkCommand + `"`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("not in setup.iss: %s", want)
		}
	}
}

func TestTooltip(t *testing.T) {
	d := setup(t)
	connected := poller(t, func() error { return nil })
	if err := connected.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	lost := poller(t, func() error { return errors.New("x") })
	for _, tc := range []struct {
		p       *notify.Poller
		blocked bool
		want    string
	}{
		{connected, false, "Optimus Sentinel"},
		{lost, false, "Optimus Sentinel: tidak terhubung"},
		{connected, true, "Optimus Sentinel: alert kritis belum diizinkan saat Jangan Ganggu"},
		{lost, true, "Optimus Sentinel: tidak terhubung, alert kritis belum diizinkan saat Jangan Ganggu"},
	} {
		d.blocked = tc.blocked
		if got := tooltip(tc.p); got != tc.want || len(got) > 127 { // the limit of Windows
			t.Errorf("%q", got)
		}
	}
}
