package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/platform"
)

// fakeManager stands in for the Service Control Manager, which no test may touch.
type fakeManager struct {
	calls     []string
	installed bool
	fail      map[string]error
	exe       string
	args      []string
}

func (f *fakeManager) call(name string) error {
	f.calls = append(f.calls, name)
	return f.fail[name]
}

func (f *fakeManager) Exists(name string) (bool, error) { return f.installed, f.call("exists " + name) }
func (f *fakeManager) Create(name, exe string, args []string) error {
	f.exe, f.args = exe, args
	return f.call("create " + name)
}
func (f *fakeManager) Start(name string) error  { return f.call("start " + name) }
func (f *fakeManager) Stop(name string) error   { return f.call("stop " + name) }
func (f *fakeManager) Delete(name string) error { return f.call("delete " + name) }

const testExe = `C:\Program Files\Optimus Sentinel\sentineld.exe`

// newInstaller records every step in the calls of the manager. The data folder
// does not exist yet.
func newInstaller(t *testing.T) (*installer, *fakeManager) {
	m := &fakeManager{fail: map[string]error{}}
	return &installer{
		manager:     m,
		exe:         testExe,
		dir:         filepath.Join(t.TempDir(), "data"),
		checkBinary: func(path string) error { return m.call("check " + path) },
		secureDir: func(path string) error {
			if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			return m.call("secure")
		},
		sessionUser: func() (string, error) { return `PC\sesi`, m.call("session user") },
		lookup: func(name string) (*windows.SID, string, error) {
			sid, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
			return sid, `PC\` + strings.TrimPrefix(name, `PC\`), err
		},
		share: func(path string, _ *windows.SID) error {
			if _, err := os.Stat(path); err != nil {
				return err
			}
			return m.call("share " + filepath.Base(path))
		},
	}, m
}

func (f *fakeManager) created() bool { return slices.Contains(f.calls, "create "+Name) }

func mustInstall(t *testing.T, in *installer, o InstallOptions) Installed {
	t.Helper()
	done, err := in.install(o)
	must(t, err)
	return done
}

func TestInstallOrder(t *testing.T) {
	in, m := newInstaller(t)
	const smartctl = `D:\tools\smartctl.exe`
	mustInstall(t, in, InstallOptions{User: `PC\nama`, Smartctl: smartctl})
	want := []string{"check " + testExe, "check " + smartctl, "exists " + Name, "secure",
		"check " + smartctl, "share api.token", "secure", "create " + Name, "start " + Name}
	if !slices.Equal(m.calls, want) {
		t.Errorf("calls\n%q, want\n%q", m.calls, want)
	}
	// The manager quotes the path. Quoted twice, it would name no file.
	if m.exe != testExe || !slices.Equal(m.args, []string{"run"}) {
		t.Errorf("command %q %q", m.exe, m.args)
	}
	if got := syscall.EscapeArg(m.exe); got != `"`+testExe+`"` {
		t.Errorf("mgr.CreateService would write %s", got)
	}
	if c, err := config.Load(in.dir); err != nil || c.Smartctl != smartctl {
		t.Errorf("config %+v, %v", c, err)
	}
}

func TestInstallForTheSessionUser(t *testing.T) {
	in, m := newInstaller(t)
	if done := mustInstall(t, in, InstallOptions{SessionUser: true}); done.Account != `PC\sesi` || !m.created() {
		t.Errorf("installed %+v, calls %q", done, m.calls)
	}

	in, m = newInstaller(t)
	bad := errors.New("tidak ada pengguna")
	m.fail["session user"] = bad
	if _, err := in.install(InstallOptions{SessionUser: true}); !errors.Is(err, bad) || m.created() {
		t.Errorf("err %v, calls %q", err, m.calls)
	}
	if _, err := os.Stat(in.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the data folder was created")
	}
}

func TestInstallWithDefaultSmartctlWritesNoConfig(t *testing.T) {
	in, m := newInstaller(t)
	mustInstall(t, in, InstallOptions{User: "nama"})
	if !slices.Contains(m.calls, "check "+platform.DefaultSmartctl()) {
		t.Errorf("calls %q", m.calls)
	}
	if _, err := os.Stat(filepath.Join(in.dir, "config.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("config.json: %v", err)
	}
}

func TestInstallRefusals(t *testing.T) {
	bad := errors.New("ditolak")
	for name, c := range map[string]struct {
		prepare func(in *installer, m *fakeManager)
		options InstallOptions
	}{
		"binary":          {func(_ *installer, m *fakeManager) { m.fail["check "+testExe] = bad }, InstallOptions{User: "a"}},
		"given smartctl":  {func(_ *installer, m *fakeManager) { m.fail[`check C:\s.exe`] = bad }, InstallOptions{User: "a", Smartctl: `C:\s.exe`}},
		"usual smartctl":  {func(_ *installer, m *fakeManager) { m.fail["check "+platform.DefaultSmartctl()] = bad }, InstallOptions{User: "a"}},
		"data folder":     {func(_ *installer, m *fakeManager) { m.fail["secure"] = bad }, InstallOptions{User: "a"}},
		"token":           {func(_ *installer, m *fakeManager) { m.fail["share api.token"] = bad }, InstallOptions{User: "a"}},
		"manager":         {func(_ *installer, m *fakeManager) { m.fail["exists "+Name] = bad }, InstallOptions{User: "a"}},
		"already present": {func(_ *installer, m *fakeManager) { m.installed = true }, InstallOptions{User: "a"}},
		"unknown user": {func(in *installer, _ *fakeManager) {
			in.lookup = func(string) (*windows.SID, string, error) { return nil, "", bad }
		}, InstallOptions{User: "a"}},
	} {
		in, m := newInstaller(t)
		c.prepare(in, m)
		if _, err := in.install(c.options); err == nil || m.created() {
			t.Errorf("%s: err %v, calls %q", name, err, m.calls)
		}
		if name != "data folder" && name != "token" && name != "usual smartctl" {
			if _, err := os.Stat(in.dir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: the data folder was created", name)
			}
		}
	}
}

// With the real check, a program in a folder of the user never gets to the manager.
func TestInstallRefusesProgramOfAUser(t *testing.T) {
	in, m := newInstaller(t)
	in.checkBinary = platform.CheckAdminOnly
	in.exe = filepath.Join(t.TempDir(), "sentineld.exe")
	must(t, os.WriteFile(in.exe, nil, 0o700))
	if _, err := in.install(InstallOptions{User: "a"}); !errors.Is(err, platform.ErrInsecure) || len(m.calls) != 0 {
		t.Errorf("err %v, calls %q", err, m.calls)
	}
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		must(t, err)
		files[e.Name()] = string(data)
	}
	return files
}

func TestInstallAndExistingData(t *testing.T) {
	in, m := newInstaller(t)
	must(t, os.Mkdir(in.dir, 0o700))
	must(t, os.WriteFile(filepath.Join(in.dir, "sentinel.db"), []byte("isi"), 0o600))
	saveConfig(t, in.dir, func(c *config.Config) { c.Smartctl = `D:\old\smartctl.exe` })
	before := snapshot(t, in.dir)
	same := func(what string, extra int) {
		t.Helper()
		after := snapshot(t, in.dir)
		for name, data := range before {
			if after[name] != data {
				t.Errorf("%s: %s changed", what, name)
			}
		}
		if len(after) != len(before)+extra {
			t.Errorf("%s: files %v", what, after)
		}
	}

	_, err := in.install(InstallOptions{User: "a"})
	if err == nil || !strings.Contains(err.Error(), "--use-existing-data") || m.created() {
		t.Errorf("unconfirmed: err %v, calls %q", err, m.calls)
	}
	same("unconfirmed", 0)

	_, err = in.install(InstallOptions{User: "a", UseExistingData: true, Smartctl: `D:\new\smartctl.exe`})
	if err == nil || m.created() {
		t.Errorf("another smartctl: err %v, calls %q", err, m.calls)
	}
	same("another smartctl", 0)

	// The one that the service would run is the one that has to be checked.
	m.fail[`check D:\old\smartctl.exe`] = errors.New("ditolak")
	if _, err := in.install(InstallOptions{User: "a", UseExistingData: true}); err == nil || m.created() {
		t.Errorf("configured smartctl: err %v, calls %q", err, m.calls)
	}
	same("configured smartctl", 0)

	clear(m.fail)
	if done := mustInstall(t, in, InstallOptions{User: "a", UseExistingData: true}); done != (Installed{Account: `PC\a`}) {
		t.Errorf("new token: %+v", done)
	}
	same("confirmed", 1) // api.token

	// Another user gets the same token, so the first one still has access.
	before = snapshot(t, in.dir)
	if done := mustInstall(t, in, InstallOptions{User: "b", UseExistingData: true}); done != (Installed{Account: `PC\b`, TokenKept: true}) {
		t.Errorf("old token: %+v", done)
	}
	same("again", 0)
}

func TestInstallAcceptsAnEmptyFolder(t *testing.T) {
	in, _ := newInstaller(t)
	must(t, os.Mkdir(in.dir, 0o700))
	mustInstall(t, in, InstallOptions{User: "a"})
}

func TestInstallFailuresOfTheManager(t *testing.T) {
	bad := errors.New("gagal")
	// Create may have failed because someone else just made the service.
	in, m := newInstaller(t)
	m.fail["create "+Name] = bad
	if _, err := in.install(InstallOptions{User: "a"}); !errors.Is(err, bad) || slices.Contains(m.calls, "delete "+Name) {
		t.Errorf("create: err %v, calls %q", err, m.calls)
	}
	in, m = newInstaller(t)
	m.fail["start "+Name] = bad
	_, err := in.install(InstallOptions{User: "a"})
	if !errors.Is(err, bad) || !slices.Equal(m.calls[len(m.calls)-2:], []string{"stop " + Name, "delete " + Name}) {
		t.Errorf("start: err %v, calls %q", err, m.calls)
	}
	token, err2 := os.ReadFile(filepath.Join(in.dir, "api.token"))
	must(t, err2)
	if strings.Contains(err.Error(), strings.TrimSpace(string(token))) {
		t.Error("the error contains the token")
	}
}

func TestUninstall(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "sentinel.db"), []byte("isi"), 0o600))
	m := &fakeManager{installed: true, fail: map[string]error{}}
	must(t, uninstall(m))
	if want := []string{"exists " + Name, "stop " + Name, "delete " + Name}; !slices.Equal(m.calls, want) {
		t.Errorf("calls %q", m.calls)
	}
	if got := snapshot(t, dir); got["sentinel.db"] != "isi" {
		t.Errorf("data %v", got)
	}

	m = &fakeManager{}
	if err := uninstall(m); err == nil || len(m.calls) != 1 {
		t.Errorf("not installed: err %v, calls %q", err, m.calls)
	}
	m = &fakeManager{installed: true, fail: map[string]error{"stop " + Name: errors.New("x")}}
	if err := uninstall(m); err == nil || slices.Contains(m.calls, "delete "+Name) {
		t.Errorf("does not stop: err %v, calls %q", err, m.calls)
	}
}

func TestServiceSettings(t *testing.T) {
	c := serviceConfig()
	if c.StartType != mgr.StartAutomatic || c.ServiceStartName != "LocalSystem" || c.Password != "" ||
		c.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || c.ErrorControl != mgr.ErrorNormal {
		t.Errorf("config %+v", c)
	}
	if a := recoveryActions(); len(a) != 1 || a[0] != (mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: time.Minute}) {
		t.Errorf("recovery %+v", a)
	}
}

func TestInstallerDefaultsToTheRealChecks(t *testing.T) {
	in, err := newRealInstaller()
	must(t, err)
	exe, err := os.Executable()
	must(t, err)
	if in.exe != exe || in.dir != platform.DefaultDataDir() || in.manager != (scm{}) {
		t.Errorf("installer %+v", in)
	}
	mine := t.TempDir()
	if err := in.checkBinary(filepath.Join(mine, "x.exe")); !errors.Is(err, platform.ErrInsecure) {
		t.Errorf("checkBinary: %v", err)
	}
	if err := in.secureDir(filepath.Join(mine, "x")); !errors.Is(err, platform.ErrInsecure) {
		t.Errorf("secureDir: %v", err)
	}
}
