package api

import (
	"strings"
	"testing"
	"testing/fstest"
)

const wantCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

func useDashboard(t *testing.T, files fstest.MapFS) {
	old := dashboard
	t.Cleanup(func() { dashboard = old })
	dashboard = files
}

func TestStatic(t *testing.T) {
	useDashboard(t, fstest.MapFS{
		"dist/index.html":         {Data: []byte("<!doctype html>")},
		"dist/.gitkeep":           {},
		"dist/other.txt":          {Data: []byte("x")},
		"dist/assets/a-1.js":      {Data: []byte("let a")},
		"dist/assets/a-1.css":     {Data: []byte("a{}")},
		"dist/assets/a-1.unknown": {Data: []byte("x")},
		"config.json":             {Data: []byte("secret")},
	})
	e := newEnv(t)
	const js, css, html, asJSON = "text/javascript; charset=utf-8", "text/css; charset=utf-8", "text/html; charset=utf-8", "application/json; charset=utf-8"
	const cached, never = "private, max-age=31536000, immutable", "no-store"
	for _, tc := range []struct {
		method, target, host, origin string
		status                       int
		contentType, cache, body     string
	}{
		{"GET", "/", testHost, "", 200, html, never, "<!doctype html>"},
		{"HEAD", "/", testHost, "", 200, html, never, ""},
		{"GET", "/?x=1", testHost, testOrigin, 200, html, never, "<!doctype html>"},
		{"GET", "/assets/a-1.js", testHost, "", 200, js, cached, "let a"},
		{"HEAD", "/assets/a-1.js", testHost, "", 200, js, cached, ""},
		{"GET", "/assets/a-1.css", testHost, "", 200, css, cached, "a{}"},
		{"GET", "/assets/a-1.unknown", testHost, "", 200, "application/octet-stream", cached, "x"},

		{"POST", "/", testHost, "", 404, asJSON, never, "error"},
		{"OPTIONS", "/assets/a-1.js", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/index.html", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/other.txt", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/.gitkeep", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/api", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets/", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets/none.js", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets/../../config.json", testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets/%2e%2e/%2e%2e/config.json", testHost, "", 404, asJSON, never, "error"},
		{"GET", `/assets/..%5c..%5cconfig.json`, testHost, "", 404, asJSON, never, "error"},
		{"GET", "/assets/../index.html", testHost, "", 404, asJSON, never, "error"},

		{"GET", "/", "evil.test", "", 403, asJSON, never, "error"},
		{"GET", "/", testHost, "http://evil.test", 403, asJSON, never, "error"},
		{"GET", "/assets/a-1.js", "evil.test", "", 403, asJSON, never, "error"},
		{"GET", "/api/drives", testHost, "", 401, asJSON, never, "error"},
		{"GET", "/api/../assets/a-1.js", testHost, "", 401, asJSON, never, "error"},
	} {
		t.Run(tc.method+" "+tc.host+tc.target+" "+tc.origin, func(t *testing.T) {
			r := request(tc.method, tc.target, "")
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			w := e.do(r)
			h := w.Header()
			if w.Code != tc.status || h.Get("Content-Type") != tc.contentType || h.Get("Cache-Control") != tc.cache {
				t.Errorf("%d %v", w.Code, h)
			}
			if h.Get("Content-Security-Policy") != wantCSP || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("headers %v", h)
			}
			if body := w.Body.String(); tc.body == "" && body != "" || !strings.Contains(body, tc.body) || strings.Contains(body, "secret") {
				t.Errorf("body %q", body)
			}
		})
	}
	if got := e.call(200, "GET", "/api/drives", "").Header().Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("CSP of the API %q", got)
	}
}

func TestStaticWithoutBuild(t *testing.T) {
	useDashboard(t, fstest.MapFS{"dist/.gitkeep": {}})
	w := newEnv(t).do(request("GET", "/", ""))
	if w.Code != 503 || w.Body.String() != "Dashboard belum disertakan dalam build ini.\n" ||
		w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Content-Security-Policy") != wantCSP {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
}

// Whether the dashboard was built or not.
func TestEmbeddedDashboard(t *testing.T) {
	w := newEnv(t).do(request("GET", "/", ""))
	if w.Code != 200 && w.Code != 503 {
		t.Errorf("status %d", w.Code)
	}
	body := w.Body.String()
	if w.Code == 200 && (strings.Contains(body, "<style") || strings.Contains(body, "<script>") || strings.Contains(body, "https://")) {
		t.Errorf("index.html needs what the CSP forbids: %s", body)
	}
}
