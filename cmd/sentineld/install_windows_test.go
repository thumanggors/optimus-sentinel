package main

import (
	"errors"
	"strings"
	"testing"

	"optimus-sentinel/internal/service"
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
