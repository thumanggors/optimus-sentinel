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
	"strings"
	"sync"
	"testing"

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
	s := httptest.NewUnstartedServer(f)
	f.rec = &recorder{Listener: s.Listener}
	s.Listener = f.rec
	f.port = s.Listener.Addr().(*net.TCPAddr).Port
	s.Start()
	t.Cleanup(s.Close)
	return f, New(f.port, tokenFile(t, f.token+"\r\n"))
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
	if n := f.count("GET /api/alerts?limit=5"); n != 2 || f.count(hello) != 1 {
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
		"reflected": func(_ *fake, client, _ string) string { return client },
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
	f.reject = 1
	if err := get(); err != nil || f.count(hello) != 2 || f.count("GET /api/drives") != 3 {
		t.Errorf("one 401: %v, requests %q", err, f.requests)
	}
	f.reject = 100
	if err := get(); err == nil || f.count(hello) != 3 || f.count("GET /api/drives") != 5 {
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
	if f.count("GET /elsewhere") != 0 || f.count(hello) != 1 {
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
