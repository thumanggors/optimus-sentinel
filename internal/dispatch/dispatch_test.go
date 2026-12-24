package dispatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/store"
)

var t0 = time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)

var errDown = errors.New("webhook down")

type env struct {
	t      *testing.T
	d      *Dispatcher
	path   string
	now    time.Time
	device string

	sent      []string // rules
	devices   []model.Device
	attempts  int   // reported by the notifier
	err       error // of the notifier
	senderErr error
	onSend    func()
}

func (e *env) Send(_ context.Context, a alert.Alert, d model.Device) (int, error) {
	e.sent = append(e.sent, a.RuleID)
	e.devices = append(e.devices, d)
	if e.onSend != nil {
		e.onSend()
	}
	return e.attempts, e.err
}

func newEnv(t *testing.T) *env {
	e := &env{t: t, path: filepath.Join(t.TempDir(), "s.db"), now: t0, attempts: 1}
	e.open()
	t.Cleanup(func() { e.d.Store.Close() })
	id, _, err := e.d.Store.UpsertDevice("k", model.Device{Model: "M", Serial: "SERIAL", Path: "/dev/sda", Kind: "HDD", Protocol: "ATA"})
	e.must(err)
	e.device = id
	return e
}

// open starts a new dispatcher on the database, as a restart does.
func (e *env) open() {
	e.t.Helper()
	s, err := store.Open(e.path)
	e.must(err)
	e.d = &Dispatcher{Store: s, Now: func() time.Time { return e.now },
		Sender: func() (app.Notifier, error) {
			if e.senderErr != nil {
				return nil, e.senderErr
			}
			return e, nil
		}}
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) add(rule string, severity alert.Severity, channels ...string) {
	e.t.Helper()
	a := alert.Alert{DeviceID: e.device, RuleID: rule, Severity: severity, State: "open", Message: "m", OpenedAt: e.now}
	e.must(e.d.Store.SaveAlertAndQueue(&a, channels, e.now))
}

func (e *env) once(wantErr bool) error {
	e.t.Helper()
	err := e.d.Once(context.Background())
	if (err != nil) != wantErr {
		e.t.Fatalf("err = %v", err)
	}
	return err
}

func (e *env) db(f func(*sql.DB) error) {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.path)
	e.must(err)
	defer db.Close()
	e.must(f(db))
}

func (e *env) exec(statement string) {
	e.t.Helper()
	e.db(func(db *sql.DB) error { _, err := db.Exec(statement); return err })
}

// row describes the only outbox entry of a rule.
func (e *env) row(rule string) string {
	e.t.Helper()
	var out string
	e.db(func(db *sql.DB) error {
		var attempts int
		var due string
		var ok sql.NullBool
		var done sql.NullString
		err := db.QueryRow(`SELECT attempts, due_at, ok, done_at FROM outbox WHERE rule_id = ?`, rule).Scan(&attempts, &due, &ok, &done)
		at, _ := time.Parse(time.RFC3339Nano, due)
		switch {
		case !done.Valid:
			out = fmt.Sprintf("%d, due %v", attempts, at.Sub(e.now))
		case ok.Bool:
			out = fmt.Sprintf("%d, sent", attempts)
		default:
			out = fmt.Sprintf("%d, given up", attempts)
		}
		return err
	})
	return out
}

func (e *env) wantRow(rule, want string) {
	e.t.Helper()
	if got := e.row(rule); got != want {
		e.t.Errorf("%s: %s, want %s", rule, got, want)
	}
}

func (e *env) wantSent(want ...string) {
	e.t.Helper()
	if !slices.Equal(e.sent, want) {
		e.t.Errorf("sent %v, want %v", e.sent, want)
	}
	e.sent = nil
}

func TestSendsAllDueOnce(t *testing.T) {
	e := newEnv(t)
	e.add("w1", alert.Warning, "webhook", "desktop")
	e.add("c1", alert.Critical, "webhook")
	e.add("d1", alert.Critical, "desktop")
	e.once(false)
	e.wantSent("c1", "w1")
	if d := e.devices[0]; d.ID != e.device || d.Serial != "SERIAL" {
		t.Errorf("device = %+v", d)
	}
	e.wantRow("c1", "1, sent")
	// The desktop channel is not touched.
	e.wantRow("d1", "0, due 0s")
	e.once(false)
	e.wantSent()
	e.db(func(db *sql.DB) error {
		var n int
		err := db.QueryRow(`SELECT count(*) FROM deliveries WHERE channel = 'webhook' AND ok = 1 AND attempt = 1`).Scan(&n)
		if n != 2 {
			t.Errorf("%d deliveries recorded", n)
		}
		return err
	})
}

func TestRetrySchedule(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.err = errDown
	for i, wait := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour,
		6 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
		if err := e.once(true); !errors.Is(err, errDown) || strings.Contains(err.Error(), "SERIAL") {
			t.Errorf("err = %v", err)
		}
		e.wantSent("c1")
		e.wantRow("c1", fmt.Sprintf("%d, due %v", i+1, wait))
		e.now = e.now.Add(wait - time.Second)
		e.once(false)
		e.wantSent()
		e.now = e.now.Add(time.Second)
	}
	e.err = nil
	e.once(false)
	e.wantRow("c1", "8, sent")
}

// A send takes time, and the wait starts after it. The row must not look like
// one from a clock that was set back.
func TestSlowSendIsTriedOncePerRun(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.exec(`UPDATE outbox SET attempts = 10`)
	e.err = errDown
	e.onSend = func() { e.now = e.now.Add(10 * time.Second) }
	e.once(true)
	e.wantSent("c1")
	e.wantRow("c1", "11, due 6h0m0s")
	e.once(false)
	e.wantSent()
}

func TestClockSetBack(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.now = t0.Add(-7 * time.Hour)
	e.once(false)
	e.wantSent("c1")
}

func TestPermanentFailureGivesUp(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.add("w1", alert.Warning, "webhook")
	e.err = fmt.Errorf("status 400: %w", alert.ErrPermanent)
	e.once(true)
	e.wantSent("c1", "w1")
	e.wantRow("c1", "1, given up")
	e.wantRow("w1", "1, given up")
	e.once(false)
	e.wantSent()
}

func TestMissingWebhookKeepsTheQueue(t *testing.T) {
	e := newEnv(t)
	e.senderErr = errors.New("webhook belum diisi")
	e.once(false) // nothing to send, nothing to report
	e.add("c1", alert.Critical, "webhook")
	if err := e.once(true); !errors.Is(err, e.senderErr) {
		t.Errorf("err = %v", err)
	}
	e.wantRow("c1", "0, due 0s")

	// A webhook that cannot make a request has the same problem.
	e.senderErr = nil
	sender := e.d.Sender
	for _, w := range []alert.Webhook{{Secret: []byte("x")}, {URL: "https://example.com"}} {
		e.d.Sender = func() (app.Notifier, error) { return w, nil }
		e.once(true)
		e.wantRow("c1", "0, due 0s")
	}
	e.d.Sender = func() (app.Notifier, error) { return nil, nil }
	e.once(true)
	e.wantRow("c1", "0, due 0s")

	// It goes out as soon as there is a webhook.
	e.d.Sender = sender
	e.now = e.now.Add(6 * 24 * time.Hour)
	e.once(false)
	e.wantSent("c1")
	e.wantRow("c1", "1, sent")
}

func TestExpiry(t *testing.T) {
	const day = 24 * time.Hour
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.err = errDown
	e.now = t0.Add(7 * day)
	e.once(true)
	e.wantRow("c1", "1, due 1m0s")
	e.now = t0.Add(8 * day)
	e.once(true)
	e.wantSent("c1", "c1")
	e.wantRow("c1", "2, given up")
	e.once(false)

	// An old row still gets its attempt.
	e.add("c2", alert.Critical, "webhook")
	e.now, e.err = e.now.Add(8*day), nil
	e.once(false)
	e.wantRow("c2", "1, sent")

	// Without a webhook there is nothing to attempt.
	e.add("c3", alert.Critical, "webhook")
	e.now, e.senderErr = e.now.Add(8*day), errors.New("webhook belum diisi")
	e.once(true)
	e.wantRow("c3", "0, given up")
}

func TestRestartKeepsTheQueue(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.add("w1", alert.Warning, "webhook")
	// The service stops during the first request.
	ctx, cancel := context.WithCancel(context.Background())
	e.onSend, e.err = cancel, context.Canceled
	if err := e.d.Once(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	e.wantSent("c1")
	e.wantRow("c1", "0, due 0s")
	e.wantRow("w1", "0, due 0s")

	e.must(e.d.Store.Close())
	e.open()
	e.onSend, e.err = nil, errDown
	e.once(true)
	e.must(e.d.Store.Close())
	e.open()
	e.wantRow("c1", "1, due 1m0s")
	e.sent, e.err = nil, nil
	e.now = e.now.Add(time.Minute)
	e.once(false)
	e.wantSent("c1", "w1")
}

// A request that succeeded during the shutdown is not sent again.
func TestSentDuringShutdownIsFinished(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	ctx, cancel := context.WithCancel(context.Background())
	e.onSend = cancel
	e.d.Once(ctx)
	e.wantRow("c1", "1, sent")
}

func TestUnwritableQueueDoesNotFlood(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.exec(`CREATE TRIGGER q BEFORE UPDATE ON outbox BEGIN SELECT RAISE(ABORT, 'disk'); END`)
	e.err = errDown
	for range 5 {
		e.once(true)
	}
	e.wantSent("c1")
	// The retry comes at its time although it could not be stored.
	e.now = e.now.Add(time.Minute)
	e.err = nil
	for range 5 {
		e.once(true)
		e.now = e.now.Add(time.Hour)
	}
	e.wantSent("c1")
	e.exec(`DROP TRIGGER q`)
	e.once(false)
	e.wantSent()
	e.wantRow("c1", "2, sent")
}

func TestUnreadableDeviceIsStillSent(t *testing.T) {
	e := newEnv(t)
	e.add("c1", alert.Critical, "webhook")
	e.exec(`UPDATE devices SET capacity_bytes = 'broken'`)
	e.once(true)
	e.wantSent("c1")
	e.wantRow("c1", "1, sent")
	if e.devices[0].ID != e.device {
		t.Errorf("device = %+v", e.devices[0])
	}
}

func TestWithRealWebhook(t *testing.T) {
	e := newEnv(t)
	status := http.StatusServiceUnavailable
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	e.d.Sender = func() (app.Notifier, error) {
		return alert.Webhook{URL: srv.URL + "/token-marker", Secret: []byte("secret-marker"), SingleAttempt: true}, nil
	}
	e.add("c1", alert.Critical, "webhook")
	err := e.once(true)
	e.wantRow("c1", "1, due 1m0s")
	e.now = e.now.Add(time.Minute)
	status = http.StatusBadRequest
	err = errors.Join(err, e.once(true))
	e.wantRow("c1", "2, given up")
	if hits != 2 {
		t.Errorf("%d requests", hits)
	}
	for _, leak := range []string{"marker", "://", "SERIAL"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks %q: %v", leak, err)
		}
	}
}

// A refused token or a disabled endpoint can be repaired within the 7 days.
func TestRepairedWebhookGetsTheAlert(t *testing.T) {
	e := newEnv(t)
	status := http.StatusUnauthorized
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	e.d.Sender = func() (app.Notifier, error) {
		return alert.Webhook{URL: srv.URL, Secret: []byte("x"), SingleAttempt: true}, nil
	}
	e.add("w1", alert.Warning, "webhook")
	e.once(true)
	e.wantRow("w1", "1, due 1m0s")
	e.now = e.now.Add(time.Minute)
	status = http.StatusOK
	e.once(false)
	e.wantRow("w1", "2, sent")
}

func TestDueNow(t *testing.T) {
	e := newEnv(t)
	e.add("sent", alert.Warning, "webhook")
	e.once(false)
	e.add("late", alert.Warning, "webhook")
	e.add("held", alert.Warning, "webhook")
	e.err = errDown
	e.exec(`CREATE TRIGGER x BEFORE UPDATE ON outbox WHEN old.rule_id = 'held' BEGIN SELECT RAISE(ABORT, 'disk'); END`)
	e.once(true)
	e.exec(`DROP TRIGGER x`)
	if got := e.row("late"); got != "1, due 1m0s" {
		t.Fatalf("late: %s", got)
	}

	// The webhook was repaired.
	e.sent, e.err = nil, nil
	e.must(e.d.DueNow())
	e.once(false)
	if !slices.Equal(e.sent, []string{"late", "held"}) {
		t.Errorf("sent %v", e.sent)
	}
	for _, rule := range []string{"late", "held"} {
		if got := e.row(rule); got != "2, sent" {
			t.Errorf("%s: %s", rule, got)
		}
	}
}
