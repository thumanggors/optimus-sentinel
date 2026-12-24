package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

var t0 = time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)

const (
	hdd  = "/dev/sda"
	nvme = "/dev/nvme0"
)

type fakeRead struct {
	json string
	err  error
}

// fakeCollector scans the names in order and answers from reads.
type fakeCollector struct {
	names   []string
	reads   map[string]fakeRead
	scanErr error
	onRead  func(name string)
}

func (f *fakeCollector) set(name, json string, err error) {
	if !slices.Contains(f.names, name) {
		f.names = append(f.names, name)
	}
	if f.reads == nil {
		f.reads = map[string]fakeRead{}
	}
	f.reads[name] = fakeRead{json, err}
}

func (f *fakeCollector) drop(name string) {
	f.names = slices.DeleteFunc(f.names, func(n string) bool { return n == name })
}

func (f *fakeCollector) Scan(context.Context) ([]collector.DeviceRef, error) {
	var refs []collector.DeviceRef
	for _, n := range f.names {
		refs = append(refs, collector.DeviceRef{Name: n})
	}
	return refs, f.scanErr
}

func (f *fakeCollector) Read(_ context.Context, ref collector.DeviceRef) (collector.RawReading, error) {
	if f.onRead != nil {
		f.onRead(ref.Name)
	}
	r := f.reads[ref.Name]
	return collector.RawReading{JSON: []byte(r.json)}, r.err
}

type sent struct {
	alert  alert.Alert
	device model.Device
}

type fakeNotifier struct {
	sent   []sent
	fail   map[string]error // by rule
	onSend func(alert.Alert)
}

func (f *fakeNotifier) Send(_ context.Context, a alert.Alert, d model.Device) (int, error) {
	if f.onSend != nil {
		f.onSend(a)
	}
	f.sent = append(f.sent, sent{a, d})
	if err := f.fail[a.RuleID]; err != nil {
		return 4, err
	}
	return 1, nil
}

func (f *fakeNotifier) rules() []string {
	var out []string
	for _, s := range f.sent {
		out = append(out, s.alert.RuleID)
	}
	return out
}

type env struct {
	t        *testing.T
	app      *App
	col      *fakeCollector
	notifier *fakeNotifier
	now      time.Time
	dbPath   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, col: &fakeCollector{}, notifier: &fakeNotifier{}, now: t0,
		dbPath: filepath.Join(t.TempDir(), "s.db")}
	s, err := store.Open(e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e.app = &App{Collector: e.col, Store: s, Notifier: e.notifier, Now: func() time.Time { return e.now }}
	return e
}

// cycle runs once and moves the clock 15 minutes on.
func (e *env) cycle() []DeviceReport {
	e.t.Helper()
	reports, err := e.app.RunOnce(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	e.now = e.now.Add(15 * time.Minute)
	return reports
}

func (e *env) history(id string) []model.Snapshot {
	e.t.Helper()
	h, err := e.app.Store.History(id, time.Time{})
	if err != nil {
		e.t.Fatal(err)
	}
	return h
}

func (e *env) active(id string) []alert.Alert {
	e.t.Helper()
	a, err := e.app.Store.ActiveAlerts(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func (e *env) count(query string) int {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "smartctl", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// drive is a report of a healthy ATA disk. wwn 0 leaves the WWN out.
func drive(serial, firmware string, wwn int) string {
	w := ""
	if wwn != 0 {
		w = fmt.Sprintf(`"wwn": {"naa": 5, "oui": 1, "id": %d},`, wwn)
	}
	return fmt.Sprintf(`{"device": {"protocol": "ATA"}, "model_name": "M", "serial_number": %q,
		"firmware_version": %q, %s "smart_status": {"passed": true}}`, serial, firmware, w)
}

func byPath(t *testing.T, reports []DeviceReport, path string) DeviceReport {
	t.Helper()
	for _, r := range reports {
		if r.Device.Path == path {
			return r
		}
	}
	t.Fatalf("no report for %s in %+v", path, reports)
	return DeviceReport{}
}

func hasRule(alerts []alert.Alert, rule string) bool {
	return slices.ContainsFunc(alerts, func(a alert.Alert) bool { return a.RuleID == rule })
}

var errRead = errors.New("read failed")

func TestRunOnceStoresAndAlerts(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, fixture(t, "synthetic-nvme.json"), nil)
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)

	reports := e.cycle()
	if len(reports) != 2 {
		t.Fatalf("got %d reports", len(reports))
	}
	for _, r := range reports {
		if r.Err != nil || r.Status != "ok" || r.Assessment.Score == nil || r.Device.ID == "" {
			t.Errorf("report %+v", r)
		}
		if len(e.history(r.Device.ID)) != 1 {
			t.Errorf("%s: snapshot not stored", r.Device.Path)
		}
	}
	if !hasRule(e.active(byPath(t, reports, hdd).Device.ID), "pending") {
		t.Error("HDD has no pending alert")
	}
	if !slices.Contains(e.notifier.rules(), "pending") || !slices.Contains(e.notifier.rules(), "device_new") {
		t.Errorf("sent %v", e.notifier.rules())
	}
	if n := e.count(`SELECT count(*) FROM assessments`); n != 2 {
		t.Errorf("%d assessments", n)
	}

	before := len(e.notifier.sent)
	e.cycle()
	if got := e.notifier.rules()[before:]; len(got) != 0 {
		t.Errorf("second cycle sent %v", got)
	}
}

func TestOneBadDriveDoesNotStopOthers(t *testing.T) {
	for name, bad := range map[string]fakeRead{
		"read error":  {"", errRead},
		"bad JSON":    {`{"model_name": 5}`, nil},
		"no identity": {`{"device": {"protocol": "ATA"}}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.col.set("/dev/sdz", bad.json, bad.err)
			e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
			reports := e.cycle()
			if len(reports) != 2 {
				t.Fatalf("got %+v", reports)
			}
			if r := byPath(t, reports, "/dev/sdz"); r.Err == nil || r.Status != "failed" || r.Assessment.Score != nil {
				t.Errorf("bad drive: %+v", r)
			}
			if r := byPath(t, reports, hdd); r.Err != nil || r.Assessment.Score == nil {
				t.Errorf("good drive: %+v", r)
			}
			if n := e.count(`SELECT count(*) FROM devices`); n != 1 {
				t.Errorf("%d devices stored", n)
			}
		})
	}
}

func TestThreeFailuresRaiseUnreadable(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	e.col.set(hdd, "", errRead)
	for i := 1; i <= 4; i++ {
		r := e.cycle()[0]
		if r.Device.ID != id || r.Status != "failed" || !errors.Is(r.Err, errRead) {
			t.Fatalf("cycle %d: %+v", i, r)
		}
		if got, want := hasRule(e.active(id), "unreadable"), i >= 3; got != want {
			t.Errorf("cycle %d: unreadable alert %v, want %v", i, got, want)
		}
	}
	n := 0
	for _, rule := range e.notifier.rules() {
		if rule == "unreadable" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("unreadable sent %d times", n)
	}
}

func TestStandbyIsNotFailure(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	e.notifier.sent = nil
	e.col.set(hdd, "", fmt.Errorf("wrapped: %w", collector.ErrStandby))
	for range 3 {
		if r := e.cycle()[0]; r.Status != "standby" || r.Err != nil || r.Device.ID != id {
			t.Fatalf("got %+v", r)
		}
	}
	if len(e.active(id)) != 0 || len(e.notifier.sent) != 0 {
		t.Errorf("alerts %+v, sent %v", e.active(id), e.notifier.rules())
	}
	if h := e.history(id); len(h) != 4 || h[3].Status != "standby" {
		t.Errorf("history %+v", h)
	}
}

// Standby neither counts as a failure nor resets the count, and leaves the
// alert lifecycle alone.
func TestStandbyKeepsFailureCount(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	standby := func() {
		e.col.set(hdd, "", collector.ErrStandby)
		e.cycle()
	}
	fail := func() {
		e.col.set(hdd, "", errRead)
		e.cycle()
	}
	fail()
	standby()
	fail()
	standby()
	if hasRule(e.active(id), "unreadable") {
		t.Fatal("standby counted as a failure")
	}
	fail()
	if !hasRule(e.active(id), "unreadable") {
		t.Fatal("standby reset the failures")
	}
	for range 4 {
		standby()
	}
	if a := e.active(id); len(a) != 1 || a[0].OKStreak != 0 {
		t.Fatalf("standby evaluated alerts: %+v", a)
	}
	e.col.set(hdd, drive("S", "F1", 0), nil)
	e.cycle()
	fail()
	if h := e.history(id); failedReads(h) != 1 {
		t.Errorf("a good read did not reset the count: %d", failedReads(h))
	}
}

func TestUnknownUnreadablePathIsReported(t *testing.T) {
	for want, err := range map[model.ReadStatus]error{"failed": errRead, "standby": collector.ErrStandby} {
		e := newEnv(t)
		e.col.set(hdd, "", err)
		r := e.cycle()[0]
		if r.Status != want || !errors.Is(r.Err, err) || r.Device.Path != hdd || r.Device.ID != "" {
			t.Errorf("got %+v", r)
		}
		if n := e.count(`SELECT count(*) FROM devices`) + e.count(`SELECT count(*) FROM snapshots`); n != 0 {
			t.Errorf("%d rows stored", n)
		}
	}
}

func TestNewTwinDoesNotMoveHistory(t *testing.T) {
	for _, wwn := range []int{0, 1} {
		e := newEnv(t)
		e.col.set("/dev/sda", drive("S", "F1", wwn), nil)
		a := e.cycle()[0]
		if a.Device.WeakIdentity {
			t.Error("a lone serial is weak")
		}
		e.col.set("/dev/sdb", drive("S", "F1", wwn*2), nil)
		for range 2 {
			reports := e.cycle()
			ra, rb := byPath(t, reports, "/dev/sda"), byPath(t, reports, "/dev/sdb")
			if ra.Device.ID != a.Device.ID || rb.Device.ID == a.Device.ID {
				t.Fatalf("wwn %d: a %s, was %s; b %s", wwn, ra.Device.ID, a.Device.ID, rb.Device.ID)
			}
			if !ra.Device.WeakIdentity || !rb.Device.WeakIdentity {
				t.Error("twins are not weak")
			}
		}
	}
}

func TestSleepingTwinDoesNotChangeKey(t *testing.T) {
	e := newEnv(t)
	e.col.set("/dev/sda", drive("S", "F1", 0), nil)
	e.col.set("/dev/sdb", drive("S", "F1", 0), nil)
	first := e.cycle()
	for _, asleep := range []string{"/dev/sda", "/dev/sdb"} {
		e.col.set("/dev/sda", drive("S", "F1", 0), nil)
		e.col.set("/dev/sdb", drive("S", "F1", 0), nil)
		e.col.set(asleep, "", collector.ErrStandby)
		reports := e.cycle()
		for _, p := range []string{"/dev/sda", "/dev/sdb"} {
			if got, want := byPath(t, reports, p).Device.ID, byPath(t, first, p).Device.ID; got != want {
				t.Errorf("%s asleep: %s is %s, was %s", asleep, p, got, want)
			}
		}
	}
}

// The twin first appears while the known drive sleeps: it must not be taken
// for it.
func TestNewTwinWhileKnownDriveSleeps(t *testing.T) {
	e := newEnv(t)
	e.col.set("/dev/sda", drive("S", "F1", 0), nil)
	a := e.cycle()[0].Device.ID
	e.col.set("/dev/sda", "", collector.ErrStandby)
	e.col.set("/dev/sdb", drive("S", "F1", 0), nil)
	reports := e.cycle()
	if byPath(t, reports, "/dev/sda").Device.ID != a || byPath(t, reports, "/dev/sdb").Device.ID == a {
		t.Fatalf("got %+v", reports)
	}
}

func TestLoneTwinDoesNotTakeBareHistory(t *testing.T) {
	e := newEnv(t)
	e.col.set("/dev/sda", drive("S", "F1", 1), nil)
	a := e.cycle()[0].Device.ID // stored under the bare key
	e.col.set("/dev/sdb", drive("S", "F1", 2), nil)
	b := byPath(t, e.cycle(), "/dev/sdb").Device.ID

	// Only b is left, first where it was, then at another path and at a's.
	e.col.drop("/dev/sda")
	if got := byPath(t, e.cycle(), "/dev/sdb").Device.ID; got != b {
		t.Errorf("same path: got %s, want %s", got, b)
	}
	for _, path := range []string{"/dev/sdc", "/dev/sda"} {
		e.col.names = nil
		e.col.set(path, drive("S", "F1", 2), nil)
		if got := byPath(t, e.cycle(), path).Device.ID; got != b {
			t.Errorf("%s: got %s, want %s", path, got, b)
		}
	}
	// Without a WWN nothing says which twin it is, so it is neither.
	e.col.names = nil
	e.col.set("/dev/sdd", drive("S", "F1", 0), nil)
	if got := byPath(t, e.cycle(), "/dev/sdd").Device; got.ID == a || got.ID == b || !got.WeakIdentity {
		t.Errorf("ambiguous twin got %+v", got)
	}
}

func TestDriveKeepsHistoryAcrossRename(t *testing.T) {
	e := newEnv(t)
	e.col.set("/dev/sda", drive("S", "F1", 1), nil)
	id := e.cycle()[0].Device.ID
	// Another drive that cannot be read now has the old path.
	e.col.set("/dev/sda", "", errRead)
	e.col.set("/dev/sdb", drive("S", "F1", 1), nil)
	reports := e.cycle()
	if got := byPath(t, reports, "/dev/sdb"); got.Device.ID != id || got.Device.WeakIdentity {
		t.Errorf("renamed drive: %+v", got)
	}
	if got := byPath(t, reports, "/dev/sda"); got.Device.ID != "" {
		t.Errorf("failure blamed on the renamed drive: %+v", got)
	}
}

func TestAbsentDriveCountsAsFailedForAWeek(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	e.col.set(nvme, drive("OTHER", "F1", 0), nil)
	id := byPath(t, e.cycle(), hdd).Device.ID
	e.col.drop(hdd)
	for range 3 {
		if r := byPath(t, e.cycle(), hdd); r.Status != "failed" || r.Err == nil || r.Device.ID != id {
			t.Fatalf("got %+v", r)
		}
	}
	if !hasRule(e.active(id), "unreadable") {
		t.Error("no unreadable alert")
	}

	e.now = t0.Add(7 * 24 * time.Hour)
	if got := e.cycle(); len(got) != 2 {
		t.Errorf("after exactly 7 days: %d reports", len(got))
	}
	n := len(e.history(id))
	e.now = t0.Add(7*24*time.Hour + time.Second)
	if got := e.cycle(); len(got) != 1 || len(e.history(id)) != n {
		t.Errorf("after 7 days: %d reports, %d snapshots, had %d", len(got), len(e.history(id)), n)
	}
}

func TestAlertsAreSavedBeforeDelivery(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
	e.col.set(nvme, fixture(t, "synthetic-nvme.json"), nil)
	e.notifier.fail = map[string]error{"device_new": errors.New("webhook down")}
	reported := 0
	e.app.OnReports = func(r []DeviceReport) {
		reported = len(r)
		if len(e.notifier.sent) != 0 {
			t.Error("reported after the first delivery")
		}
	}
	e.notifier.onSend = func(a alert.Alert) {
		if a.ID == 0 {
			t.Errorf("%s sent without an ID", a.RuleID)
		}
		if n := e.count(fmt.Sprintf(`SELECT count(*) FROM alerts WHERE id = %d AND rule_id = '%s'`, a.ID, a.RuleID)); n != 1 {
			t.Errorf("%s: ID %d is not the saved alert", a.RuleID, a.ID)
		}
		if n := e.count(`SELECT count(*) FROM snapshots`); n != 2 {
			t.Errorf("delivery started after %d of 2 drives", n)
		}
	}
	reports, err := e.app.RunOnce(context.Background())
	if err == nil {
		t.Error("failed delivery not reported")
	}
	if len(reports) != 2 || reports[0].Err != nil || reports[1].Err != nil || reported != 2 {
		t.Errorf("reports %+v, hook saw %d", reports, reported)
	}
	if !slices.Contains(e.notifier.rules(), "pending") {
		t.Errorf("a failure stopped the other deliveries: %v", e.notifier.rules())
	}
	if n := e.count(`SELECT count(*) FROM deliveries`); n != len(e.notifier.sent) {
		t.Errorf("%d deliveries recorded, %d sent", n, len(e.notifier.sent))
	}
	if n := e.count(`SELECT count(*) FROM deliveries d JOIN alerts a ON a.id = d.alert_id
		WHERE d.ok = (a.rule_id != 'device_new') AND d.attempt = CASE a.rule_id WHEN 'device_new' THEN 4 ELSE 1 END`); n != len(e.notifier.sent) {
		t.Errorf("only %d deliveries have the right result", n)
	}
}

func TestNilNotifierStillSavesAlerts(t *testing.T) {
	e := newEnv(t)
	e.app.Notifier = nil
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
	if id := e.cycle()[0].Device.ID; !hasRule(e.active(id), "pending") {
		t.Error("alert not saved")
	}
	if n := e.count(`SELECT count(*) FROM deliveries`); n != 0 {
		t.Errorf("%d deliveries", n)
	}
}

// A scan that fails says nothing about the drives, but they are not monitored
// either, and that must not stay silent.
func TestFailedScanCountsAsUnreadable(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	e.col.scanErr = errors.New("scan failed")
	for range 3 {
		reports, err := e.app.RunOnce(context.Background())
		if !errors.Is(err, e.col.scanErr) || !errors.Is(err, ErrScan) {
			t.Errorf("error %v", err)
		}
		if len(reports) != 1 || reports[0].Status != "failed" || !errors.Is(reports[0].Err, ErrScan) {
			t.Fatalf("reports %+v", reports)
		}
		e.now = e.now.Add(15 * time.Minute)
	}
	if a := e.active(id); len(a) != 1 || a[0].RuleID != alert.UnreadableRule || len(e.history(id)) != 4 {
		t.Errorf("alerts %+v, %d snapshots", a, len(e.history(id)))
	}
	e.col.scanErr = nil
	if r := e.cycle(); r[0].Status != "ok" || r[0].Device.ID != id {
		t.Errorf("afterwards %+v", r)
	}
}

func TestFailedScanWithoutKnownDrives(t *testing.T) {
	e := newEnv(t)
	e.col.scanErr = errors.New("scan failed")
	e.app.OnReports = func(r []DeviceReport) { t.Errorf("reported %+v", r) } // reads as "no drives"
	for _, db := range []*store.Store{e.app.Store, nil} {
		e.app.Store = db
		if reports, err := e.app.RunOnce(context.Background()); !errors.Is(err, e.col.scanErr) || len(reports) != 0 {
			t.Errorf("got %v, %v", reports, err)
		}
	}
}

func TestCancelledScanSaysNothingAboutTheDrives(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.col.scanErr = ctx.Err()
	if reports, err := e.app.RunOnce(ctx); !errors.Is(err, context.Canceled) || len(reports) != 0 || len(e.history(id)) != 1 {
		t.Errorf("got %v, %v, %d snapshots", reports, err, len(e.history(id)))
	}
}

func TestPanicOverOneDriveLeavesTheOthers(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S1", "F1", 0), nil)
	e.col.set(nvme, drive("S2", "F1", 0), nil)
	e.app.Assess = func(in scoring.Input) scoring.Assessment {
		if in.Device.Serial == "S1" {
			panic("odd drive")
		}
		return scoring.Assess(in)
	}
	for range 2 {
		reports := e.cycle()
		bad, good := byPath(t, reports, hdd), byPath(t, reports, nvme)
		var p *PanicError
		if !errors.As(bad.Err, &p) || !strings.Contains(bad.Err.Error(), "odd drive") || !strings.Contains(p.Stack, "once_test.go") {
			t.Errorf("odd drive: %v", bad.Err)
		}
		if good.Err != nil || good.Assessment.RulesetVersion == "" {
			t.Errorf("other drive: %+v", good)
		}
	}
	// A drive that is gone is processed in another place.
	e.col.drop(hdd)
	if r := byPath(t, e.cycle(), hdd); r.Err == nil || !strings.Contains(r.Err.Error(), "odd drive") {
		t.Errorf("gone: %v", r.Err)
	}
}

func TestCancelBlamesNoDrive(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, drive("S", "F1", 0), nil)
	id := e.cycle()[0].Device.ID
	ctx, cancel := context.WithCancel(context.Background())
	e.col.onRead = func(string) { cancel() }
	e.col.set(hdd, "", context.Canceled)
	if _, err := e.app.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if n := len(e.history(id)); n != 1 {
		t.Errorf("%d snapshots", n)
	}
}

func TestFirmwareChangedNeedsBothValues(t *testing.T) {
	e := newEnv(t)
	for i, step := range []struct {
		firmware string
		want     bool
	}{{"F1", false}, {"F1", false}, {"F2", true}, {"", false}, {"F3", false}, {"F4", true}} {
		e.notifier.sent = nil
		e.col.set(hdd, drive("S", step.firmware, 0), nil)
		e.cycle()
		if got := slices.Contains(e.notifier.rules(), "firmware_changed"); got != step.want {
			t.Errorf("step %d (%q): %v, want %v", i, step.firmware, got, step.want)
		}
		// Unsuccessful reads in between do not hide the change.
		e.col.set(hdd, "", errRead)
		e.cycle()
	}
}

func TestStoredRatingReachesScoring(t *testing.T) {
	e := newEnv(t)
	id, _, err := e.app.Store.UpsertDevice("SYNTHETIC HDD|SYN0003",
		model.Device{Model: "SYNTHETIC HDD", Serial: "SYN0003", Path: hdd, RatingTBWBytes: model.Ptr[uint64](600e12)})
	if err != nil {
		t.Fatal(err)
	}
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
	d := e.cycle()[0].Device
	if d.ID != id || d.RatingTBWBytes == nil || *d.RatingTBWBytes != 600e12 {
		t.Errorf("got %+v", d)
	}
}

// A partial history could make a rising counter look calm and resolve its alert.
func TestUnreadableHistoryLeavesAlertsAlone(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
	id := e.cycle()[0].Device.ID
	before := e.active(id)
	assessments := e.count(`SELECT count(*) FROM assessments`)

	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE snapshots SET taken_at = 'broken'`); err != nil {
		t.Fatal(err)
	}
	e.notifier.sent = nil
	e.col.set(hdd, drive("SYN0003", "F1", 0), nil)
	e.col.reads[hdd] = fakeRead{json: strings.Replace(e.col.reads[hdd].json, `"M"`, `"SYNTHETIC HDD"`, 1)}
	r := e.cycle()[0]
	if r.Err == nil || r.Device.ID != id || r.Assessment.Score != nil || r.Assessment.Status != "unknown" {
		t.Errorf("report %+v", r)
	}
	if n := e.count(`SELECT count(*) FROM snapshots`); n != 2 {
		t.Errorf("%d snapshots, want the new one saved", n)
	}
	if n := e.count(`SELECT count(*) FROM assessments`); n != assessments {
		t.Errorf("%d assessments, had %d", n, assessments)
	}
	if after := e.active(id); !reflect.DeepEqual(after, before) || len(e.notifier.sent) != 0 {
		t.Errorf("alerts changed from %+v to %+v, sent %v", before, after, e.notifier.rules())
	}
}

func TestMostSevereAlertIsDeliveredFirst(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, fixture(t, "synthetic-ata-hdd.json"), nil)
	e.col.set(nvme, strings.Replace(drive("BAD", "F1", 0), `"passed": true`, `"passed": false`, 1), nil)
	e.cycle()
	var got []alert.Severity
	for _, s := range e.notifier.sent {
		got = append(got, s.alert.Severity)
	}
	if len(got) < 3 || got[0] != alert.Critical || !slices.IsSortedFunc(got, func(a, b alert.Severity) int { return int(b - a) }) {
		t.Errorf("severities in order of delivery: %v", got)
	}
}
