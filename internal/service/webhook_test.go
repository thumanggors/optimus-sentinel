package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/store"
)

const hookSecret = "0123456789abcdef-secret"

// hook is a webhook that checks the signatures and keeps what it accepted.
type hook struct {
	*httptest.Server
	tries, unsigned atomic.Int32
	fail            atomic.Bool

	mu  sync.Mutex
	got []string
}

func newHook(t *testing.T) *hook {
	h := &hook{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.tries.Add(1)
		m := hmac.New(sha256.New, []byte(hookSecret))
		m.Write(body)
		if r.Header.Get("X-Sentinel-Signature") != "sha256="+hex.EncodeToString(m.Sum(nil)) {
			h.unsigned.Add(1)
		}
		if h.fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.got = append(h.got, string(body))
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hook) received() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.got...)
}

func execDB(t *testing.T, dir, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, dbName))+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	_, err = db.Exec(query, args...)
	must(t, err)
}

func (r *running) useHook(h *hook) {
	r.t.Helper()
	r.call("PUT", "/api/settings", fmt.Sprintf(`{"webhook_url": %q, "webhook_secret": %q}`, h.URL, hookSecret))
}

func TestAlertsFromBeforeTheWebhookAreSentOnce(t *testing.T) {
	h, s := newHook(t), newSetup(t)
	s.minute = 5 * time.Millisecond
	saveConfig(t, s.DataDir, func(c *config.Config) { c.IntervalMinutes = 1 })
	r := start(t, s)
	r.wait("alert", func() bool { return r.noted() == 1 })
	r.useHook(h)
	n := r.fake.scans.Load()
	r.wait("20 cycles", func() bool { return r.fake.scans.Load() > n+20 })
	open := len(r.call("GET", "/api/alerts?state=open", "")["alerts"].([]any))
	r.wait("delivery", func() bool { return len(h.received()) >= open })
	time.Sleep(50 * time.Millisecond)
	if got := h.received(); open == 0 || len(got) != open || h.unsigned.Load() != 0 {
		t.Errorf("%d open alerts, %d unsigned, sent %v", open, h.unsigned.Load(), got)
	}
}

func TestNewWebhookGetsWaitingAlertsAtOnce(t *testing.T) {
	bad, good, s := newHook(t), newHook(t), newSetup(t)
	bad.fail.Store(true)
	saveConfig(t, s.DataDir, setWebhook(t, bad.URL, hookSecret))
	r := start(t, s)
	// All of them were tried and wait for at least a minute.
	r.wait("attempts", func() bool { return len(waiting(t, s.DataDir)) == 0 && bad.tries.Load() >= 3 })
	total := int(bad.tries.Load())
	execDB(t, s.DataDir, `UPDATE outbox SET attempts = 5, due_at = ? WHERE channel = 'webhook'`,
		time.Now().Add(5*time.Hour).UTC().Format("2006-01-02T15:04:05.000000000Z"))

	r.call("PUT", "/api/settings", `{"interval_minutes": 20}`)
	time.Sleep(50 * time.Millisecond)
	if n := int(bad.tries.Load()); n != total {
		t.Errorf("%d more attempts after a change of the interval", n-total)
	}
	r.useHook(good)
	r.wait("delivery", func() bool { return len(good.received()) >= total })
	r.stop()
	if n := len(good.received()); n != total || int(bad.tries.Load()) != total {
		t.Errorf("sent %d, want %d", n, total)
	}
}

func TestUnwritableDatabaseDoesNotFloodTheWebhook(t *testing.T) {
	h, s := newHook(t), newSetup(t)
	s.minute = 5 * time.Millisecond
	saveConfig(t, s.DataDir, setWebhook(t, h.URL, hookSecret))
	saveConfig(t, s.DataDir, func(c *config.Config) { c.IntervalMinutes = 1 })
	db, err := store.Open(filepath.Join(s.DataDir, dbName))
	must(t, err)
	must(t, db.Close())
	for _, table := range []string{"alerts", "snapshots", "devices", "outbox", "assessments"} {
		execDB(t, s.DataDir, "CREATE TRIGGER z_"+table+" BEFORE INSERT ON "+table+
			" BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	}
	r := start(t, s)
	r.wait("30 cycles", func() bool { return r.fake.scans.Load() > 30 })
	r.stop()
	if got := h.received(); len(got) != 3 { // one per critical rule
		t.Errorf("%d cycles sent %d: %v", r.fake.scans.Load(), len(got), got)
	}
}
