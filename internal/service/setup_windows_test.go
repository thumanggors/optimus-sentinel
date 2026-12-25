package service

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/platform"
)

func TestPrecheck(t *testing.T) {
	bad := errors.New("ditolak")
	prepare := func(t *testing.T) (*installer, *fakeManager) {
		in, m := newInstaller(t)
		m.installed = true // the service that will be replaced
		must(t, os.Mkdir(in.dir, 0o700))
		saveConfig(t, in.dir, func(c *config.Config) { c.Smartctl = `D:\s\smartctl.exe` })
		return in, m
	}
	in, m := prepare(t)
	before := snapshot(t, in.dir)
	if account, err := in.precheck(); err != nil || account != `PC\sesi` {
		t.Errorf("account %q, %v", account, err)
	}
	if want := []string{"check " + testExe, "session user", "secure", `check D:\s\smartctl.exe`}; !slices.Equal(m.calls, want) {
		t.Errorf("calls %q", m.calls)
	}
	if after := snapshot(t, in.dir); len(after) != len(before) {
		t.Errorf("files %v", after)
	}
	for _, call := range []string{"check " + testExe, "session user", "secure", `check D:\s\smartctl.exe`} {
		in, m := prepare(t)
		m.fail[call] = bad
		if _, err := in.precheck(); !errors.Is(err, bad) {
			t.Errorf("%s: %v", call, err)
		}
	}

	in, m = newInstaller(t)
	if _, err := in.precheck(); err != nil || slices.Contains(m.calls, "secure") {
		t.Errorf("no data folder: %v, calls %q", err, m.calls)
	}
	if _, err := os.Stat(in.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the data folder was created")
	}
}

func TestDeleteData(t *testing.T) {
	bad := errors.New("ditolak")
	prepare := func(t *testing.T) (string, *fakeManager) {
		dir := filepath.Join(t.TempDir(), "data")
		must(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o700))
		must(t, os.WriteFile(filepath.Join(dir, "sub", "sentinel.db"), nil, 0o600))
		return dir, &fakeManager{fail: map[string]error{}}
	}
	secure := func(string) error { return nil }

	dir, m := prepare(t)
	must(t, deleteData(m, dir, secure))
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after deleting: %v", err)
	}
	if err := deleteData(m, dir, func(string) error { t.Error("would create it"); return nil }); err != nil {
		t.Errorf("no folder: %v", err)
	}

	for name, c := range map[string]struct {
		prepare func(m *fakeManager)
		secure  func(string) error
	}{
		"service present": {func(m *fakeManager) { m.installed = true }, secure},
		"service unknown": {func(m *fakeManager) { m.fail["exists "+Name] = bad }, secure},
		"odd folder":      {func(*fakeManager) {}, func(string) error { return bad }},
	} {
		dir, m := prepare(t)
		c.prepare(m)
		if err := deleteData(m, dir, c.secure); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "sub", "sentinel.db")); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDeleteDataInUse(t *testing.T) {
	old := lockPatience
	lockPatience = 0
	t.Cleanup(func() { lockPatience = old })
	dir := t.TempDir()
	lock, err := platform.Lock(filepath.Join(dir, lockName))
	must(t, err)
	defer lock.Close()
	err = deleteData(&fakeManager{}, dir, func(string) error { return nil })
	if _, stat := os.Stat(dir); !errors.Is(err, platform.ErrLocked) || stat != nil {
		t.Errorf("err %v, folder %v", err, stat)
	}
}

// With the real check, what a link points to is out of reach, also when it is the
// folder itself or lies deep inside.
func TestDeleteDataAndLinks(t *testing.T) {
	outside := t.TempDir()
	kept := filepath.Join(outside, "kept")
	must(t, os.WriteFile(kept, nil, 0o600))
	root := t.TempDir()
	junction := func(path string) {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, outside).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v, %s", err, out)
		}
	}
	junction(filepath.Join(root, "link"))
	if err := deleteData(&fakeManager{}, filepath.Join(root, "link"), platform.SecureDataDir); !errors.Is(err, platform.ErrInsecure) {
		t.Errorf("folder is a junction: %v", err)
	}
	dir := filepath.Join(root, "data")
	must(t, os.Mkdir(dir, 0o700))
	junction(filepath.Join(dir, "link"))
	// As if the check had missed it: the link goes, its target stays.
	must(t, deleteData(&fakeManager{}, dir, func(string) error { return nil }))
	if _, err := os.Stat(kept); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after deleting: %v", err)
	}
}

// TestAppProcess is no test: it is the program that TestCloseApp starts. It ends when
// its input does.
func TestAppProcess(t *testing.T) {
	if os.Getenv("SENTINEL_TEST_APP") == "" {
		t.Skip("only for TestCloseApp")
	}
	os.Stdout.WriteString("ready\n")
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

type testApp struct {
	cmd   *exec.Cmd
	stdin io.Closer
	ended chan struct{}
}

func startApp(t *testing.T, exe string) *testApp {
	t.Helper()
	cmd := exec.Command(exe, "-test.run=^TestAppProcess$")
	cmd.Env = append(os.Environ(), "SENTINEL_TEST_APP=1")
	stdin, err := cmd.StdinPipe()
	must(t, err)
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	a := &testApp{cmd, stdin, make(chan struct{})}
	_, err = io.ReadFull(stdout, make([]byte, len("ready\n")))
	go func() { cmd.Wait(); close(a.ended) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-a.ended })
	must(t, err)
	return a
}

func (a *testApp) running() bool {
	select {
	case <-a.ended:
		return false
	default:
		return true
	}
}

func TestCloseApp(t *testing.T) {
	self, err := os.Executable()
	must(t, err)
	data, err := os.ReadFile(self)
	must(t, err)
	copyTo := func(dir string) string {
		path := filepath.Join(dir, "Program saya", appFile)
		must(t, os.Mkdir(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, data, 0o700))
		return path
	}
	mine, foreign := copyTo(t.TempDir()), copyTo(t.TempDir())

	listens, deaf, other := startApp(t, mine), startApp(t, mine), startApp(t, foreign)
	oldAsk, oldPatience := askToClose, closePatience
	t.Cleanup(func() { askToClose, closePatience = oldAsk, oldPatience })
	closePatience = 2 * time.Second
	var asked []int
	askToClose = func(pid uint32) {
		asked = append(asked, int(pid))
		if int(pid) == listens.cmd.Process.Pid {
			listens.stdin.Close()
		}
	}
	// The case of a path and its short names mean nothing to Windows.
	n, err := closeApp(strings.ToUpper(mine))
	if err != nil || n != 2 {
		t.Fatalf("closed %d, %v", n, err)
	}
	<-listens.ended
	<-deaf.ended
	if code := listens.cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("the one that listens was ended by force: code %d", code)
	}
	if code := deaf.cmd.ProcessState.ExitCode(); code == 0 {
		t.Error("the one that does not listen ended by itself")
	}
	if !other.running() || slices.Contains(asked, other.cmd.Process.Pid) {
		t.Error("the program of another folder was touched")
	}

	if n, err := closeApp(mine); n != 0 || err != nil {
		t.Errorf("nothing left: %d, %v", n, err)
	}
	if n, err := closeApp(filepath.Join(t.TempDir(), appFile)); n != 0 || err != nil {
		t.Errorf("no such program: %d, %v", n, err)
	}
	if !other.running() {
		t.Error("the program of another folder was closed")
	}
}

func TestCloseAppThatCannotBeChecked(t *testing.T) {
	old := openApp
	t.Cleanup(func() { openApp = old })
	self, err := os.Executable()
	must(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, appFile)
	data, err := os.ReadFile(self)
	must(t, err)
	must(t, os.WriteFile(path, data, 0o700))
	app := startApp(t, path)
	openApp = func(uint32) (windows.Handle, error) { return 0, windows.ERROR_ACCESS_DENIED }
	if _, err := closeApp(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !app.running() {
		t.Errorf("err %v", err)
	}
	openApp = func(uint32) (windows.Handle, error) { return 0, windows.ERROR_INVALID_PARAMETER } // it just ended
	if n, err := closeApp(path); n != 0 || err != nil {
		t.Errorf("ended: %d, %v", n, err)
	}
}
