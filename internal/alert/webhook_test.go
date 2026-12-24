package alert

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"optimus-sentinel/internal/model"
)

const testSecret = "s3cr3t-signing-key"

var (
	testAlert = Alert{ID: 7, DeviceID: "dev-1", RuleID: "pending", Severity: Critical, State: "open",
		Message: "Ada sektor pending", Value: 3, OKStreak: 1,
		OpenedAt: time.Date(2026, 12, 24, 17, 30, 0, 0, time.FixedZone("WIB", 7*3600))}
	testDevice = model.Device{ID: "dev-1", Model: "ACME 1TB", Serial: "SN123",
		Firmware: "F1", WWN: "wwn", Path: "/dev/sda"}
)

// fakeSleep records the waits instead of doing them.
func fakeSleep(waits *[]time.Duration) func(context.Context, time.Duration) error {
	return func(ctx context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		return ctx.Err()
	}
}

// statusServer answers with the statuses in turn, repeating the last one.
func statusServer(t *testing.T, hits *atomic.Int32, statuses ...int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(hits.Add(1)) - 1
		w.WriteHeader(statuses[min(n, len(statuses)-1)])
		io.WriteString(w, "response-body-marker")
	}))
	t.Cleanup(srv.Close)
	return srv
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(status int, body io.ReadCloser) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: body}
}

func TestSignature(t *testing.T) {
	var valid atomic.Bool
	var got map[string]any
	var method, contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(testSecret))
		mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		valid.Store(r.Header.Get("X-Sentinel-Signature") == want)
		method, contentType = r.Method, r.Header.Get("Content-Type")
		json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	attempts, err := Webhook{URL: srv.URL, Secret: []byte(testSecret)}.Send(context.Background(), testAlert, testDevice)
	srv.Close() // waits for the handler
	if err != nil || attempts != 1 {
		t.Fatalf("attempts = %d, err = %v", attempts, err)
	}
	if !valid.Load() {
		t.Error("signature does not match the body")
	}
	if method != http.MethodPost || contentType != "application/json" {
		t.Errorf("method = %q, content type = %q", method, contentType)
	}
	want := map[string]any{
		"schema_version": float64(1), "severity": "critical", "rule_id": "pending", "state": "open",
		"message": "Ada sektor pending", "opened_at": "2026-12-24T10:30:00Z",
		"device": map[string]any{"id": "dev-1", "model": "ACME 1TB", "serial": "SN123"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %v, want %v", got, want)
	}
}

func TestSeverityNames(t *testing.T) {
	for severity, want := range map[Severity]string{Info: "info", Warning: "warning", Critical: "critical"} {
		if got := severity.name(); got != want {
			t.Errorf("name(%d) = %q, want %q", severity, got, want)
		}
	}
}

func TestRetry(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses []int
		attempts int
		waits    []time.Duration
		ok       bool
	}{
		"then success":    {[]int{500, 500, 200}, 3, []time.Duration{time.Minute, 5 * time.Minute}, true},
		"429 then 204":    {[]int{429, 204}, 2, []time.Duration{time.Minute}, true},
		"gives up":        {[]int{503}, 4, []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}, false},
		"no retry on 400": {[]int{400}, 1, nil, false},
		"no retry on 404": {[]int{404}, 1, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			var waits []time.Duration
			srv := statusServer(t, &hits, tc.statuses...)
			w := Webhook{URL: srv.URL, Secret: []byte(testSecret), Sleep: fakeSleep(&waits)}
			attempts, err := w.Send(context.Background(), testAlert, testDevice)
			if attempts != tc.attempts || int(hits.Load()) != tc.attempts {
				t.Errorf("attempts = %d, hits = %d, want %d", attempts, hits.Load(), tc.attempts)
			}
			if (err == nil) != tc.ok {
				t.Errorf("err = %v, want ok = %v", err, tc.ok)
			}
			if !slices.Equal(waits, tc.waits) {
				t.Errorf("waits = %v, want %v", waits, tc.waits)
			}
		})
	}
}

func TestRetryOnNetworkError(t *testing.T) {
	var waits []time.Duration
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	w := Webhook{URL: srv.URL + "/hook/token-marker", Secret: []byte(testSecret), Sleep: fakeSleep(&waits)}
	attempts, err := w.Send(context.Background(), testAlert, testDevice)
	if attempts != 4 || len(waits) != 3 || err == nil {
		t.Fatalf("attempts = %d, waits = %v, err = %v", attempts, waits, err)
	}
	assertClean(t, err)
}

func assertClean(t *testing.T, err error) {
	t.Helper()
	for _, leak := range []string{testSecret, "token-marker", "response-body-marker", "://"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks %q: %v", leak, err)
		}
	}
}

func TestErrorsLeakNothing(t *testing.T) {
	var hits atomic.Int32
	srv := statusServer(t, &hits, 400)
	for _, url := range []string{
		srv.URL + "/token-marker",
		"http://example.com/token-marker",
		"https://user:token-marker@/x",
		"https://example.com/token-marker\x7f",
		"://token-marker",
	} {
		_, err := Webhook{URL: url, Secret: []byte(testSecret)}.Send(context.Background(), testAlert, testDevice)
		if err == nil {
			t.Fatalf("no error for %q", url)
		}
		assertClean(t, err)
	}
}

// noNetwork fails the test if a request gets as far as the transport.
func noNetwork(t *testing.T) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("request sent to host %q", r.URL.Host)
		return nil, errors.New("blocked")
	})}
}

func TestRejectsPlainHTTPRemote(t *testing.T) {
	for _, url := range []string{
		"http://example.com",
		"http://localhost@evil.com",
		"http://127.0.0.1:80@evil.com",
		"http://user@localhost",
		"http://localhost.evil.com",
		"http://127.0.0.1.evil.com",
		"http://127.0.0.2",
		"http://[::1]",
		"ftp://localhost",
		"file:///etc/passwd",
		"localhost:8080",
		"//example.com",
		"https:///path",
		"https:example.com",
		"",
	} {
		w := Webhook{URL: url, Secret: []byte(testSecret), Client: noNetwork(t)}
		attempts, err := w.Send(context.Background(), testAlert, testDevice)
		if attempts != 0 || err == nil {
			t.Errorf("%q: attempts = %d, err = %v", url, attempts, err)
		}
	}
}

func TestAcceptedURLs(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return respond(200, http.NoBody), nil
	})}
	for _, url := range []string{
		"https://example.com/hook", "HTTPS://example.com", "http://localhost", "http://localhost:9000/x",
		"http://127.0.0.1:9000",
	} {
		w := Webhook{URL: url, Secret: []byte(testSecret), Client: client}
		if attempts, err := w.Send(context.Background(), testAlert, testDevice); attempts != 1 || err != nil {
			t.Errorf("%q: attempts = %d, err = %v", url, attempts, err)
		}
	}
}

func TestRejectsEmptySecret(t *testing.T) {
	for _, secret := range [][]byte{nil, {}} {
		w := Webhook{URL: "https://example.com", Secret: secret, Client: noNetwork(t)}
		attempts, err := w.Send(context.Background(), testAlert, testDevice)
		if attempts != 0 || err == nil {
			t.Errorf("attempts = %d, err = %v", attempts, err)
		}
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var followed atomic.Int32
	target := statusServer(t, &followed, 200)
	for name, location := range map[string]string{"valid": target.URL, "malformed": "http://[token-marker"} {
		for _, status := range []int{301, 302, 303, 307, 308} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(status)
			}))
			follow := func(*http.Request, []*http.Request) error { return nil }
			client := &http.Client{CheckRedirect: follow}
			var waits []time.Duration
			w := Webhook{URL: srv.URL, Secret: []byte(testSecret), Client: client, Sleep: fakeSleep(&waits)}
			attempts, err := w.Send(context.Background(), testAlert, testDevice)
			srv.Close()
			if attempts != 1 || err == nil {
				t.Errorf("%s %d: attempts = %d, err = %v", name, status, attempts, err)
			} else {
				assertClean(t, err)
			}
			if client.Transport != nil || reflect.ValueOf(client.CheckRedirect).Pointer() != reflect.ValueOf(follow).Pointer() {
				t.Error("caller's client was modified")
			}
		}
	}
	if followed.Load() != 0 {
		t.Errorf("redirect followed %d times", followed.Load())
	}
}

type endlessBody struct {
	read   int
	closed bool
}

func (b *endlessBody) Read(p []byte) (int, error) { b.read += len(p); return len(p), nil }
func (b *endlessBody) Close() error               { b.closed = true; return nil }

func TestAttemptIsBounded(t *testing.T) {
	body := &endlessBody{}
	var left time.Duration
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = time.Until(deadline)
		}
		return respond(200, body), nil
	})}
	w := Webhook{URL: "https://example.com", Secret: []byte(testSecret), Client: client}
	if _, err := w.Send(context.Background(), testAlert, testDevice); err != nil {
		t.Fatal(err)
	}
	if left <= 9*time.Second || left > 10*time.Second {
		t.Errorf("time left for the attempt = %v, want about 10s", left)
	}
	if !body.closed || body.read > 1<<20 {
		t.Errorf("closed = %v, read = %d", body.closed, body.read)
	}
}

// With a nil Sleep the wait is real and only cancellation ends it early.
func TestCancelDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		time.AfterFunc(50*time.Millisecond, cancel)
		return respond(500, http.NoBody), nil
	})}
	w := Webhook{URL: "https://example.com", Secret: []byte(testSecret), Client: client}
	start := time.Now()
	attempts, err := w.Send(ctx, testAlert, testDevice)
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("attempts = %d, err = %v", attempts, err)
	}
	if took := time.Since(start); took < 50*time.Millisecond || took > 5*time.Second {
		t.Errorf("returned after %v", took)
	}
}

func TestCancelStopsRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, context.Canceled
	})}
	// A Sleep that ignores ctx must not keep the retries going.
	w := Webhook{URL: "https://example.com", Secret: []byte(testSecret), Client: client,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	attempts, err := w.Send(ctx, testAlert, testDevice)
	if attempts != 1 || calls != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("attempts = %d, calls = %d, err = %v", attempts, calls, err)
	}
	attempts, err = w.Send(ctx, testAlert, testDevice)
	if attempts != 0 || calls != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("already cancelled: attempts = %d, calls = %d, err = %v", attempts, calls, err)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The transport logs bytes that arrive on an idle connection, so a server
// sending more than its Content-Length must not get them into our log.
func TestExtraResponseBytesAreNotLogged(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		reader := bufio.NewReader(conn)
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		io.Copy(io.Discard, req.Body)
		io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\nresponse-body-marker")
		io.Copy(io.Discard, reader) // until the client closes
	}()

	var logged lockedBuffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	w := Webhook{URL: "http://" + listener.Addr().String(), Secret: []byte(testSecret),
		Client: &http.Client{Transport: transport}}
	if attempts, err := w.Send(context.Background(), testAlert, testDevice); attempts != 1 || err != nil {
		t.Fatalf("attempts = %d, err = %v", attempts, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("connection was kept open")
	}
	time.Sleep(100 * time.Millisecond) // the transport logs from its own goroutine
	if got := logged.String(); got != "" {
		t.Errorf("logged: %q", got)
	}
}

func TestCookieJarNotUsed(t *testing.T) {
	var cookie atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie.Store(r.Header.Get("Cookie"))
		http.SetCookie(w, &http.Cookie{Name: "from-server", Value: "x"})
	}))
	defer srv.Close()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(target, []*http.Cookie{{Name: "session", Value: "private"}})
	client := &http.Client{Jar: jar}

	w := Webhook{URL: srv.URL, Secret: []byte(testSecret), Client: client}
	if _, err := w.Send(context.Background(), testAlert, testDevice); err != nil {
		t.Fatal(err)
	}
	if got := cookie.Load(); got != "" {
		t.Errorf("Cookie header = %q", got)
	}
	if stored := jar.Cookies(target); len(stored) != 1 || client.Jar != jar {
		t.Errorf("caller's jar was changed: %v", stored)
	}
}

func TestSingleAttempt(t *testing.T) {
	for status, permanent := range map[int]bool{400: true, 413: true, 422: true,
		302: false, 401: false, 403: false, 404: false, 408: false, 410: false, 429: false, 500: false, 503: false} {
		var hits atomic.Int32
		var waits []time.Duration
		srv := statusServer(t, &hits, status)
		w := Webhook{URL: srv.URL + "/token-marker", Secret: []byte(testSecret), Sleep: fakeSleep(&waits), SingleAttempt: true}
		attempts, err := w.Send(context.Background(), testAlert, testDevice)
		if attempts != 1 || hits.Load() != 1 || len(waits) != 0 || err == nil {
			t.Fatalf("%d: attempts = %d, hits = %d, waits = %v, err = %v", status, attempts, hits.Load(), waits, err)
		}
		if errors.Is(err, ErrPermanent) != permanent {
			t.Errorf("%d: permanent = %v", status, !permanent)
		}
		assertClean(t, err)
	}
}

func TestPermanentErrors(t *testing.T) {
	secret := []byte(testSecret)
	for name, w := range map[string]Webhook{
		"no URL":    {Secret: secret},
		"plain URL": {URL: "http://example.com/token-marker", Secret: secret},
		"no secret": {URL: "https://example.com"},
	} {
		w.Client = noNetwork(t)
		attempts, err := w.Send(context.Background(), testAlert, testDevice)
		if attempts != 0 || !errors.Is(err, ErrPermanent) {
			t.Errorf("%s: attempts = %d, err = %v", name, attempts, err)
		}
		assertClean(t, err)
	}

	// Neither a network error nor a shutdown says anything about the alert.
	ctx, cancel := context.WithCancel(context.Background())
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("refused")
	})}
	var waits []time.Duration
	w := Webhook{URL: "https://example.com", Secret: secret, Client: client, Sleep: fakeSleep(&waits), SingleAttempt: true}
	if _, err := w.Send(ctx, testAlert, testDevice); err == nil || errors.Is(err, ErrPermanent) {
		t.Errorf("network error: %v", err)
	}
	client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		cancel()
		return nil, context.Canceled
	})
	if _, err := w.Send(ctx, testAlert, testDevice); !errors.Is(err, context.Canceled) || errors.Is(err, ErrPermanent) {
		t.Errorf("cancelled: %v", err)
	}
}
