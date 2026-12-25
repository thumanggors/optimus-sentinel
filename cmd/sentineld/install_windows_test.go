package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"optimus-sentinel/internal/service"
	"optimus-sentinel/internal/store"
)

func TestInstallCommand(t *testing.T) {
	var got []service.InstallOptions
	var fail error
	done := service.Installed{Account: `PC\nama saya`}
	oldInstall, oldUninstall := installService, uninstallService
	t.Cleanup(func() { installService, uninstallService = oldInstall, oldUninstall })
	installService = func(o service.InstallOptions) (service.Installed, error) {
		got = append(got, o)
		return done, fail
	}
	removed := 0
	uninstallService = func() error { removed++; return fail }

	for name, args := range map[string][]string{
		"no user":           {"install"},
		"empty user":        {"install", "--user", ""},
		"two users":         {"install", "--user", "a", "--session-user"},
		"two users, empty":  {"install", "--session-user", "--user", ""},
		"relative smartctl": {"install", "--user", "a", "--smartctl", "smartctl.exe"},
		"empty smartctl":    {"install", "--user", "a", "--smartctl", ""},
		"unknown flag":      {"install", "--user", "a", "--data", `C:\x`},
		"extra":             {"install", "--user", "a", "b"},
		"uninstall, extra":  {"uninstall", "--purge"},
	} {
		if code, _, stderr := exec(t, "", args...); code != 2 || stderr == "" || len(got) != 0 || removed != 0 {
			t.Errorf("%s: code %d, stderr %q", name, code, stderr)
		}
	}

	code, stdout, stderr := exec(t, "", "install", "--user", `PC\nama saya`, "--smartctl", `C:\a b\smartctl.exe`, "--use-existing-data")
	want := service.InstallOptions{User: `PC\nama saya`, Smartctl: `C:\a b\smartctl.exe`, UseExistingData: true}
	if code != 0 || len(got) != 1 || got[0] != want || !strings.Contains(stdout, "api.token") ||
		!strings.Contains(stdout, done.Account) || strings.Contains(stdout, "Catatan") {
		t.Errorf("code %d, options %+v, stdout %q, stderr %q", code, got, stdout, stderr)
	}
	got = nil
	want = service.InstallOptions{SessionUser: true, UseExistingData: true}
	if code, stdout, _ := exec(t, "", "install", "--session-user", "--use-existing-data"); code != 0 || len(got) != 1 || got[0] != want ||
		!strings.Contains(stdout, done.Account) {
		t.Errorf("session user: code %d, options %+v, stdout %q", code, got, stdout)
	}
	done.TokenKept = true
	if _, stdout, _ := exec(t, "", "install", "--user", "a"); !strings.Contains(stdout, "Catatan: token yang sudah ada") {
		t.Errorf("kept token: stdout %q", stdout)
	}
	if code, stdout, _ := exec(t, "", "uninstall"); code != 0 || removed != 1 || !strings.Contains(stdout, "tidak disentuh") {
		t.Errorf("uninstall: code %d, stdout %q", code, stdout)
	}
	fail = errors.New("alasan")
	for _, args := range [][]string{{"install", "--user", "a"}, {"uninstall"}} {
		if code, _, stderr := exec(t, "", args...); code != 1 || !strings.Contains(stderr, "alasan") {
			t.Errorf("%q: code %d, stderr %q", args, code, stderr)
		}
	}
}

func TestCommandsOfTheInstaller(t *testing.T) {
	var fail error
	var calls []string
	oldPrecheck, oldClose, oldDelete, oldCheck := precheck, closeApp, deleteData, checkData
	t.Cleanup(func() { precheck, closeApp, deleteData, checkData = oldPrecheck, oldClose, oldDelete, oldCheck })
	var state store.State
	checkData = func(wait bool) (store.State, error) {
		calls = append(calls, fmt.Sprint("check ", wait))
		return state, fail
	}
	precheck = func() (string, error) { calls = append(calls, "precheck"); return `PC\nama saya`, fail }
	closeApp = func() (int, error) { calls = append(calls, "close"); return 2, fail }
	deleteData = func() error { calls = append(calls, "delete"); return fail }

	for _, args := range [][]string{{"precheck", "x"}, {"check-data", "--now"}, {"close-app", "--force"}, {"delete-data"}, {"delete-data", "--yes", `C:\x`}} {
		if code, _, stderr := exec(t, "", args...); code != 2 || stderr == "" || len(calls) != 0 {
			t.Errorf("%q: code %d, calls %q", args, code, calls)
		}
	}
	// The installer passes this on as the value of --user.
	if code, stdout, stderr := exec(t, "", "precheck"); code != 0 || stdout != "PC\\nama saya\n" || stderr != "" {
		t.Errorf("precheck: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if code, stdout, _ := exec(t, "", "close-app"); code != 0 || stdout != "Aplikasi yang ditutup: 2\n" { // the installer compares it
		t.Errorf("close-app: code %d, stdout %q", code, stdout)
	}
	if code, stdout, _ := exec(t, "", "delete-data", "--yes"); code != 0 || !strings.Contains(stdout, "dihapus") {
		t.Errorf("delete-data: code %d, stdout %q", code, stdout)
	}
	// The script reads these lines.
	for want, s := range map[string]store.State{
		"state=missing\nin-use=no\nbackup=\n":          {Supported: 5},
		"state=older\nin-use=yes\nbackup=\n":           {Exists: true, InUse: true, Version: 4, Supported: 5},
		"state=ready\nin-use=yes\nbackup=C:\\a b\\c\n": {Exists: true, InUse: true, Version: 5, Supported: 5, Backup: `C:\a b\c`},
		"state=newer\nin-use=no\nbackup=\n":            {Exists: true, Version: 6, Supported: 5},
	} {
		state = s
		if code, stdout, stderr := exec(t, "", "check-data"); code != 0 || stdout != want || stderr != "" {
			t.Errorf("check-data: code %d, stdout %q, stderr %q", code, stdout, stderr)
		}
	}
	exec(t, "", "check-data", "--wait")
	if want := []string{"precheck", "close", "delete", "check false", "check false", "check false", "check false", "check true"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q", calls)
	}
	fail = errors.New("alasan")
	for _, args := range [][]string{{"precheck"}, {"check-data"}, {"check-data", "--wait"}, {"close-app"}, {"delete-data", "--yes"}} {
		if code, stdout, stderr := exec(t, "", args...); code != 1 || stdout != "" || !strings.Contains(stderr, "alasan") {
			t.Errorf("%q: code %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}
