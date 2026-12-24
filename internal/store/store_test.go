package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

var t0 = time.Date(2026, 3, 10, 8, 30, 15, 0, time.UTC)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "s.db"))
}

func device(t *testing.T, s *Store, key string) string {
	t.Helper()
	id, _, err := s.UpsertDevice(key, model.Device{Model: "M", Serial: key, Path: "/dev/" + key, Protocol: "NVMe", Kind: "SSD"})
	must(t, err)
	return id
}

func count(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	must(t, s.db.QueryRow(query, args...).Scan(&n))
	return n
}

// migrations returns the embedded first migration plus the given files.
func migrations(t *testing.T, extra map[string]string) fstest.MapFS {
	t.Helper()
	first, err := fs.ReadFile(embedded, "migrations/0001_init.sql")
	must(t, err)
	m := fstest.MapFS{"0001_init.sql": {Data: first}}
	for name, sql := range extra {
		m[name] = &fstest.MapFile{Data: []byte(sql)}
	}
	return m
}

var second = map[string]string{"0002_note.sql": "ALTER TABLE devices ADD COLUMN note TEXT;"}

func backups(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	must(t, err)
	var out []string
	prefix := filepath.Base(path) + ".bak-"
	for _, e := range entries {
		if name := e.Name(); len(name) > len(prefix) && name[:len(prefix)] == prefix {
			out = append(out, filepath.Join(filepath.Dir(path), name))
		}
	}
	return out
}

func TestSnapshotRoundTripKeepsNil(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")

	zero := model.Metrics{
		TemperatureC: model.Ptr(0), TempWarnC: model.Ptr(0), TempCritC: model.Ptr(0),
		PercentageUsed: model.Ptr(0), AvailableSparePct: model.Ptr(0), SpareThreshold: model.Ptr(0),
		PowerOnHours: model.Ptr[uint64](0), PowerCycles: model.Ptr[uint64](0),
		BytesWritten: model.Ptr[uint64](0), BytesRead: model.Ptr[uint64](0),
		MediaErrors: model.Ptr[uint64](0), ErrorLogEntries: model.Ptr[uint64](0),
		UnsafeShutdowns: model.Ptr[uint64](0), ReallocatedSectors: model.Ptr[uint64](0),
		ReportedUncorrect: model.Ptr[uint64](0), PendingSectors: model.Ptr[uint64](0),
		OfflineUncorrectable: model.Ptr[uint64](0), CRCErrors: model.Ptr[uint64](0),
		CriticalWarning: model.Ptr[uint8](0),
		SmartPassed:     model.Ptr(false), PrefailBelowThreshold: model.Ptr(false),
		PrefailIDs: []int{}, PrefailFailingIDs: []int{},
	}
	// Every field must be listed above, so none escapes the round trip.
	v := reflect.ValueOf(zero)
	for i := range v.NumField() {
		if v.Field(i).IsNil() {
			t.Fatalf("test does not set %s", v.Type().Field(i).Name)
		}
	}
	// Distinct values catch columns that are swapped on the way in or out.
	distinct := model.Metrics{}
	d := reflect.ValueOf(&distinct).Elem()
	for i := range d.NumField() {
		if d.Field(i).Kind() == reflect.Slice {
			d.Field(i).Set(reflect.ValueOf([]int{i + 1, 0}))
			continue
		}
		p := reflect.New(d.Field(i).Type().Elem())
		switch p.Elem().Kind() {
		case reflect.Int:
			p.Elem().SetInt(int64(i + 1))
		case reflect.Uint64, reflect.Uint8:
			p.Elem().SetUint(uint64(i + 1))
		case reflect.Bool:
			p.Elem().SetBool(d.Type().Field(i).Name == "SmartPassed")
		}
		d.Field(i).Set(p)
	}

	want := []model.Snapshot{
		{DeviceID: id, TakenAt: t0, Status: "failed"},
		{DeviceID: id, Firmware: "F1", TakenAt: t0.Add(time.Hour), Status: "ok", Metrics: zero},
		{DeviceID: id, Firmware: "F2", TakenAt: t0.Add(2 * time.Hour), Status: "standby", Metrics: distinct},
	}
	for _, sn := range want {
		must(t, s.SaveSnapshot(sn, nil, nil))
	}
	got, err := s.History(id, time.Time{})
	must(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestLargeCountersSurvive(t *testing.T) {
	s := newStore(t)
	big := []uint64{math.MaxInt64, math.MaxInt64 + 1, math.MaxUint64}
	id, _, err := s.UpsertDevice("a", model.Device{Path: "p", CapacityBytes: &big[2], RatingTBWBytes: &big[1]})
	must(t, err)
	for i, n := range big {
		sn := model.Snapshot{DeviceID: id, TakenAt: t0.Add(time.Duration(i) * time.Hour), Status: "ok",
			Metrics: model.Metrics{BytesWritten: &n, MediaErrors: &n}}
		must(t, s.SaveSnapshot(sn, []model.ATAAttribute{{ID: 1, Raw: n}}, []byte("{}")))
	}
	h, err := s.History(id, time.Time{})
	must(t, err)
	for i, n := range big {
		if got := *h[i].Metrics.BytesWritten; got != n {
			t.Errorf("bytes written = %d, want %d", got, n)
		}
		if got := *h[i].Metrics.MediaErrors; got != n {
			t.Errorf("media errors = %d, want %d", got, n)
		}
		var raw uint64Value
		must(t, s.db.QueryRow(`SELECT raw FROM ata_attributes ORDER BY snapshot_id LIMIT 1 OFFSET ?`, i).Scan(&raw))
		if raw.v != n {
			t.Errorf("attribute raw = %d, want %d", raw.v, n)
		}
	}
	d, ok, err := s.FindByPath("p")
	must(t, err)
	if !ok || *d.CapacityBytes != big[2] || *d.RatingTBWBytes != big[1] {
		t.Fatalf("device = %+v", d)
	}
	a := alert.Alert{DeviceID: id, RuleID: "r", Severity: alert.Warning, State: "open", Value: math.MaxUint64, OpenedAt: t0}
	must(t, s.SaveAlert(&a))
	active, err := s.ActiveAlerts(id)
	must(t, err)
	if active[0].Value != math.MaxUint64 {
		t.Fatalf("alert value = %d", active[0].Value)
	}
}

func TestHistoryOrderSinceAndUTC(t *testing.T) {
	s := newStore(t)
	id, other := device(t, s, "a"), device(t, s, "b")
	zone := time.FixedZone("x", 7*3600)
	first := t0.Add(123456789 * time.Nanosecond)
	for _, at := range []time.Time{t0.Add(2 * time.Hour), first.In(zone), t0.Add(time.Second)} {
		must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: at, Status: "ok"}, nil, nil))
	}
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: other, TakenAt: t0, Status: "ok"}, nil, nil))

	h, err := s.History(id, time.Time{})
	must(t, err)
	// In the order they were saved: the clock may have been wrong for a while.
	want := []time.Time{t0.Add(2 * time.Hour), first, t0.Add(time.Second)}
	if len(h) != len(want) {
		t.Fatalf("len = %d", len(h))
	}
	for i := range want {
		if h[i].TakenAt != want[i] {
			t.Errorf("h[%d] = %v, want %v", i, h[i].TakenAt, want[i])
		}
	}
	h, err = s.History(id, t0.Add(time.Second).In(zone))
	must(t, err)
	if len(h) != 2 {
		t.Fatalf("since: len = %d, want 2", len(h))
	}
}

func TestSaveSnapshotRejectsBadInput(t *testing.T) {
	s := newStore(t)
	if err := s.SaveSnapshot(model.Snapshot{DeviceID: "missing", TakenAt: t0, Status: "ok"}, nil, nil); err == nil {
		t.Error("unknown device accepted")
	}
	id := device(t, s, "a")
	if err := s.SaveSnapshot(model.Snapshot{DeviceID: id, Status: "ok"}, nil, nil); err == nil {
		t.Error("zero time accepted")
	}
	// A failing attribute insert must take the snapshot with it.
	_, err := s.db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON ata_attributes WHEN NEW.attr_id = 9
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	must(t, err)
	attrs := []model.ATAAttribute{{ID: 5}, {ID: 9}}
	if err := s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok"}, attrs, []byte("{}")); err == nil {
		t.Error("refused attribute accepted")
	}
	for _, table := range []string{"snapshots", "ata_attributes", "raw_readings"} {
		if n := count(t, s, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s rows = %d, want 0", table, n)
		}
	}
}

func TestRepeatedAttributeIDKeepsBothRows(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	attrs := []model.ATAAttribute{{ID: 5, Name: "first", Raw: 1}, {ID: 5, Name: "second", Raw: 2}}
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok"}, attrs, nil))
	if n := count(t, s, `SELECT count(*) FROM snapshots`); n != 1 {
		t.Fatalf("snapshots = %d", n)
	}
	for seq, want := range attrs {
		if n := count(t, s, `SELECT count(*) FROM ata_attributes WHERE seq = ? AND attr_id = 5 AND name = ? AND raw = ?`,
			seq, want.Name, want.Raw); n != 1 {
			t.Errorf("row %d: found %d", seq, n)
		}
	}
}

func TestAttributesStored(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	want := model.ATAAttribute{ID: 5, Value: 99, Worst: 98, Thresh: 10, Name: "Realloc", WhenFailed: "now", Raw: 7, Prefail: true}
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok"}, []model.ATAAttribute{want}, nil))
	var got model.ATAAttribute
	var raw uint64Value
	must(t, s.db.QueryRow(`SELECT attr_id, value, worst, thresh, name, when_failed, raw, prefail FROM ata_attributes`).
		Scan(&got.ID, &got.Value, &got.Worst, &got.Thresh, &got.Name, &got.WhenFailed, &raw, &got.Prefail))
	got.Raw = raw.v
	if got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestUpsertDeviceStableID(t *testing.T) {
	s := newStore(t)
	d := model.Device{Model: "M", Serial: "S", Path: "/dev/sda"}
	id1, new1, err := s.UpsertDevice("M|S", d)
	must(t, err)
	id2, new2, err := s.UpsertDevice("M|S", d)
	must(t, err)
	if id1 == "" || id1 != id2 || !new1 || new2 {
		t.Fatalf("got (%q,%v) (%q,%v)", id1, new1, id2, new2)
	}
	id3, new3, err := s.UpsertDevice("M|T", d)
	must(t, err)
	if id3 == id1 || !new3 {
		t.Fatalf("other key: (%q,%v)", id3, new3)
	}
}

func TestUpsertDeviceKeepsStoredValues(t *testing.T) {
	s := newStore(t)
	full := model.Device{Model: "M", Serial: "S", Firmware: "F1", WWN: "w", Path: "/dev/sda", Protocol: "ATA", Kind: "SSD",
		CapacityBytes: model.Ptr[uint64](1000), RatingTBWBytes: model.Ptr[uint64](600), WeakIdentity: true}
	id, _, err := s.UpsertDevice("k", full)
	must(t, err)

	_, _, err = s.UpsertDevice("k", model.Device{Path: "/dev/sda", Kind: "unknown", WeakIdentity: true})
	must(t, err)
	got, ok, err := s.FindByPath("/dev/sda")
	must(t, err)
	want := full
	want.ID = id
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}

	_, _, err = s.UpsertDevice("k", model.Device{Firmware: "F2", Path: "/dev/sdb", RatingTBWBytes: model.Ptr[uint64](700)})
	must(t, err)
	got, ok, err = s.FindByPath("/dev/sdb")
	must(t, err)
	want.Firmware, want.Path, want.WeakIdentity = "F2", "/dev/sdb", false
	want.RatingTBWBytes = model.Ptr[uint64](700)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestFindByPath(t *testing.T) {
	s := newStore(t)
	if _, ok, err := s.FindByPath("/dev/sda"); ok || err != nil {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	upsert := func(key, path string) string {
		id, _, err := s.UpsertDevice(key, model.Device{Path: path})
		must(t, err)
		return id
	}
	a := upsert("a", "/dev/sda")
	b := upsert("b", "/dev/sda")
	find := func() string {
		d, ok, err := s.FindByPath("/dev/sda")
		must(t, err)
		if !ok {
			t.Fatal("not found")
		}
		return d.ID
	}
	if got := find(); got != b {
		t.Fatalf("got %s, want newest %s", got, b)
	}
	upsert("a", "/dev/sda")
	if got := find(); got != a {
		t.Fatalf("got %s, want re-seen %s", got, a)
	}
	upsert("x", "")
	if _, ok, err := s.FindByPath(""); ok || err != nil {
		t.Fatalf("empty path: ok=%v err=%v", ok, err)
	}
}

func TestRawStoredOncePerDay(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	raw := []byte(`{"model_name":"M"}`)
	sn := model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok",
		Metrics: model.Metrics{SmartPassed: model.Ptr(true), MediaErrors: model.Ptr[uint64](0)}}
	must(t, s.SaveSnapshot(sn, nil, raw))
	sn.TakenAt = t0.Add(time.Hour)
	must(t, s.SaveSnapshot(sn, nil, raw))
	if n := count(t, s, `SELECT count(*) FROM raw_readings`); n != 1 {
		t.Fatalf("raw rows = %d, want 1", n)
	}

	var blob []byte
	must(t, s.db.QueryRow(`SELECT data FROM raw_readings`).Scan(&blob))
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	must(t, err)
	got, err := io.ReadAll(zr)
	must(t, err)
	if !bytes.Equal(got, raw) {
		t.Fatalf("raw = %q", got)
	}
}

func TestRawStoredOnChange(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	at := t0
	save := func(status model.ReadStatus, m model.Metrics, wantRows int) {
		t.Helper()
		at = at.Add(time.Minute)
		must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: at, Status: status, Metrics: m}, nil, []byte("{}")))
		if n := count(t, s, `SELECT count(*) FROM raw_readings`); n != wantRows {
			t.Fatalf("raw rows = %d, want %d", n, wantRows)
		}
	}
	m := model.Metrics{SmartPassed: model.Ptr(true), CriticalWarning: model.Ptr[uint8](0), MediaErrors: model.Ptr[uint64](0),
		PowerOnHours: model.Ptr[uint64](1), TemperatureC: model.Ptr(30)}
	save("ok", m, 1)
	m.PowerOnHours, m.TemperatureC = model.Ptr[uint64](2), model.Ptr(45)
	save("ok", m, 1) // not an error counter
	m.SmartPassed = model.Ptr(false)
	save("ok", m, 2)
	m.CriticalWarning = model.Ptr[uint8](4)
	save("ok", m, 3)
	m.MediaErrors = model.Ptr[uint64](1)
	save("ok", m, 4)
	save("failed", model.Metrics{}, 5) // first failed report of the day
	save("failed", model.Metrics{}, 5)
	save("ok", m, 5) // compared with the last known values, not the failed read
	at = at.Add(24 * time.Hour)
	save("ok", m, 6)
	save("ok", m, 6)

	for i, set := range []func(*model.Metrics){
		func(m *model.Metrics) { m.ErrorLogEntries = model.Ptr[uint64](1) },
		func(m *model.Metrics) { m.ReallocatedSectors = model.Ptr[uint64](1) },
		func(m *model.Metrics) { m.ReportedUncorrect = model.Ptr[uint64](1) },
		func(m *model.Metrics) { m.PendingSectors = model.Ptr[uint64](1) },
		func(m *model.Metrics) { m.OfflineUncorrectable = model.Ptr[uint64](1) },
		func(m *model.Metrics) { m.CRCErrors = model.Ptr[uint64](1) },
	} {
		set(&m)
		save("ok", m, 7+i) // first appearance counts as a change
		save("ok", m, 7+i)
	}
}

func TestFutureSampleDoesNotHideAChangeFromRaw(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	save := func(at time.Time, media uint64) {
		t.Helper()
		must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: at, Status: "ok",
			Metrics: model.Metrics{MediaErrors: &media}}, nil, []byte("{}")))
	}
	save(t0, 0)
	save(t0.AddDate(5, 0, 0), 1)
	save(t0.Add(time.Minute), 1) // same as the sample saved before it
	if n := count(t, s, `SELECT count(*) FROM raw_readings`); n != 2 {
		t.Fatalf("raw rows = %d, want 2", n)
	}
}

func TestNoRawNoRow(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "failed"}, nil, nil))
	if n := count(t, s, `SELECT count(*) FROM raw_readings`); n != 0 {
		t.Fatalf("raw rows = %d", n)
	}
}

func TestSaveAssessment(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	must(t, s.SaveAssessment(id, t0, scoring.Assessment{Status: "unknown", Confidence: "low", RulesetVersion: "v"}))
	must(t, s.SaveAssessment(id, t0.Add(time.Hour), scoring.Assessment{Score: model.Ptr(0), Status: "critical",
		Confidence: "high", RulesetVersion: "v", Reasons: []scoring.Reason{{RuleID: "realloc", Penalty: 10}}}))
	if n := count(t, s, `SELECT count(*) FROM assessments WHERE score IS NULL AND status = 'unknown'`); n != 1 {
		t.Errorf("nil score rows = %d", n)
	}
	if n := count(t, s, `SELECT count(*) FROM assessments WHERE score = 0 AND reasons LIKE '%realloc%'`); n != 1 {
		t.Errorf("zero score rows = %d", n)
	}
}

func TestOneActiveAlertPerRule(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	a := alert.Alert{DeviceID: id, RuleID: "pending", Severity: alert.Warning, State: "open", OpenedAt: t0}
	must(t, s.SaveAlert(&a))
	if a.ID == 0 {
		t.Fatal("ID not set")
	}
	dup := a
	dup.ID = 0
	if err := s.SaveAlert(&dup); err == nil {
		t.Fatal("second active alert accepted")
	}
	if dup.ID != 0 {
		t.Fatalf("failed insert set ID %d", dup.ID)
	}
	a.State = "acknowledged"
	must(t, s.SaveAlert(&a))
	if err := s.SaveAlert(&dup); err == nil {
		t.Fatal("acknowledged alert does not block a second one")
	}
	a.State = "resolved"
	must(t, s.SaveAlert(&a))
	must(t, s.SaveAlert(&dup))
}

func TestAlertRoundTrip(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	want := alert.Alert{DeviceID: id, RuleID: "r", Severity: alert.Critical, State: "open", Message: "m",
		Value: 3, OKStreak: 2, OpenedAt: t0}
	must(t, s.SaveAlert(&want))
	got, err := s.ActiveAlerts(id)
	must(t, err)
	if !reflect.DeepEqual(got, []alert.Alert{want}) {
		t.Fatalf("got %+v", got)
	}
	want.State, want.LastNotifiedAt, want.ResolvedAt = "acknowledged", t0.Add(time.Hour), t0.Add(2*time.Hour)
	want.Value, want.OKStreak = 0, 0
	must(t, s.SaveAlert(&want))
	got, err = s.ActiveAlerts(id)
	must(t, err)
	if !reflect.DeepEqual(got, []alert.Alert{want}) {
		t.Fatalf("got %+v", got)
	}
	want.State = "resolved"
	must(t, s.SaveAlert(&want))
	got, err = s.ActiveAlerts(id)
	must(t, err)
	if len(got) != 0 {
		t.Fatalf("resolved alert still active: %+v", got)
	}

	missing := alert.Alert{ID: 999, DeviceID: id, RuleID: "x", Severity: alert.Info, State: "open", OpenedAt: t0}
	if err := s.SaveAlert(&missing); err == nil {
		t.Error("update of a missing alert accepted")
	}
}

func TestRecordDelivery(t *testing.T) {
	s := newStore(t)
	a := alert.Alert{DeviceID: device(t, s, "a"), RuleID: "r", Severity: alert.Info, State: "resolved", OpenedAt: t0}
	must(t, s.SaveAlert(&a))
	must(t, s.RecordDelivery(a.ID, "webhook", false, 1, t0))
	must(t, s.RecordDelivery(a.ID, "webhook", true, 2, t0.Add(time.Minute)))
	if n := count(t, s, `SELECT count(*) FROM deliveries WHERE alert_id = ? AND channel = 'webhook'`, a.ID); n != 2 {
		t.Fatalf("deliveries = %d", n)
	}
	if err := s.RecordDelivery(999, "webhook", true, 1, t0); err == nil {
		t.Error("delivery for a missing alert accepted")
	}
}

func TestPragmas(t *testing.T) {
	s := newStore(t)
	var mode string
	must(t, s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode))
	if mode != "wal" || count(t, s, `PRAGMA foreign_keys`) != 1 {
		t.Fatalf("journal_mode=%s foreign_keys=%d", mode, count(t, s, `PRAGMA foreign_keys`))
	}
}

func TestWALRefusalIsAnError(t *testing.T) {
	// An in-memory database stays in "memory" mode without reporting an error.
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer db.Close()
	if err := enableWAL(db); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("err = %v", err)
	}
}

func TestMigrationBacksUpBeforeUpgrade(t *testing.T) {
	// Spaces, quotes and URI metacharacters must reach SQLite unchanged.
	dir := filepath.Join(t.TempDir(), "06. it's a #1 100% dir")
	must(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "my sentinel's.db")

	v1 := migrations(t, nil)
	s, err := openWithMigrations(path, v1)
	must(t, err)
	id := device(t, s, "a")
	must(t, s.Close())
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not at the requested path: %v", err)
	}
	if got := backups(t, path); len(got) != 0 {
		t.Fatalf("new database was backed up: %v", got)
	}

	s, err = openWithMigrations(path, migrations(t, second))
	must(t, err)
	if n := count(t, s, `SELECT max(version) FROM schema_migrations`); n != 2 {
		t.Fatalf("version = %d", n)
	}
	must(t, s.Close())

	got := backups(t, path)
	if len(got) != 1 || !bytes.Contains([]byte(filepath.Base(got[0])), []byte(".bak-v1-")) {
		t.Fatalf("backups = %v", got)
	}
	old, err := openWithMigrations(got[0], v1)
	must(t, err)
	if n := count(t, old, `SELECT count(*) FROM devices WHERE id = ?`, id); n != 1 {
		t.Fatalf("device in backup = %d", n)
	}
	must(t, old.Close())

	// Opening an up to date database makes no further backup.
	s, err = openWithMigrations(path, migrations(t, second))
	must(t, err)
	must(t, s.Close())
	if got := backups(t, path); len(got) != 1 {
		t.Fatalf("backups after reopen = %v", got)
	}
}

func TestBackupNeverOverwrites(t *testing.T) {
	defer func() { now = time.Now }()
	now = func() time.Time { return t0 }

	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, migrations(t, nil))
	must(t, err)
	must(t, s.Close())

	taken := path + ".bak-v1-20260310T083015Z"
	must(t, os.WriteFile(taken, []byte("keep me"), 0o600))
	must(t, os.WriteFile(taken+"-2", nil, 0o600)) // SQLite would fill an empty file
	must(t, os.WriteFile(taken+"-3.partial", []byte("leftover"), 0o600))

	s, err = openWithMigrations(path, migrations(t, second))
	must(t, err)
	must(t, s.Close())

	for file, want := range map[string]string{taken: "keep me", taken + "-2": "", taken + "-3.partial": "leftover"} {
		got, err := os.ReadFile(file)
		must(t, err)
		if string(got) != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	if info, err := os.Stat(taken + "-4"); err != nil || info.Size() == 0 {
		t.Fatalf("no backup under the next free name: %v", err)
	}
	if _, err := os.Stat(taken + "-4.partial"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("successful backup left its partial name: %v", err)
	}
}

func TestFailedBackupLeavesOnlyAPartialFile(t *testing.T) {
	defer func(real func(*sql.DB, string) error) { now, vacuumInto = time.Now, real }(vacuumInto)
	now = func() time.Time { return t0 }

	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, migrations(t, nil))
	must(t, err)
	must(t, s.Close())

	full := errors.New("disk full")
	vacuumInto = func(_ *sql.DB, target string) error {
		must(t, os.WriteFile(target, []byte("half"), 0o600))
		return full
	}
	final := path + ".bak-v1-20260310T083015Z"
	s, err = openWithMigrations(path, migrations(t, second))
	if err == nil {
		s.Close()
		t.Fatal("migrated without a backup")
	}
	if !errors.Is(err, full) || !strings.Contains(err.Error(), final+".partial") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(final); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("partial backup carries the final name: %v", err)
	}
	if got, err := os.ReadFile(final + ".partial"); err != nil || string(got) != "half" {
		t.Errorf("partial = %q, %v", got, err)
	}
	s, err = openWithMigrations(path, migrations(t, nil))
	must(t, err) // still at version 1
	must(t, s.Close())
}

func TestFailedMigrationLeavesDatabaseUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, migrations(t, nil))
	must(t, err)
	device(t, s, "a")
	must(t, s.Close())

	bad := map[string]string{"0002_bad.sql": `
		CREATE TABLE half (x);
		UPDATE devices SET model = 'changed';
		INSERT INTO nowhere VALUES (1);`}
	if s, err := openWithMigrations(path, migrations(t, bad)); err == nil {
		s.Close()
		t.Fatal("bad migration accepted")
	}
	s, err = openWithMigrations(path, migrations(t, nil))
	must(t, err)
	defer s.Close()
	if n := count(t, s, `SELECT count(*) FROM sqlite_master WHERE name = 'half'`); n != 0 {
		t.Error("table from the failed migration exists")
	}
	if n := count(t, s, `SELECT count(*) FROM devices WHERE model = 'M'`); n != 1 {
		t.Error("data changed by the failed migration")
	}
}

func TestNewerSchemaRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, migrations(t, second))
	must(t, err)
	must(t, s.Close())
	before, err := os.ReadFile(path)
	must(t, err)

	if s, err := openWithMigrations(path, migrations(t, nil)); err == nil {
		s.Close()
		t.Fatal("newer schema accepted")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(before, after) || len(backups(t, path)) != 0 {
		t.Fatal("rejected database was touched")
	}
}

func TestMigrationNumbering(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"gap":       {"0003_x.sql": "SELECT 1;"},
		"duplicate": {"0001_again.sql": "SELECT 1;"},
		"bad name":  {"x.sql": "SELECT 1;"},
	} {
		s, err := openWithMigrations(filepath.Join(t.TempDir(), "s.db"), migrations(t, files))
		if err == nil {
			s.Close()
			t.Errorf("%s accepted", name)
		}
	}
}

func TestNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	junk := bytes.Repeat([]byte("not a database "), 100)
	must(t, os.WriteFile(path, junk, 0o600))
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("junk accepted")
	}
	got, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(got, junk) {
		t.Fatal("junk file was modified")
	}
}

func TestDevicesListsKeysMostRecentFirst(t *testing.T) {
	s := newStore(t)
	if got, err := s.Devices(); err != nil || len(got) != 0 {
		t.Fatalf("empty store: %v, %v", got, err)
	}
	a := device(t, s, "a")
	b, _, err := s.UpsertDevice("b", model.Device{Model: "M", Serial: "b", RatingTBWBytes: model.Ptr[uint64](7)})
	must(t, err)
	device(t, s, "a")

	got, err := s.Devices()
	must(t, err)
	if len(got) != 2 || got[0].Key != "a" || got[0].ID != a || got[1].Key != "b" || got[1].ID != b {
		t.Fatalf("got %+v", got)
	}
	if got[0].RatingTBWBytes != nil || got[1].RatingTBWBytes == nil || *got[1].RatingTBWBytes != 7 || got[1].Kind != "unknown" {
		t.Fatalf("fields not read back: %+v", got)
	}
}

func TestPrefailMigrationKeepsOldSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, schema(t, "0001_init.sql", "0002_outbox.sql"))
	must(t, err)
	id := device(t, s, "a")
	_, err = s.db.Exec(`INSERT INTO snapshots (device_id, taken_at, status, firmware, prefail_below_threshold)
		VALUES (?, ?, 'ok', 'F', 1)`, id, formatTime(t0))
	must(t, err)
	must(t, s.Close())

	got, err := openAt(t, path).History(id, time.Time{})
	must(t, err)
	want := []model.Snapshot{{DeviceID: id, Firmware: "F", TakenAt: t0, Status: "ok",
		Metrics: model.Metrics{PrefailBelowThreshold: model.Ptr(true)}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A service opens the database again in every cycle while that fails.
func TestRepeatedFailuresLeaveOneBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, migrations(t, nil))
	must(t, err)
	must(t, s.Close())
	attempt := func(sql string) {
		t.Helper()
		if s, err := openWithMigrations(path, migrations(t, map[string]string{"0002_x.sql": sql})); err == nil {
			s.Close()
			t.Fatal("opened")
		}
	}

	real := vacuumInto
	defer func() { vacuumInto = real }()
	vacuumInto = func(_ *sql.DB, target string) error {
		must(t, os.WriteFile(target, []byte("half"), 0o600))
		return errors.New("damaged")
	}
	for range 3 {
		attempt("SELECT 1;")
	}
	if got := backups(t, path); len(got) != 1 {
		t.Errorf("unfinished copies: %v", got)
	}
	vacuumInto = real
	for range 3 {
		attempt("INSERT INTO nowhere VALUES (1);")
	}
	if got := backups(t, path); len(got) != 1 || strings.HasSuffix(got[0], partialSuffix) {
		t.Errorf("backups: %v", got)
	}
	// Without its copy the database is copied again.
	must(t, os.Remove(backups(t, path)[0]))
	attempt("INSERT INTO nowhere VALUES (1);")
	if got := backups(t, path); len(got) != 1 {
		t.Errorf("backups: %v", got)
	}
}
