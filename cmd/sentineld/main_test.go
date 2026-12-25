package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/service"
	"optimus-sentinel/internal/store"
	"optimus-sentinel/internal/version"
)

// fakeEnv makes this test binary answer like smartctl, so that whole runs can be
// tested without smartctl or a drive. Its value is the report for every drive.
const fakeEnv = "SENTINEL_TEST_SMARTCTL"

func TestMain(m *testing.M) {
	installService = func(service.InstallOptions) (service.Installed, error) { panic("a test reached the service manager") }
	uninstallService = func() error { panic("a test reached the service manager") }
	precheck = func() (string, error) { panic("a test looked at the installation") }
	checkData = func(bool) (store.State, error) { panic("a test looked at the database of the service") }
	closeApp = func() (int, error) { panic("a test closed programs") }
	deleteData = func() error { panic("a test deleted the data folder") }
	report := os.Getenv(fakeEnv)
	switch {
	case report == "":
		os.Exit(m.Run())
	case report == brokenScan:
		os.Exit(2)
	case slices.Equal(os.Args[1:], []string{"--scan", "--json"}):
		fmt.Print(`{"devices": [{"name": "/dev/nvme0"}, {"name": "/dev/nvme0"}]}`)
	case slices.Equal(os.Args[1:], []string{"--json", "-a", "-n", "standby", "/dev/nvme0"}):
		fmt.Print(report)
	default:
		os.Exit(1)
	}
	os.Exit(0)
}

const brokenScan = "broken"

const failingNVMe = `{"device": {"protocol": "NVMe"}, "model_name": "N", "serial_number": "S1",
	"smart_status": {"passed": false}, "nvme_smart_health_information_log": {"critical_warning": 8,
	"available_spare": 100, "available_spare_threshold": 10, "percentage_used": 1, "media_errors": 0}}`

func fakeSmartctl(t *testing.T, report string) string {
	t.Helper()
	t.Setenv(fakeEnv, report)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestRepeatedScanNameIsWarnedAbout(t *testing.T) {
	bin := fakeSmartctl(t, failingNVMe)
	code, stdout, stderr := exec(t, "", "once", "--db", filepath.Join(t.TempDir(), "s.db"), "--smartctl", bin)
	if code != 0 || strings.Count(stdout, "/dev/nvme0") != 1 {
		t.Errorf("code %d, stdout %s", code, stdout)
	}
	if strings.Count(stderr, "Peringatan") != 1 || !strings.Contains(stderr, "/dev/nvme0") {
		t.Errorf("stderr %q", stderr)
	}
}

func TestUnusableDatabaseStillReportsAndAlerts(t *testing.T) {
	bin := fakeSmartctl(t, failingNVMe)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("this is not a database, but it is long enough to look at"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, db := range map[string]string{
		"not a database":       file,
		"folder not creatable": filepath.Join(file, "sub", "s.db"),
	} {
		var bodies []string
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
		}))
		code, stdout, stderr := exec(t, "s3cret", "once", "--db", db, "--smartctl", bin, "--webhook", server.URL)
		server.Close()
		if code != 1 || !strings.Contains(stderr, "atabase") {
			t.Errorf("%s: code %d, stderr %q", name, code, stderr)
		}
		if !strings.Contains(stdout, "10 dari 100") || !strings.Contains(stdout, "Kritis, backup sekarang") {
			t.Errorf("%s: stdout %s", name, stdout)
		}
		if got := strings.Join(bodies, "\n"); len(bodies) != 3 || !strings.Contains(got, `"smart_failed"`) || strings.Contains(got, "device_new") {
			t.Errorf("%s: sent %s", name, got)
		}
	}
}

func TestWearLine(t *testing.T) {
	for want, r := range map[string]app.DeviceReport{
		"perkiraan sisa 100 sampai 200 hari":                               {Assessment: scoring.Assessment{Wear: scoring.WearEstimate{Available: true, MinDays: 100, MaxDays: 200, Method: "tbw"}}},
		"perkiraan sisa lebih dari 5 tahun":                                {Assessment: scoring.Assessment{Wear: scoring.WearEstimate{Available: true, OverFiveYears: true, MinDays: 2000, MaxDays: 4000}}},
		"belum bisa diperkirakan (Riwayat keausan belum mencakup 30 hari)": {Assessment: scoring.Assessment{Wear: scoring.WearEstimate{Reason: "Riwayat keausan belum mencakup 30 hari"}}},
		"tidak ada perkiraan untuk HDD":                                    {Device: model.Device{Kind: "HDD"}, Assessment: scoring.Assessment{Wear: scoring.WearEstimate{Reason: "x"}}},
	} {
		var out bytes.Buffer
		printReports(&out, []app.DeviceReport{r})
		if !strings.Contains(out.String(), "Keausan   : "+want+"\n") {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}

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
	code = run(context.Background(), args, getenv, &out, &errOut, nil)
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
		"run, extra":       {"run", hookURL},
		"run, flag":        {"run", "--db", db},
		"run, no value":    {"run", "--data"},
		"run, empty":       {"run", "--data", ""},
		"run, relative":    {"run", "--data", "token-abc"},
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

func TestUsageWarnsAboutTheServiceDatabase(t *testing.T) {
	code, stdout, _ := exec(t, "", "help")
	if code != 0 || !strings.Contains(stdout, "Jangan jalankan once pada database milik service") {
		t.Errorf("code %d, usage %s", code, stdout)
	}
}

// The folder above this one belongs to a user, so the real check refuses it before
// anything is created, read or opened.
func TestRunRefusesAFolderOfAUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the temporary folders of root pass")
	}
	dir := filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // nothing is monitored even if an account such as SYSTEM gets past the check
	var stderr bytes.Buffer
	code := run(ctx, []string{"run", "--data", dir}, os.Getenv, io.Discard, &stderr, nil)
	if code != 1 || !strings.Contains(stderr.String(), "ditolak") {
		t.Errorf("code %d, stderr %q", code, &stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the folder was created")
	}
}

func TestFailedScanShowsTheKnownDrives(t *testing.T) {
	db := filepath.Join(t.TempDir(), "s.db")
	bin := fakeSmartctl(t, brokenScan)
	code, stdout, stderr := exec(t, "", "once", "--db", db, "--smartctl", bin)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "pemindaian drive gagal") {
		t.Errorf("no known drive: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	fakeSmartctl(t, failingNVMe)
	if code, _, stderr := exec(t, "", "once", "--db", db, "--smartctl", bin); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	fakeSmartctl(t, brokenScan)
	code, stdout, stderr = exec(t, "", "once", "--db", db, "--smartctl", bin)
	if code != 1 || !strings.Contains(stdout, "N (/dev/nvme0)") || !strings.Contains(stdout, "gagal dibaca") ||
		strings.Contains(stdout, "Tidak ada drive") || !strings.Contains(stderr, "pemindaian drive gagal") {
		t.Errorf("known drive: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestVersion(t *testing.T) {
	if code, stdout, _ := exec(t, "", "--version"); code != 0 || stdout != version.Version+"\n" {
		t.Errorf("code %d, stdout %q", code, stdout)
	}
}

// Only one exact answer to the question of the uninstaller may delete the history. The
// first button is the one for Enter, see the comment there.
func TestUninstallerKeepsTheDataUnlessTold(t *testing.T) {
	data, err := os.ReadFile("../../packaging/windows/setup.iss")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), "\r", "")
	ask := regexp.MustCompile(`(?s)\nprocedure AskAboutData\(.*?\nend;\n`).FindString(text)
	if strings.Count(text, "'delete-data --yes'") != 1 || !strings.Contains(ask, "'delete-data --yes'") {
		t.Fatal("the data is deleted elsewhere too")
	}
	for _, want := range []string{
		"  Answer := KeepData;\n  try\n    Answer := SuppressibleTaskDialogMsgBox(",
		"MB_YESNO, ['Simpan histori dan pengaturan'",
		", 0, KeepData);",
		"  if Answer <> DeleteData then\n    Exit;\n",
	} {
		if !strings.Contains(ask, want) {
			t.Errorf("not in AskAboutData: %q", want)
		}
	}
	if !strings.Contains(text, "  KeepData = IDYES;\n  DeleteData = IDNO;\n") { // the first and the second button
		t.Error("the answers have other values")
	}
	silent, question := strings.Index(ask, "if UninstallSilent or"), strings.Index(ask, "TaskDialogMsgBox")
	if silent < 0 || silent > question {
		t.Error("asks in silent mode")
	}
	if i, j := strings.Index(ask, "['Simpan"), strings.Index(ask, "'Hapus permanen'"); i < 0 || j < i {
		t.Error("Hapus permanen is not the second button")
	}
}
