package store

import (
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
)

// schema returns the embedded migrations named.
func schema(t *testing.T, names ...string) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range names {
		body, err := fs.ReadFile(embedded, "migrations/"+name)
		must(t, err)
		m[name] = &fstest.MapFile{Data: body}
	}
	return m
}

func queuedAlert(device, rule string, severity alert.Severity) alert.Alert {
	return alert.Alert{DeviceID: device, RuleID: rule, Severity: severity, State: "open",
		Message: rule + " message", OpenedAt: t0}
}

func due(t *testing.T, s *Store, channel string, at time.Time) []Queued {
	t.Helper()
	q, err := s.Due(channel, at, 100)
	must(t, err)
	return q
}

func rules(q []Queued) string {
	var out []string
	for _, e := range q {
		out = append(out, e.Alert.RuleID)
	}
	return strings.Join(out, ",")
}

func TestOutboxMigrationKeepsRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, schema(t, "0001_init.sql"))
	must(t, err)
	id := device(t, s, "a")
	// Not SaveSnapshot, which needs the columns of later migrations.
	_, err = s.db.Exec(`INSERT INTO snapshots (device_id, taken_at, status, firmware) VALUES (?, ?, 'ok', '')`, id, formatTime(t0))
	must(t, err)
	a := queuedAlert(id, "pending", alert.Warning)
	must(t, s.SaveAlert(&a))
	must(t, s.Close())

	s, err = openWithMigrations(path, schema(t, "0001_init.sql", "0002_outbox.sql"))
	must(t, err)
	defer s.Close()
	if n := count(t, s, `SELECT max(version) FROM schema_migrations`); n != 2 {
		t.Fatalf("version = %d", n)
	}
	for _, table := range []string{"devices", "snapshots", "alerts"} {
		if n := count(t, s, `SELECT count(*) FROM `+table); n != 1 {
			t.Errorf("%s rows = %d", table, n)
		}
	}
	got, err := s.ActiveAlerts(id)
	must(t, err)
	if !reflect.DeepEqual(got, []alert.Alert{a}) {
		t.Errorf("alerts = %+v", got)
	}
	if got := backups(t, path); len(got) != 1 || !strings.Contains(filepath.Base(got[0]), ".bak-v1-") {
		t.Errorf("backups = %v", got)
	}
}

func TestSaveAlertAndQueue(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	a := queuedAlert(id, "pending", alert.Warning)
	must(t, s.SaveAlertAndQueue(&a, []string{"webhook", "desktop"}, t0))
	if a.ID == 0 {
		t.Fatal("ID not set")
	}
	for _, channel := range []string{"webhook", "desktop"} {
		got := due(t, s, channel, t0)
		if len(got) != 1 || got[0].ID == 0 {
			t.Fatalf("%s: due = %+v", channel, got)
		}
		want := Queued{ID: got[0].ID, Alert: a, DeviceID: id, CreatedAt: t0, DueAt: t0}
		if !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s: got %+v, want %+v", channel, got[0], want)
		}
	}

	// The queued message is the one in force when it was queued.
	a.Message, a.Severity = "worse", alert.Critical
	must(t, s.SaveAlert(&a))
	if got := due(t, s, "webhook", t0)[0].Alert; got.Message != "pending message" || got.Severity != alert.Warning {
		t.Errorf("queued alert changed: %+v", got)
	}
	// An existing alert is updated, not inserted again.
	must(t, s.SaveAlertAndQueue(&a, []string{"webhook"}, t0.Add(time.Minute)))
	if n := count(t, s, `SELECT count(*) FROM alerts`); n != 1 {
		t.Errorf("alerts = %d", n)
	}
	if got := due(t, s, "webhook", t0.Add(time.Minute)); len(got) != 2 || got[0].Alert.Message != "worse" {
		t.Errorf("due = %+v", got)
	}
}

func TestFailedQueueSavesNothing(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	a := queuedAlert(id, "pending", alert.Warning)
	for _, channels := range [][]string{{""}, {"webhook", ""}, {"email"}} {
		if err := s.SaveAlertAndQueue(&a, channels, t0); err == nil {
			t.Fatalf("channels %q accepted", channels)
		}
		if a.ID != 0 {
			t.Fatalf("channels %q: failed insert set ID %d", channels, a.ID)
		}
		if n := count(t, s, `SELECT (SELECT count(*) FROM alerts) + (SELECT count(*) FROM outbox)`); n != 0 {
			t.Fatalf("channels %q: %d rows left", channels, n)
		}
	}

	must(t, s.SaveAlert(&a))
	changed := a
	changed.Message = "changed"
	if err := s.SaveAlertAndQueue(&changed, []string{""}, t0); err == nil {
		t.Fatal("update with a bad channel accepted")
	}
	got, err := s.ActiveAlerts(id)
	must(t, err)
	if len(got) != 1 || got[0].Message != a.Message {
		t.Errorf("update not rolled back: %+v", got)
	}
}

func TestDueOrderTimeAndFinish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s := openAt(t, path)
	id := device(t, s, "a")
	for _, a := range []alert.Alert{
		queuedAlert(id, "w1", alert.Warning),
		queuedAlert(id, "c1", alert.Critical),
		queuedAlert(id, "w2", alert.Warning),
		queuedAlert(id, "c2", alert.Critical),
	} {
		must(t, s.SaveAlertAndQueue(&a, []string{"webhook"}, t0))
	}
	got := due(t, s, "webhook", t0)
	if rules(got) != "c1,c2,w1,w2" {
		t.Fatalf("order = %s", rules(got))
	}
	first, err := s.Due("webhook", t0, 1)
	must(t, err)
	if rules(first) != "c1" {
		t.Errorf("limit 1 = %s", rules(first))
	}
	if n := len(due(t, s, "webhook", t0.Add(-time.Nanosecond))); n != 0 {
		t.Errorf("due before queued = %d", n)
	}
	if n := len(due(t, s, "desktop", t0)); n != 0 {
		t.Errorf("other channel = %d", n)
	}

	c1, c2 := got[0].ID, got[1].ID
	later := t0.Add(time.Hour)
	must(t, s.Reschedule(c1, 1, later))
	must(t, s.Finish(c2, 2, true, t0))
	if got := due(t, s, "webhook", later.Add(-time.Second)); rules(got) != "w1,w2" {
		t.Fatalf("before due_at = %s", rules(got))
	}

	// The queue survives a restart.
	must(t, s.Close())
	s = openAt(t, path)
	got = due(t, s, "webhook", later)
	if rules(got) != "c1,w1,w2" {
		t.Fatalf("after reopen = %s", rules(got))
	}
	if got[0].Attempts != 1 || !got[0].DueAt.Equal(later) || !got[0].CreatedAt.Equal(t0) {
		t.Errorf("rescheduled = %+v", got[0])
	}
	must(t, s.Finish(c1, 3, false, later))
	if got := due(t, s, "webhook", later); rules(got) != "w1,w2" {
		t.Errorf("after failed finish = %s", rules(got))
	}
	// Finished rows stay.
	if n := count(t, s, `SELECT count(*) FROM outbox WHERE done_at IS NOT NULL
		AND ((id = ? AND ok = 1 AND attempts = 2) OR (id = ? AND ok = 0 AND attempts = 3))`, c2, c1); n != 2 {
		t.Errorf("finished rows = %d", n)
	}

	if err := s.Reschedule(999, 1, later); err == nil {
		t.Error("reschedule of a missing row accepted")
	}
	if err := s.Finish(999, 1, true, later); err == nil {
		t.Error("finish of a missing row accepted")
	}
}

func TestAfterListsAChannelByID(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	for _, a := range []alert.Alert{
		queuedAlert(id, "w1", alert.Warning),
		queuedAlert(id, "c1", alert.Critical),
		queuedAlert(id, "w2", alert.Warning),
	} {
		must(t, s.SaveAlertAndQueue(&a, []string{"desktop", "webhook"}, t0))
	}
	all, err := s.After("desktop", 0, 100)
	must(t, err)
	if rules(all) != "w1,c1,w2" {
		t.Fatalf("after 0 = %s", rules(all))
	}
	// A finished row is still a notification.
	must(t, s.Finish(all[1].ID, 1, true, t0))
	got, err := s.After("desktop", all[0].ID, 100)
	must(t, err)
	if rules(got) != "c1,w2" {
		t.Errorf("after first = %s", rules(got))
	}
	got, err = s.After("desktop", 0, 2)
	must(t, err)
	if rules(got) != "w1,c1" {
		t.Errorf("limit 2 = %s", rules(got))
	}
}

func TestDeviceByID(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	got, ok, err := s.Device(id)
	must(t, err)
	want := model.Device{ID: id, Model: "M", Serial: "a", Path: "/dev/a", Protocol: "NVMe", Kind: "SSD"}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, ok)
	}
	got, ok, err = s.Device("missing")
	must(t, err)
	if ok || !reflect.DeepEqual(got, model.Device{}) {
		t.Errorf("missing = %+v, %v", got, ok)
	}
}

// After the clock was set back, a row must not wait until the old time returns.
func TestDueFarInTheFuture(t *testing.T) {
	s := newStore(t)
	a := queuedAlert(device(t, s, "a"), "c1", alert.Critical)
	must(t, s.SaveAlertAndQueue(&a, []string{"webhook"}, t0))
	for ahead, want := range map[time.Duration]int{
		0: 1, time.Second: 0, 6 * time.Hour: 0, 6*time.Hour + time.Nanosecond: 1, 1000 * time.Hour: 1,
	} {
		if got := len(due(t, s, "webhook", t0.Add(-ahead))); got != want {
			t.Errorf("due %v ahead: %d rows, want %d", ahead, got, want)
		}
	}
	all, err := s.Due("webhook", t0, -1)
	must(t, err)
	if len(all) != 1 {
		t.Errorf("no limit: %d rows", len(all))
	}
}

func TestFinishedEntryStaysFinished(t *testing.T) {
	s := newStore(t)
	a := queuedAlert(device(t, s, "a"), "c1", alert.Critical)
	must(t, s.SaveAlertAndQueue(&a, []string{"webhook"}, t0))
	id := due(t, s, "webhook", t0)[0].ID
	must(t, s.Finish(id, 1, true, t0))
	if err := s.Reschedule(id, 2, t0); err == nil {
		t.Error("finished entry rescheduled")
	}
	if err := s.Finish(id, 2, false, t0); err == nil {
		t.Error("finished entry finished again")
	}
	if n := count(t, s, `SELECT count(*) FROM outbox WHERE attempts = 1 AND ok = 1`); n != 1 {
		t.Error("finished entry changed")
	}
}

func TestPendingWebhookEntryIsRefreshed(t *testing.T) {
	const day = 24 * time.Hour
	s := newStore(t)
	a := queuedAlert(device(t, s, "a"), "c1", alert.Critical)
	now := t0
	queue := func(webhook, desktop int) {
		t.Helper()
		must(t, s.SaveAlertAndQueue(&a, []string{"webhook", "desktop"}, now))
		for channel, want := range map[string]int{"webhook": webhook, "desktop": desktop} {
			got, err := s.After(channel, 0, 100)
			must(t, err)
			if len(got) != want {
				t.Fatalf("%s: %d rows, want %d", channel, len(got), want)
			}
		}
	}
	queue(1, 1)
	id := due(t, s, "webhook", now)[0].ID
	retry := t0.Add(3*day + time.Hour)
	must(t, s.Reschedule(id, 9, retry))
	for i := range 3 {
		now = now.Add(day)
		queue(1, i+2)
	}
	// Only its age starts again, not the retry schedule.
	got := due(t, s, "webhook", retry)
	if len(got) != 1 || got[0].ID != id || got[0].Attempts != 9 || !got[0].DueAt.Equal(retry) || !got[0].CreatedAt.Equal(now) {
		t.Fatalf("due = %+v", got)
	}

	must(t, s.Finish(id, 10, true, now))
	queue(2, 5)
	a.Message = "worse"
	queue(3, 6)
	a.Severity = alert.Warning
	queue(4, 7)
	a.State = "resolved"
	queue(5, 8)
	other := queuedAlert(a.DeviceID, "c2", alert.Critical)
	other.Message, other.Severity = a.Message, a.Severity
	other.State = a.State
	a = other // another alert with the same text
	queue(6, 9)
}

func TestQueueUnsent(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	for _, a := range []alert.Alert{
		{RuleID: "critical", Severity: alert.Critical, State: "open"},
		{RuleID: "warning", Severity: alert.Warning, State: "open"},
		{RuleID: "info", Severity: alert.Info, State: "open"},
		{RuleID: "seen", Severity: alert.Critical, State: "acknowledged"},
		{RuleID: "over", Severity: alert.Critical, State: "resolved"},
	} {
		a.DeviceID, a.Message, a.OpenedAt = id, "m", t0
		must(t, s.SaveAlert(&a))
	}
	for range 3 {
		must(t, s.QueueUnsent(t0))
		q := due(t, s, "webhook", t0)
		if len(q) != 2 || q[0].Alert.RuleID != "critical" || q[1].Alert.RuleID != "warning" ||
			q[0].DeviceID != id || q[0].Alert.Message != "m" || !q[0].Alert.OpenedAt.Equal(t0) || !q[0].CreatedAt.Equal(t0) {
			t.Fatalf("queued %+v", q)
		}
	}
	must(t, s.Finish(due(t, s, "webhook", t0)[0].ID, 1, true, t0))
	must(t, s.QueueUnsent(t0))
	if q := due(t, s, "webhook", t0); len(q) != 1 {
		t.Errorf("queued again after sending: %+v", q)
	}
}

func TestLatestQueued(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	latest := func() int64 {
		t.Helper()
		n, err := s.LatestQueued("desktop")
		must(t, err)
		return n
	}
	if n := latest(); n != 0 {
		t.Errorf("empty queue = %d", n)
	}
	for _, rule := range []string{"r1", "r2", "r3"} {
		a := queuedAlert(id, rule, alert.Warning)
		must(t, s.SaveAlertAndQueue(&a, []string{"desktop"}, t0))
	}
	other := queuedAlert(id, "w", alert.Warning)
	must(t, s.SaveAlertAndQueue(&other, []string{"webhook"}, t0))
	if n := latest(); n != 3 {
		t.Errorf("latest = %d", n)
	}
	// A finished row still counts.
	must(t, s.Finish(3, 1, true, t0))
	if n := latest(); n != 3 {
		t.Errorf("after finish = %d", n)
	}
}
