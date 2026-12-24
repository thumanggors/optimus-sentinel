package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

const hookURL = "https://hooks.example/token-abc"

// exec runs the command with a smartctl path that does not exist.
func exec(t *testing.T, secret string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	getenv := func(k string) string {
		if k == "SENTINEL_WEBHOOK_SECRET" {
			return secret
		}
		return ""
	}
	code = run(context.Background(), args, getenv, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestStartupErrors(t *testing.T) {
	dir := t.TempDir()
	db, bin := filepath.Join(dir, "data", "s.db"), filepath.Join(dir, "no-smartctl")
	for name, args := range map[string][]string{
		"no command":       {},
		"unknown command":  {"twice"},
		"no db":            {"once", "--smartctl", bin},
		"no smartctl":      {"once", "--db", db},
		"relative path":    {"once", "--db", db, "--smartctl", "smartctl"},
		"extra argument":   {"once", "--db", db, "--smartctl", bin, hookURL},
		"unknown flag":     {"once", "--db", db, "--smartctl", bin, "--nope"},
		"webhook unsigned": {"once", "--db", db, "--smartctl", bin, "--webhook", hookURL},
	} {
		code, _, stderr := exec(t, "", args...)
		if code != 2 || stderr == "" {
			t.Errorf("%s: code %d, stderr %q", name, code, stderr)
		}
		if strings.Contains(stderr, "token-abc") {
			t.Errorf("%s: URL printed: %s", name, stderr)
		}
	}
	if _, err := os.Stat(filepath.Dir(db)); !os.IsNotExist(err) {
		t.Error("a startup error created the database directory")
	}
}

func TestBadWebhookURLIsAStartupError(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "data", "s.db")
	for _, url := range []string{"http://hooks.example/token-abc", "https://hooks.example/%zz-token-abc", "token-abc", "https:///token-abc"} {
		code, _, stderr := exec(t, "s3cret", "once", "--db", db, "--smartctl", filepath.Join(dir, "no-smartctl"), "--webhook", url)
		if code != 2 || !strings.Contains(stderr, "--webhook harus") {
			t.Errorf("%s: code %d, stderr %q", url, code, stderr)
		}
		if strings.Contains(stderr, "token-abc") || strings.Contains(stderr, "s3cret") {
			t.Errorf("%s: secret or URL printed: %s", url, stderr)
		}
	}
	if _, err := os.Stat(filepath.Dir(db)); !os.IsNotExist(err) {
		t.Error("a bad webhook URL created the database directory")
	}
}

func TestExitCode(t *testing.T) {
	good, bad := app.DeviceReport{Status: "ok"}, app.DeviceReport{Status: "failed", Err: errors.New("x")}
	for name, c := range map[string]struct {
		reports []app.DeviceReport
		err     error
		want    int
	}{
		"all read":        {[]app.DeviceReport{good, good}, nil, 0},
		"one drive bad":   {[]app.DeviceReport{good, bad}, nil, 1},
		"delivery failed": {[]app.DeviceReport{good}, errors.New("x"), 1},
		"no drives":       {nil, nil, 1},
	} {
		if got := exitCode(c.reports, c.err); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

func TestScanFailureExitsNonZero(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a", "b", "s.db")
	code, _, stderr := exec(t, "s3cret", "once", "--db", db, "--smartctl", filepath.Join(dir, "no-smartctl"), "--webhook", hookURL)
	if code != 1 || stderr == "" {
		t.Errorf("code %d, stderr %q", code, stderr)
	}
	if strings.Contains(stderr, "s3cret") || strings.Contains(stderr, "token-abc") {
		t.Errorf("secret or URL printed: %s", stderr)
	}
	if _, err := os.Stat(db); err != nil {
		t.Errorf("database not created: %v", err)
	}
}

func TestPrintReports(t *testing.T) {
	var out bytes.Buffer
	printReports(&out, []app.DeviceReport{
		{Device: model.Device{Model: "Disk\x1b[2J", Path: "/dev/sda"}, Status: "ok",
			Assessment: scoring.Assessment{Score: model.Ptr(70), Status: "attention", Confidence: "medium", Stale: true,
				Reasons: []scoring.Reason{{Message: "Sektor pending: 8 (penalti 20)"}}}},
		{Device: model.Device{Path: "/dev/sdb"}, Status: "failed", Err: errors.New("boom"),
			Assessment: scoring.Assessment{Status: "unknown", Confidence: "low"}},
		{Device: model.Device{Path: "/dev/sdc"}, Status: "standby"},
	})
	got := out.String()
	for _, want := range []string{"/dev/sda", "70", "Perlu diperhatikan", "sedang", "usang",
		"Sektor pending: 8 (penalti 20)", "/dev/sdb", "tidak tersedia", "rendah", "boom", "standby"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"\x1b", "—", "aman"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Errorf("output contains %q:\n%s", bad, got)
		}
	}
	out.Reset()
	printReports(&out, nil)
	if !strings.Contains(out.String(), "Tidak ada drive") {
		t.Errorf("empty scan: %q", out.String())
	}
}
