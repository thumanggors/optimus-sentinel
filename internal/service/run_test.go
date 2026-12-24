package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

// syncBuffer is a log that can be read while the service writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fake is a collector of drives that all report a failed SMART status.
type fake struct {
	scans  atomic.Int32
	drives atomic.Int32 // how many there are; the serial of the first is SER-0001
	scan   func(ctx context.Context, n int32) error
	read   func(ctx context.Context, name string) error
}

func (f *fake) Scan(ctx context.Context) ([]collector.DeviceRef, error) {
	n := f.scans.Add(1)
	if f.scan != nil {
		if err := f.scan(ctx, n); err != nil {
			return nil, err
		}
	}
	var refs []collector.DeviceRef
	for i := range f.drives.Load() {
		refs = append(refs, collector.DeviceRef{Name: fmt.Sprintf("/dev/nvme%d", i+1)})
	}
	return refs, nil
}

func (f *fake) Read(ctx context.Context, ref collector.DeviceRef) (collector.RawReading, error) {
	if f.read != nil {
		if err := f.read(ctx, ref.Name); err != nil {
			return collector.RawReading{}, err
		}
	}
	return collector.RawReading{JSON: fmt.Appendf(nil, `{"device": {"protocol": "NVMe"}, "model_name": "N",
		"serial_number": "SER-000%s", "smart_status": {"passed": false}, "nvme_smart_health_information_log":
		{"critical_warning": 8, "available_spare": 100, "available_spare_threshold": 10, "percentage_used": 1,
		"media_errors": 0}}`, strings.TrimPrefix(ref.Name, "/dev/nvme"))}, nil
}

type running struct {
	*setup
	t         *testing.T
	url       string
	asked     string        // the address that Listen was called with
	listening chan struct{} // closed when the API got its port
	cancel    context.CancelFunc
	done      chan struct{}
	err       error
}

type setup struct {
	Options
	fake *fake
	log  *syncBuffer
}

// newSetup is a service with one drive in a new folder, which never starts a
// second cycle by itself.
func newSetup(t *testing.T) *setup {
	f, log := &fake{}, &syncBuffer{}
	f.drives.Store(1)
	return &setup{fake: f, log: log, Options: Options{
		DataDir:     t.TempDir(),
		Collector:   func(string) (collector.Collector, error) { return f, nil },
		Listen:      func(string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
		Log:         log,
		SecureDir:   func(string) error { return nil },
		CheckBinary: func(string) error { return nil },
		minute:      time.Hour,
		sendEvery:   5 * time.Millisecond,
		listenEvery: 10 * time.Millisecond,
	}}
}

// start is launch for a service whose API is expected to work.
func start(t *testing.T, s *setup) *running {
	t.Helper()
	r := launch(t, s)
	select {
	case <-r.listening:
	case <-r.done:
		t.Fatalf("Run: %v", r.err)
	}
	return r
}

// launch runs the service until the test ends.
func launch(t *testing.T, s *setup) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{setup: s, t: t, cancel: cancel, done: make(chan struct{}), listening: make(chan struct{})}
	o := s.Options
	listen := o.Listen
	o.Listen = func(addr string) (net.Listener, error) {
		ln, err := listen(addr)
		if err == nil && r.url == "" {
			r.asked, r.url = addr, "http://"+ln.Addr().String()
			close(r.listening)
		}
		return ln, err
	}
	go func() {
		r.err = Run(ctx, o)
		close(r.done)
	}()
	t.Cleanup(func() { r.stop() })
	return r
}

func (r *running) stop() error {
	r.cancel()
	<-r.done
	return r.err
}

func (r *running) wait(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("no %s; log:\n%s", what, r.log)
		}
	}
}

func (r *running) call(method, path, body string) map[string]any {
	r.t.Helper()
	token, err := os.ReadFile(filepath.Join(r.DataDir, "api.token"))
	must(r.t, err)
	req, err := http.NewRequest(method, r.url+path, strings.NewReader(body))
	must(r.t, err)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	resp, err := http.DefaultClient.Do(req)
	must(r.t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(r.t, err)
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil || resp.StatusCode != 200 {
		r.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
	}
	return v
}

func (r *running) drives() int { return len(r.call("GET", "/api/drives", "")["drives"].([]any)) }

// noted returns how many desktop notifications there are about failing drives.
func (r *running) noted() (n int) {
	for _, x := range r.call("GET", "/api/notifications", "")["notifications"].([]any) {
		if x.(map[string]any)["rule_id"] == "smart_failed" {
			n++
		}
	}
	return n
}

// waiting returns the unfinished webhook entries, after the service has stopped.
func waiting(t *testing.T, dir string) []store.Queued {
	t.Helper()
	db, err := store.Open(filepath.Join(dir, dbName))
	must(t, err)
	defer db.Close()
	q, err := db.Due("webhook", time.Now(), -1)
	must(t, err)
	return q
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func saveConfig(t *testing.T, dir string, change func(*config.Config)) {
	t.Helper()
	c, err := config.Load(dir)
	must(t, err)
	change(&c)
	must(t, config.Save(dir, c))
}

func setWebhook(t *testing.T, url, secret string) func(*config.Config) {
	return func(c *config.Config) {
		var err error
		c.WebhookURL, err = platform.Seal([]byte(url))
		must(t, err)
		c.WebhookSecret, err = platform.Seal([]byte(secret))
		must(t, err)
	}
}

func TestFirstCycleRunsAtOnceAndTheAPIAnswers(t *testing.T) {
	r := start(t, newSetup(t))
	r.wait("drive", func() bool { return r.drives() == 1 && r.noted() == 1 })
	if r.asked != "127.0.0.1:47800" {
		t.Errorf("listened on %q", r.asked)
	}
	time.Sleep(20 * time.Millisecond)
	if n := r.fake.scans.Load(); n != 1 {
		t.Errorf("%d cycles within the interval", n)
	}
	if err := r.stop(); err != nil {
		t.Errorf("Run: %v", err)
	}
	if q := waiting(t, r.DataDir); len(q) != 0 {
		t.Errorf("queued for a webhook that does not exist: %+v", q)
	}
	if _, err := os.Stat(filepath.Join(r.DataDir, logName)); err == nil {
		t.Error("a log file was written although Log was given")
	}
}

func TestSlowCollectorNeverOverlaps(t *testing.T) {
	s := newSetup(t)
	s.minute = time.Microsecond
	var active, most atomic.Int32
	s.fake.scan = func(context.Context, int32) error {
		most.Store(max(most.Load(), active.Add(1)))
		defer active.Add(-1)
		time.Sleep(15 * time.Millisecond) // many intervals
		return nil
	}
	r := start(t, s)
	r.wait("fourth cycle", func() bool { return r.fake.scans.Load() >= 4 })
	if err := r.stop(); err != nil || most.Load() != 1 {
		t.Errorf("%d cycles at once, %v", most.Load(), err)
	}
}

func TestPanicDoesNotStopTheNextCycle(t *testing.T) {
	s := newSetup(t)
	s.minute = time.Millisecond
	s.fake.scan = func(_ context.Context, n int32) error {
		if n == 2 {
			panic("scan broke at SER-0001")
		}
		if n == 1 {
			s.fake.drives.Store(1)
		} else {
			s.fake.drives.Store(2)
		}
		return nil
	}
	r := start(t, s)
	r.wait("drive read after the panic", func() bool { return r.drives() == 2 })
	log := r.log.String()
	if !strings.Contains(log, "panic: scan broke") || !strings.Contains(log, "run_test.go") || strings.Contains(log, "SER-0001") {
		t.Errorf("log:\n%s", log)
	}
}

// Otherwise one odd drive would keep all others from being monitored.
func TestPanicWhileReadingADriveIsAFailedRead(t *testing.T) {
	s := newSetup(t)
	s.fake.drives.Store(2)
	s.fake.read = func(_ context.Context, name string) error {
		if name == "/dev/nvme1" {
			panic("read broke")
		}
		return nil
	}
	r := start(t, s)
	r.wait("alert of the other drive", func() bool { return r.noted() == 1 })
	r.wait("log", func() bool { return strings.Contains(r.log.String(), "drive /dev/nvme1: panic: read broke") })
}

func TestCancelStopsARunningCycle(t *testing.T) {
	s := newSetup(t)
	started := make(chan struct{})
	s.fake.read = func(ctx context.Context, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	r := start(t, s)
	<-started
	begin := time.Now()
	if err := r.stop(); err != nil || time.Since(begin) > 5*time.Second {
		t.Errorf("Run: %v after %v", err, time.Since(begin))
	}
}

func TestCancelDoesNotWaitForAStuckCycle(t *testing.T) {
	if stopWithin >= 10*time.Second || httpWithin >= stopWithin {
		t.Errorf("stopping may take %v, the API %v", stopWithin, httpWithin)
	}
	s := newSetup(t)
	s.stopWithin = 20 * time.Millisecond
	started, release := make(chan struct{}), make(chan struct{})
	s.fake.scan = func(context.Context, int32) error {
		close(started)
		<-release
		return errors.New("late")
	}
	r := start(t, s)
	<-started
	begin := time.Now()
	if err := r.stop(); err != nil || time.Since(begin) > 5*time.Second {
		t.Errorf("Run: %v after %v", err, time.Since(begin))
	}
	if !strings.Contains(r.log.String(), "belum selesai") {
		t.Errorf("log:\n%s", r.log)
	}
	close(release)
	// Windows deletes the database only after it was closed.
	r.wait("closed database", func() bool { return os.Remove(filepath.Join(s.DataDir, dbName)) == nil })
}

func TestPortInUseDoesNotStopTheMonitoring(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	s := newSetup(t)
	s.Listen = Options{}.withDefaults().Listen
	saveConfig(t, s.DataDir, func(c *config.Config) { c.Port = port })
	r := launch(t, s)
	busy := fmt.Sprintf("port %d tidak bisa dibuka", port)
	r.wait("cycle", func() bool { return r.fake.scans.Load() == 1 })
	r.wait("log", func() bool { return strings.Contains(r.log.String(), busy) })
	time.Sleep(100 * time.Millisecond) // about 10 attempts
	if n := strings.Count(r.log.String(), busy); n != 1 {
		t.Errorf("logged %d times:\n%s", n, r.log)
	}
	ln.Close()
	<-r.listening
	r.wait("alert from before the API", func() bool { return r.noted() == 1 })
	r.wait("logged recovery", func() bool { return strings.Contains(r.log.String(), "API: kembali normal") })
	if err := r.stop(); err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestBadTokenDoesNotStopTheMonitoring(t *testing.T) {
	s := newSetup(t)
	path := filepath.Join(s.DataDir, "api.token")
	must(t, os.WriteFile(path, []byte("bad-token"), 0o600))
	r := launch(t, s)
	r.wait("cycle", func() bool { return r.fake.scans.Load() == 1 })
	r.wait("log", func() bool { return strings.Contains(r.log.String(), "api.token") })
	if strings.Contains(r.log.String(), "bad-token") {
		t.Errorf("log:\n%s", r.log)
	}
	must(t, os.Remove(path)) // as the message says
	<-r.listening
	r.wait("alert", func() bool { return r.noted() == 1 })
}

func TestAPIComesBackAfterItFails(t *testing.T) {
	s := newSetup(t)
	s.minute = time.Millisecond
	var opened atomic.Int32
	listen := s.Listen
	s.Listen = func(addr string) (net.Listener, error) {
		ln, err := listen(addr)
		if opened.Add(1) == 1 && err == nil {
			ln.Close() // Serve fails at once
		}
		return ln, err
	}
	r := launch(t, s)
	r.wait("second start", func() bool { return opened.Load() >= 2 })
	n := r.fake.scans.Load()
	r.wait("cycle", func() bool { return r.fake.scans.Load() > n })
	time.Sleep(50 * time.Millisecond)
	if opened.Load() != 2 || !strings.Contains(r.log.String(), "API: berhenti") {
		t.Errorf("opened %d times, log:\n%s", opened.Load(), r.log)
	}
	if err := r.stop(); err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestFailingScanRaisesAnAlert(t *testing.T) {
	s := newSetup(t)
	s.minute = time.Millisecond
	s.fake.scan = func(_ context.Context, n int32) error {
		if n > 1 {
			return errors.New("no scan")
		}
		return nil
	}
	r := start(t, s)
	r.wait("alert", func() bool {
		for _, x := range r.call("GET", "/api/notifications", "")["notifications"].([]any) {
			if x.(map[string]any)["rule_id"] == alert.UnreadableRule {
				return true
			}
		}
		return false
	})
	log := r.log.String()
	if strings.Count(log, "siklus: pemindaian drive gagal: no scan") != 1 || strings.Contains(log, "tidak ada drive yang ditemukan") {
		t.Errorf("log:\n%s", log)
	}
}

// The panic is about a drive whose serial was seen for the first time.
func TestPanicOverOneDriveIsLoggedWithoutItsSerial(t *testing.T) {
	var out syncBuffer
	db, err := store.Open(filepath.Join(t.TempDir(), dbName))
	must(t, err)
	defer db.Close()
	f := &fake{}
	f.drives.Store(2)
	s := &service{log: newLogger(&out), db: db, drives: f}
	s.current.Store(&settings{channels: []string{"desktop"}})
	c := s.newCycles()
	c.app.Assess = func(in scoring.Input) scoring.Assessment {
		if in.Device.Serial == "SER-0001" {
			panic("cannot assess SER-0001")
		}
		return scoring.Assess(in)
	}
	for range 4 {
		c.run(context.Background())
	}
	log := out.String()
	// Once as an unknown drive, and once under the ID that it got by then.
	if strings.Count(log, "panic: cannot assess") != 2 || strings.Contains(log, "SER-0001") {
		t.Errorf("log:\n%s", log)
	}
	q, err := db.After("desktop", 0, 100)
	must(t, err)
	if !slices.ContainsFunc(q, func(q store.Queued) bool { return q.Alert.RuleID == "smart_failed" }) {
		t.Errorf("no alert for the other drive: %+v", q)
	}
}

func TestSecretsStayOutOfTheLog(t *testing.T) {
	const url, secret = "https://127.0.0.1:1/url-token", "hook-secret"
	s := newSetup(t)
	s.minute = time.Millisecond
	saveConfig(t, s.DataDir, setWebhook(t, url, secret))
	token := func() string {
		b, _ := os.ReadFile(filepath.Join(s.DataDir, "api.token"))
		return strings.TrimSpace(string(b))
	}
	var reads atomic.Int32
	s.fake.read = func(context.Context, string) error {
		if reads.Add(1) == 1 {
			return nil // the only time that the serial is seen
		}
		return fmt.Errorf("bus error on SER-0001, %s %s %s", url, secret, token())
	}
	r := start(t, s)
	r.wait("logged failure", func() bool { return strings.Contains(r.log.String(), "bus error") })
	r.wait("failed delivery", func() bool { return strings.Contains(r.log.String(), "webhook: ") })
	r.stop()

	// The next run knows the serial only from the database.
	s2 := *s
	r = start(t, &s2)
	r.wait("second failure", func() bool { return strings.Count(r.log.String(), "bus error") >= 2 })
	r.stop()
	for _, hidden := range []string{"SER-0001", "url-token", secret, token()} {
		if strings.Contains(r.log.String(), hidden) {
			t.Errorf("%q in the log:\n%s", hidden, r.log)
		}
	}
}

func TestIntervalChangesWithoutRestart(t *testing.T) {
	s := newSetup(t)
	s.minute = 30 * time.Millisecond
	saveConfig(t, s.DataDir, func(c *config.Config) { c.IntervalMinutes = 1440 })
	r := start(t, s)
	r.wait("first cycle", func() bool { return r.noted() == 1 })
	r.call("PUT", "/api/settings", `{"interval_minutes": 1}`)
	r.wait("cycle at the new interval", func() bool { return r.fake.scans.Load() >= 3 })
	r.call("PUT", "/api/settings", `{"interval_minutes": 1440}`)
	time.Sleep(50 * time.Millisecond) // one may be running
	n := r.fake.scans.Load()
	time.Sleep(150 * time.Millisecond)
	if got := r.fake.scans.Load(); got != n {
		t.Errorf("%d more cycles at the long interval", got-n)
	}
}

func TestWebhookChangesWithoutRestart(t *testing.T) {
	var mu sync.Mutex
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, string(b))
	}))
	defer hook.Close()
	received := func(serial string) bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(got, func(body string) bool {
			return strings.Contains(body, serial) && strings.Contains(body, "smart_failed")
		})
	}

	s := newSetup(t)
	s.minute = 100 * time.Microsecond
	r := start(t, s)
	r.wait("first drive", func() bool { return r.noted() == 1 })
	r.call("PUT", "/api/settings", fmt.Sprintf(`{"webhook_url": %q, "webhook_secret": "0123456789abcdef"}`, hook.URL))
	r.wait("alert from before the webhook", func() bool { return received("SER-0001") })
	r.fake.drives.Store(2)
	r.wait("webhook", func() bool { return received("SER-0002") })
	r.call("PUT", "/api/settings", `{"webhook_url": ""}`)
	// Lets a cycle that began with the old settings end.
	n := r.fake.scans.Load()
	r.wait("cycle", func() bool { return r.fake.scans.Load() >= n+2 })
	r.fake.drives.Store(3)
	r.wait("third drive", func() bool { return r.noted() == 3 })
	r.stop()
	if received("SER-0003") {
		t.Errorf("sent although there was no webhook: %v", got)
	}
	for _, q := range waiting(t, r.DataDir) {
		if q.Alert.RuleID == "smart_failed" {
			t.Errorf("queued without a webhook: %+v", q)
		}
	}
}

func TestBrokenConfigStopsTheStart(t *testing.T) {
	const broken = `{"webhook_url": "leak-me`
	s := newSetup(t)
	path := filepath.Join(s.DataDir, "config.json")
	must(t, os.WriteFile(path, []byte(broken), 0o600))
	err := Run(context.Background(), s.Options)
	if err == nil || !strings.Contains(err.Error(), "config.json") || strings.Contains(err.Error(), "leak-me") {
		t.Errorf("Run: %v", err)
	}
	if log := s.log.String(); !strings.Contains(log, "tidak valid") || strings.Contains(log, "leak-me") {
		t.Errorf("log:\n%s", log)
	}
	if got, _ := os.ReadFile(path); string(got) != broken || s.fake.scans.Load() != 0 {
		t.Errorf("config %q, %d cycles", got, s.fake.scans.Load())
	}
}

func TestBrokenConfigWhileRunningKeepsTheOldSettings(t *testing.T) {
	var out bytes.Buffer
	s := &service{dir: t.TempDir(), log: newLogger(&out), minute: time.Minute, changed: make(chan struct{}, 1)}
	s.reload()
	before := s.current.Load()
	must(t, os.WriteFile(filepath.Join(s.dir, "config.json"), []byte("{"), 0o600))
	s.reload() // the channel is full, which must not block
	if before == nil || s.current.Load() != before || !strings.Contains(out.String(), "pengaturan lama tetap dipakai") {
		t.Errorf("settings %+v, log %s", s.current.Load(), out.String())
	}
}

func TestWebhookThatCannotBeOpened(t *testing.T) {
	old := unseal
	t.Cleanup(func() { unseal = old })
	unseal = func([]byte) ([]byte, error) { return nil, errors.New("other account") }
	s := newSetup(t)
	saveConfig(t, s.DataDir, setWebhook(t, "https://127.0.0.1:1/x", "k"))
	path := filepath.Join(s.DataDir, "config.json")
	before, err := os.ReadFile(path)
	must(t, err)
	r := start(t, s)
	r.wait("alert", func() bool { return r.noted() == 1 })
	r.wait("waiting alert", func() bool { return strings.Contains(r.log.String(), "menunggu di antrean") })
	time.Sleep(100 * time.Millisecond) // about 20 deliveries
	r.stop()
	log := r.log.String()
	if strings.Count(log, "menunggu di antrean") != 1 || !strings.Contains(log, "other account") {
		t.Errorf("log:\n%s", log)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("the config was changed")
	}
	// Once the webhook is repaired, these go out.
	if len(waiting(t, r.DataDir)) == 0 {
		t.Error("nothing was queued for the webhook")
	}
}

func TestWaitingAlertsAreLoggedOnce(t *testing.T) {
	s := newSetup(t)
	s.fake.drives.Store(0)
	db, err := store.Open(filepath.Join(s.DataDir, dbName))
	must(t, err)
	id, _, err := db.UpsertDevice("k", model.Device{Model: "M", Path: "/dev/x"})
	must(t, err)
	a := alert.Alert{DeviceID: id, RuleID: "r", Severity: alert.Critical, State: "open", OpenedAt: time.Now()}
	must(t, db.SaveAlertAndQueue(&a, []string{"webhook"}, time.Now()))
	must(t, db.Close())
	r := start(t, s)
	r.wait("log", func() bool { return strings.Contains(r.log.String(), "menunggu di antrean") })
	time.Sleep(100 * time.Millisecond)
	if n := strings.Count(r.log.String(), "menunggu di antrean"); n != 1 {
		t.Errorf("logged %d times", n)
	}
}

func TestNoDrivesIsLogged(t *testing.T) {
	s := newSetup(t)
	s.fake.drives.Store(0)
	r := start(t, s)
	r.wait("log", func() bool { return strings.Contains(r.log.String(), "tidak ada drive yang ditemukan") })
}

func TestNilOptionsSelectThePlatform(t *testing.T) {
	same := func(a, b any) bool { return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer() }
	o := Options{}.withDefaults()
	if !same(o.SecureDir, platform.SecureDataDir) || !same(o.CheckBinary, platform.CheckAdminOnly) {
		t.Error("the checks are not those of the platform")
	}
	if o.DataDir != platform.DefaultDataDir() || o.minute != time.Minute || o.sendEvery != 30*time.Second || o.listenEvery != 30*time.Second || o.stopWithin != stopWithin {
		t.Errorf("defaults %+v", o)
	}
}

func TestInsecureFolderIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	t.Chdir(t.TempDir())
	s := newSetup(t)
	s.DataDir, s.SecureDir = "data", nil // never accepted, because it is relative
	if err := Run(context.Background(), s.Options); !errors.Is(err, platform.ErrInsecure) {
		t.Errorf("Run: %v", err)
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Errorf("files %v, %v", files, err)
	}
}

func TestInsecureBinaryIsRefusedBeforeItIsUsed(t *testing.T) {
	s := newSetup(t)
	bin := filepath.Join(t.TempDir(), "smartctl")
	saveConfig(t, s.DataDir, func(c *config.Config) { c.Smartctl = bin })
	var asked string
	s.CheckBinary = func(path string) error { asked = path; return platform.ErrInsecure }
	s.Collector = func(string) (collector.Collector, error) {
		t.Error("the collector was created")
		return nil, errors.New("x")
	}
	if err := Run(context.Background(), s.Options); !errors.Is(err, platform.ErrInsecure) || asked != bin {
		t.Errorf("Run: %v, checked %q", err, asked)
	}
	if _, err := os.Stat(filepath.Join(s.DataDir, dbName)); err == nil {
		t.Error("the database was created")
	}
}

func TestLogFileInTheDataFolder(t *testing.T) {
	s := newSetup(t)
	s.Options.Log = nil
	r := start(t, s)
	r.wait("cycle", func() bool { return r.noted() == 1 })
	r.stop()
	if b, err := os.ReadFile(filepath.Join(s.DataDir, logName)); err != nil || !strings.Contains(string(b), "service mulai") {
		t.Errorf("log %q, %v", b, err)
	}
}

func TestServerHasTimeouts(t *testing.T) {
	srv := (&service{log: newLogger(io.Discard)}).server(context.Background(), nil)
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 || srv.ErrorLog == nil {
		t.Errorf("server %+v", srv)
	}
}

func TestFailedScanDoesNotEndScanProblems(t *testing.T) {
	var out syncBuffer
	db, err := store.Open(filepath.Join(t.TempDir(), dbName))
	must(t, err)
	defer db.Close()
	f := &fake{}
	f.drives.Store(1)
	f.scan = func(_ context.Context, n int32) error {
		if n > 1 {
			return errors.New("no scan")
		}
		return nil
	}
	s := &service{log: newLogger(&out), db: db, drives: f}
	s.current.Store(&settings{channels: []string{"desktop"}})
	c := s.newCycles()
	c.run(context.Background()) // stores the drive, so that later cycles have a report
	c.notes.set("drive lain", errors.New("1 dilewati"))
	c.run(context.Background())
	if strings.Contains(out.String(), "kembali normal") {
		t.Errorf("log:\n%s", &out)
	}
}

func TestStartedIsCalledOnlyWhenMonitoring(t *testing.T) {
	calls := 0
	s := newSetup(t)
	s.Started = func() { calls++ }
	must(t, start(t, s).stop())
	if calls != 1 {
		t.Errorf("%d calls", calls)
	}
	s = newSetup(t)
	s.Started = func() { calls++ }
	s.CheckBinary = func(string) error { return errors.New("x") }
	if err := Run(context.Background(), s.Options); err == nil || calls != 1 {
		t.Errorf("err %v, %d calls", err, calls)
	}
}
