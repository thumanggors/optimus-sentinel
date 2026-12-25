package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"optimus-sentinel/internal/session"
)

// recorder keeps every byte that arrives on the connections of a listener.
type recorder struct {
	net.Listener
	mu   sync.Mutex
	data bytes.Buffer
}

type recordedConn struct {
	net.Conn
	r *recorder
}

func (r *recorder) Accept() (net.Conn, error) {
	c, err := r.Listener.Accept()
	return recordedConn{c, r}, err
}

func (c recordedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	c.r.data.Write(p[:n])
	return n, err
}

func (r *recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.data.String()
}

// fake is a server that knows the token, unless a field says otherwise.
type fake struct {
	t     *testing.T
	token string
	port  int
	rec   *recorder
	stop  func()

	prove  func(client, server string) string // nil = a right proof
	reject int                                // how many requests with a session get a 401
	answer http.HandlerFunc                   // nil = {"ok": true}

	mu             sync.Mutex
	client, server string // nonces of the last hello
	sessions       int
	requests       []string
}

func start(t *testing.T) (*fake, *Client) {
	t.Helper()
	f := &fake{t: t, token: session.Random()}
	f.stop, f.rec = serve(t, 0, f)
	f.port = f.rec.Addr().(*net.TCPAddr).Port
	return f, New(f.port, tokenFile(t, f.token+"\r\n"))
}

// serve runs h on port, or on a free one if it is 0.
func serve(t *testing.T, port int, h http.Handler) (stop func(), rec *recorder) {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	rec = &recorder{Listener: ln}
	s := &httptest.Server{Listener: rec, Config: &http.Server{Handler: h}}
	s.Start()
	t.Cleanup(s.Close)
	return s.Close, rec
}

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), session.TokenFile)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *fake) proof(role session.Role) string {
	return session.Proof(f.token, role, f.port, f.client, f.server)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.String())
	var body struct{ Nonce, Proof string }
	if r.Method == http.MethodPost && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("%s: %v", r.URL, err)
		}
	}
	switch r.URL.Path {
	case "/api/session/hello":
		f.client, f.server = body.Nonce, session.Random()
		proof := f.proof(session.Server)
		if f.prove != nil {
			proof = f.prove(f.client, f.server)
		}
		fmt.Fprintf(w, `{"nonce": %q, "proof": %q}`, f.server, proof)
	case "/api/session":
		if body.Nonce != f.server || body.Proof != f.proof(session.Client) {
			f.t.Errorf("wrong proof of the client")
		}
		f.sessions++
		fmt.Fprintf(w, `{"session": "key-%d", "expires_in_seconds": 43200}`, f.sessions)
	default:
		if got, want := r.Header.Get("Authorization"), fmt.Sprintf("Bearer key-%d", f.sessions); got != want {
			f.t.Errorf("%s: Authorization %q, want %q", r.URL, got, want)
		}
		switch {
		case f.reject > 0:
			f.reject--
			w.WriteHeader(http.StatusUnauthorized)
		case f.answer != nil:
			f.answer(w, r)
		case r.URL.Path == "/api/session/code":
			fmt.Fprint(w, `{"code": "one-time_code", "expires_in_seconds": 60}`)
		default:
			fmt.Fprint(w, `{"ok": true}`)
		}
	}
}

func (f *fake) rejectNext(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reject = n
}

// count returns how often a request arrived.
func (f *fake) count(request string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == request {
			n++
		}
	}
	return n
}

const hello = "POST /api/session/hello"

func TestGet(t *testing.T) {
	f, c := start(t)
	for range 2 {
		var out struct{ OK bool }
		if err := c.Get(context.Background(), "/api/alerts?limit=5", &out); err != nil || !out.OK {
			t.Fatalf("%+v, %v", out, err)
		}
	}
	if n := f.count("GET /api/alerts?limit=5"); n != 2 || f.count(hello) != 2 || f.sessions != 1 {
		t.Errorf("requests %q", f.requests)
	}
	if strings.Contains(f.rec.String(), f.token) {
		t.Error("the token was sent")
	}
}

func TestDashboardURL(t *testing.T) {
	f, c := start(t)
	want := fmt.Sprintf("http://127.0.0.1:%d/#code=one-time_code", f.port)
	for i := 1; i <= 2; i++ {
		if got, err := c.DashboardURL(context.Background()); err != nil || got != want {
			t.Fatalf("%q, %v", got, err)
		}
		// Another program may have taken the port since the last session.
		if n := f.count(hello); n != i {
			t.Errorf("%d checks of the server after %d addresses", n, i)
		}
	}
}

func TestImpostorLearnsNothing(t *testing.T) {
	for name, prove := range map[string]func(f *fake, client, server string) string{
		"random":    func(*fake, string, string) string { return session.Random() },
		"empty":     func(*fake, string, string) string { return "" },
		"own nonce": func(_ *fake, client, _ string) string { return client },
		"no token": func(f *fake, client, server string) string {
			return session.Proof("", session.Server, f.port, client, server)
		},
		"other port": func(f *fake, client, server string) string {
			return session.Proof(f.token, session.Server, f.port+1, client, server)
		},
		"client's role": func(f *fake, client, server string) string {
			return session.Proof(f.token, session.Client, f.port, client, server)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, c := start(t)
			f.prove = func(client, server string) string { return prove(f, client, server) }
			_, urlErr := c.DashboardURL(context.Background())
			for _, err := range []error{urlErr, c.Get(context.Background(), "/api/drives", nil)} {
				if !errors.Is(err, ErrImpostor) || strings.Contains(err.Error(), f.token) {
					t.Errorf("error %v", err)
				}
				seen := f.rec.String()
				if !strings.Contains(seen, f.client) {
					t.Fatal("nothing was recorded")
				}
				if strings.Contains(seen, f.token) || strings.Contains(seen, f.proof(session.Client)) {
					t.Error("the token or the client's proof was sent")
				}
			}
			if f.count(hello) != len(f.requests) {
				t.Errorf("requests %q", f.requests)
			}
		})
	}
}

func TestServerIsReplacedAfterLogin(t *testing.T) {
	f, c := start(t)
	get := func() error { return c.Get(context.Background(), "/api/drives", nil) }
	if err := get(); err != nil {
		t.Fatal(err)
	}
	f.stop()
	_, rec := serve(t, f.port, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"drives": [], "nonce": %q, "proof": %q}`, session.Random(), session.Random())
	}))
	for range 2 {
		if err := get(); !errors.Is(err, ErrImpostor) {
			t.Errorf("error %v", err)
		}
	}
	seen := rec.String()
	if !strings.Contains(seen, hello) {
		t.Fatal("nothing was recorded")
	}
	if strings.Contains(seen, f.token) || strings.Contains(seen, "key-1") || strings.Contains(seen, "/api/drives") {
		t.Error("the token, the session key or the request was sent")
	}
	if c.key != "" {
		t.Error("the session key was kept")
	}
}

func TestPathMustStartWithSlash(t *testing.T) {
	f, c := start(t)
	if err := c.Get(context.Background(), "/api/drives", nil); err != nil {
		t.Fatal(err)
	}
	before := len(f.requests)
	for _, path := range []string{"", "@localhost/x", "0/x", "api/drives"} {
		if err := c.Get(context.Background(), path, nil); err == nil || errors.Is(err, ErrUnreachable) {
			t.Errorf("%q: %v", path, err)
		}
	}
	if len(f.requests) != before {
		t.Errorf("requests %q", f.requests[before:])
	}
}

func TestMalformedAnswerIsNotQuoted(t *testing.T) {
	const marker = "MARKER"
	for name, raw := range map[string]string{
		"status line": marker + "\r\n\r\n",
		"header":      "HTTP/1.1 200 OK\r\n" + marker + "\r\n\r\n",
		"location":    "HTTP/1.1 302 Found\r\nLocation: http://%zz" + marker + "\r\nContent-Length: 0\r\n\r\n",
		"length":      "HTTP/1.1 200 OK\r\nContent-Length: " + marker + "\r\n\r\n",
		"body":        "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + marker + "\r\n",
	} {
		_, rec := serve(t, 0, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			fmt.Fprint(conn, raw)
			conn.Close()
		}))
		c := New(rec.Addr().(*net.TCPAddr).Port, tokenFile(t, session.Random()))
		err := c.Get(context.Background(), "/api/drives", nil)
		if !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), marker) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDeadline(t *testing.T) {
	release := make(chan struct{})
	_, rec := serve(t, 0, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer close(release)
	c := New(rec.Addr().(*net.TCPAddr).Port, tokenFile(t, session.Random()))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	byContext := c.Get(ctx, "/api/drives", nil)
	c.http.Timeout = 50 * time.Millisecond
	for _, err := range []error{byContext, c.Get(context.Background(), "/api/drives", nil)} {
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrUnreachable) {
			t.Errorf("%v", err)
		}
	}
}

func TestAnotherServerIsAnImpostor(t *testing.T) {
	followed := false
	for name, h := range map[string]http.HandlerFunc{
		"not found": http.NotFound,
		"no JSON":   func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>") },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			followed = followed || r.URL.Path == "/elsewhere"
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		},
	} {
		s := httptest.NewServer(h)
		c := New(s.Listener.Addr().(*net.TCPAddr).Port, tokenFile(t, session.Random()))
		if err := c.Get(context.Background(), "/api/drives", nil); !errors.Is(err, ErrImpostor) {
			t.Errorf("%s: %v", name, err)
		}
		s.Close()
	}
	if followed {
		t.Error("a redirect was followed")
	}
}

func TestClosedPortIsUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	c := New(port, tokenFile(t, session.Random()))
	if err := c.Get(context.Background(), "/api/drives", nil); !errors.Is(err, ErrUnreachable) {
		t.Errorf("Get: %v", err)
	}
	if _, err := c.DashboardURL(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("DashboardURL: %v", err)
	}
}

func TestCancelledRequest(t *testing.T) {
	_, c := start(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Get(ctx, "/api/drives", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestUnusableTokenFile(t *testing.T) {
	f, _ := start(t)
	secret := strings.Repeat("s", 42)
	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "none"),
		"folder":  t.TempDir(),
		"empty":   tokenFile(t, ""), // anyone could prove to know an empty token
		"partial": tokenFile(t, secret),
	} {
		err := New(f.port, path).Get(context.Background(), "/api/drives", nil)
		if !errors.Is(err, ErrNoToken) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.requests) != 0 {
		t.Errorf("requests %q", f.requests)
	}
}

func TestRejectedSessionIsRenewedOnce(t *testing.T) {
	f, c := start(t)
	get := func() error { return c.Get(context.Background(), "/api/drives", nil) }
	if err := get(); err != nil {
		t.Fatal(err)
	}
	f.rejectNext(1)
	if err := get(); err != nil || f.sessions != 2 || f.count("GET /api/drives") != 3 {
		t.Errorf("one 401: %v, requests %q", err, f.requests)
	}
	f.rejectNext(100)
	if err := get(); err == nil || f.sessions != 3 || f.count("GET /api/drives") != 5 {
		t.Errorf("only 401: %v, requests %q", err, f.requests)
	}
}

func TestErrorAnswer(t *testing.T) {
	f, c := start(t)
	for _, status := range []int{302, 404, 500} {
		f.answer = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"error": "x"}`)
		}
		err := c.Get(context.Background(), "/api/drives", nil)
		if err == nil || !strings.Contains(err.Error(), fmt.Sprint(status)) {
			t.Errorf("%d: %v", status, err)
		}
	}
	if f.count("GET /elsewhere") != 0 || f.sessions != 1 {
		t.Errorf("requests %q", f.requests)
	}
}

func TestProxyIsIgnored(t *testing.T) {
	// The default transport never uses a proxy for 127.0.0.1, so requests alone
	// would not show it.
	if tr := New(1, "").http.Transport.(*http.Transport); tr.Proxy != nil {
		t.Error("the client may use a proxy")
	}
}

func TestNotifications(t *testing.T) {
	f, c := start(t)
	f.answer = func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"latest_id": 9, "database_id": "ab12", "notifications": [
			{"id": 7, "alert_id": 3, "device_model": "M", "severity": "warning", "state": "open",
				"message": "pesan", "created_at": "2026-03-10T08:00:00Z"},
			{"id": 8, "alert_id": 4, "device_model": null}]}`)
	}
	got, err := c.Notifications(context.Background(), 6)
	list := got.Notifications
	if err != nil || got.Latest != 9 || got.DatabaseID != "ab12" || len(list) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	model := "M"
	want := Notification{ID: 7, AlertID: 3, DeviceModel: &model, Severity: "warning", State: "open", Message: "pesan",
		CreatedAt: time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)}
	if !reflect.DeepEqual(list[0], want) || list[1].DeviceModel != nil {
		t.Errorf("%+v", list)
	}
	if f.count("GET /api/notifications?after=6") != 1 {
		t.Errorf("requests %q", f.requests)
	}

	f.answer = func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	if got, err := c.Notifications(context.Background(), 0); err == nil || !reflect.DeepEqual(got, NotificationPage{}) {
		t.Errorf("%+v, %v", got, err)
	}

	f.answer = func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"latest_id": 9, "notifications": []}`) }
	if got, err := c.Notifications(context.Background(), 9); err != nil || got.Latest != 9 || got.DatabaseID != "" {
		t.Errorf("older service: %+v, %v", got, err)
	}
}
