package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/session"
)

// The client that programs use has to agree with this API.
func TestWithRealClient(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	token, err := EnsureToken(e.dir)
	e.must(err)
	s := httptest.NewUnstartedServer(nil)
	port := s.Listener.Addr().(*net.TCPAddr).Port
	restart := func() { e.h = New(Deps{Store: e.store, Token: token, Port: port, DataDir: e.dir}) }
	restart()
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.h.ServeHTTP(w, r) })
	s.Start()
	defer s.Close()

	c := client.New(port, filepath.Join(e.dir, session.TokenFile))
	for range 2 {
		var out struct{ Drives []struct{ ID string } }
		if err := c.Get(context.Background(), "/api/drives", &out); err != nil || len(out.Drives) != 1 || out.Drives[0].ID != id {
			t.Fatalf("%+v, %v", out, err)
		}
		restart() // ends all sessions
	}
	address, err := c.DashboardURL(context.Background())
	e.must(err)
	_, code, ok := strings.Cut(address, "/#code=")
	r := request("POST", "/api/session", codeBody(code))
	r.Host = s.Listener.Addr().String()
	if w := e.do(r); !ok || w.Code != 200 {
		t.Errorf("code from the address: %d %s", w.Code, w.Body)
	}
}
