package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/store"
	"optimus-sentinel/internal/version"
)

const (
	testToken  = "test-token"
	testHost   = "127.0.0.1:47800"
	testOrigin = "http://" + testHost
	hookURL    = "https://hooks.example.test/in/url-token"
	hookSecret = "hook-secret-0123"
)

var t0 = time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)

type env struct {
	t       *testing.T
	h       http.Handler
	store   *store.Store
	dir     string
	now     time.Time
	changed int
	errs    []error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), now: t0}
	s, err := store.Open(filepath.Join(e.dir, "s.db"))
	e.must(err)
	t.Cleanup(func() { s.Close() })
	e.store = s
	e.h = New(Deps{Store: s, Token: testToken, Port: 47800, DataDir: e.dir,
		ConfigChanged: func() { e.changed++ }, Now: func() time.Time { return e.now },
		OnError: func(err error) { e.errs = append(e.errs, err) }})
	return e
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// request has a valid Host and no credentials.
func request(method, target, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = testHost
	return r
}

func (e *env) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

// call uses the token and requires the status.
func (e *env) call(status int, method, target, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := request(method, target, body)
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := e.do(r)
	if w.Code != status {
		e.t.Fatalf("%s %s %s: status %d, want %d: %s", method, target, body, w.Code, status, w.Body)
	}
	return w
}

func (e *env) json(method, target, body string) map[string]any {
	e.t.Helper()
	var v map[string]any
	e.must(json.Unmarshal(e.call(200, method, target, body).Body.Bytes(), &v))
	return v
}

func (e *env) drive(key string) string {
	e.t.Helper()
	id, _, err := e.store.UpsertDevice(key, model.Device{Model: "M " + key, Serial: "SER-" + key, Path: "/dev/" + key,
		Protocol: "NVMe", Kind: "SSD"})
	e.must(err)
	return id
}

func (e *env) snapshot(id string, at time.Time, status model.ReadStatus, m model.Metrics) {
	e.t.Helper()
	e.must(e.store.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: at, Status: status, Metrics: m}, nil, nil))
}

func (e *env) alert(id, rule string, sev alert.Severity, state alert.State) alert.Alert {
	e.t.Helper()
	a := alert.Alert{DeviceID: id, RuleID: rule, Severity: sev, State: state, Message: "pesan " + rule, OpenedAt: t0}
	e.must(e.store.SaveAlert(&a))
	return a
}

// hello returns a nonce of the client and the server's answer to it.
func (e *env) hello() (client, server string) {
	e.t.Helper()
	client = session.Random()
	w := e.do(request("POST", "/api/session/hello", fmt.Sprintf(`{"nonce": %q}`, client)))
	var v struct{ Nonce, Proof string }
	e.must(json.Unmarshal(w.Body.Bytes(), &v))
	if w.Code != 200 || !session.Valid(v.Nonce) || v.Proof != session.Proof(testToken, session.Server, 47800, client, v.Nonce) {
		e.t.Fatalf("hello: %d %s", w.Code, w.Body)
	}
	return client, v.Nonce
}

// open asks for a session.
func (e *env) open(body string) *httptest.ResponseRecorder {
	return e.do(request("POST", "/api/session", body))
}

func proofBody(client, server string) string {
	return fmt.Sprintf(`{"nonce": %q, "proof": %q}`, server, session.Proof(testToken, session.Client, 47800, client, server))
}

func codeBody(code string) string { return fmt.Sprintf(`{"code": %q}`, code) }

// key returns the key of the session that body opens.
func (e *env) key(body string) string {
	e.t.Helper()
	w := e.open(body)
	var v struct {
		Session string
		Expires int `json:"expires_in_seconds"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &v))
	if w.Code != 200 || !session.Valid(v.Session) || v.Expires != 43200 {
		e.t.Fatalf("no session: %d %s", w.Code, w.Body)
	}
	return v.Session
}

// with sends a request without a body that carries key.
func (e *env) with(key, method, target string) *httptest.ResponseRecorder {
	r := request(method, target, "")
	r.Header.Set("Authorization", "Bearer "+key)
	return e.do(r)
}

func (e *env) code() string {
	e.t.Helper()
	return e.json("POST", "/api/session/code", "")["code"].(string)
}

func TestAuthentication(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	proven, fromCode := "Bearer "+e.key(proofBody(e.hello())), "Bearer "+e.key(codeBody(e.code()))
	rating := "/api/drives/" + id + "/rating"
	const body = `{"rating_tbw_bytes": 5}`
	bearer := "Bearer " + testToken
	for _, tc := range []struct {
		name, method, target, host, origin, auth string
		want                                     int
	}{
		{"no credentials", "GET", "/api/drives", testHost, "", "", 401},
		{"unknown path", "GET", "/api/nothing", testHost, "", "", 401},
		{"wrong token", "GET", "/api/drives", testHost, "", "Bearer wrong", 401},
		{"empty token", "GET", "/api/drives", testHost, "", "Bearer ", 401},
		{"other scheme", "GET", "/api/drives", testHost, "", "Basic " + testToken, 401},
		{"token in the URL", "GET", "/api/drives?token=" + testToken, testHost, "", "", 401},
		{"token", "GET", "/api/drives", testHost, "", bearer, 200},
		{"token, localhost", "GET", "/api/drives", "localhost:47800", "", bearer, 200},
		{"token, own origin", "GET", "/api/drives", testHost, testOrigin, bearer, 200},
		{"session from a proof", "GET", "/api/drives", testHost, "", proven, 200},
		{"session from a code", "GET", "/api/drives", testHost, "", fromCode, 200},

		{"rebound host", "GET", "/api/drives", "evil.test", "", bearer, 403},
		{"rebound host with port", "GET", "/api/drives", "evil.test:47800", "", bearer, 403},
		{"host without port", "GET", "/api/drives", "127.0.0.1", "", bearer, 403},
		{"other port", "GET", "/api/drives", "127.0.0.1:80", "", bearer, 403},
		{"empty host", "GET", "/api/drives", "", "", bearer, 403},
		{"foreign origin", "GET", "/api/drives", testHost, "http://evil.test", bearer, 403},
		{"null origin", "GET", "/api/drives", testHost, "null", bearer, 403},
		{"origin on another port", "GET", "/api/drives", testHost, "http://127.0.0.1:3000", fromCode, 403},
		{"https origin", "GET", "/api/drives", testHost, "https://" + testHost, bearer, 403},
		{"origin is the other local name", "GET", "/api/drives", testHost, "http://localhost:47800", bearer, 403},
		{"preflight", "OPTIONS", rating, testHost, "http://evil.test", "", 403},

		{"write with token", "PUT", rating, testHost, "", bearer, 200},
		{"write with session and origin", "PUT", rating, testHost, testOrigin, fromCode, 200},
		{"write with session, no origin", "PUT", rating, testHost, "", fromCode, 200},
		{"write with session, foreign origin", "PUT", rating, testHost, "http://evil.test", fromCode, 403},
		{"new code with a session from a proof", "POST", "/api/session/code", testHost, "", proven, 200},
		{"new code with a session from a code", "POST", "/api/session/code", testHost, testOrigin, fromCode, 403},
		{"old session address", "GET", "/session?code=" + e.code(), testHost, "", "", 404},
		{"hello, rebound host", "POST", "/api/session/hello", "evil.test", "", "", 403},
		{"hello, foreign origin", "POST", "/api/session/hello", testHost, "http://evil.test", "", 403},
		{"session, rebound host", "POST", "/api/session", "evil.test", "", "", 403},
		{"session, foreign origin", "POST", "/api/session", testHost, "http://evil.test", "", 403},
		{"session with another method", "GET", "/api/session", testHost, "", "", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(tc.method, tc.target, body)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			w := e.do(r)
			if w.Code != tc.want {
				t.Errorf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			for name := range w.Header() {
				if strings.HasPrefix(name, "Access-Control-") || name == "Set-Cookie" {
					t.Errorf("header %s", name)
				}
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("headers %v", w.Header())
			}
			var v map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || (w.Code != 200) != (v["error"] != nil) {
				t.Errorf("body %q: %v", w.Body, err)
			}
		})
	}
}

func TestTwoOriginsAreRejected(t *testing.T) {
	e := newEnv(t)
	r := request("GET", "/api/drives", "")
	r.Header["Origin"] = []string{testOrigin, "http://evil.test"}
	r.Header.Set("Authorization", "Bearer "+testToken)
	if w := e.do(r); w.Code != 403 {
		t.Errorf("status %d", w.Code)
	}
}

func TestEmptyTokenAuthenticatesNobody(t *testing.T) {
	e := newEnv(t)
	h := New(Deps{Store: e.store, Port: 47800, DataDir: e.dir})
	for _, auth := range []string{"", "Bearer", "Bearer "} {
		r := request("GET", "/api/drives", "")
		r.Header["Authorization"] = []string{auth}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%q: status %d", auth, w.Code)
		}
	}
	// Anyone can compute a proof with an empty token.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request("POST", "/api/session/hello", fmt.Sprintf(`{"nonce": %q}`, session.Random())))
	if w.Code != 401 {
		t.Errorf("hello: status %d", w.Code)
	}
}

func TestSessionFromProof(t *testing.T) {
	e := newEnv(t)
	client, server := e.hello()
	key := e.key(proofBody(client, server))
	if w := e.with(key, "GET", "/api/drives"); w.Code != 200 {
		t.Errorf("session: %d", w.Code)
	}
	if w := e.open(proofBody(client, server)); w.Code != 401 {
		t.Errorf("nonce used twice: %d", w.Code)
	}

	client, server = e.hello()
	reflected := fmt.Sprintf(`{"nonce": %q, "proof": %q}`, server, session.Proof(testToken, session.Server, 47800, client, server))
	if w := e.open(reflected); w.Code != 401 {
		t.Errorf("the server's own proof: %d", w.Code)
	}
	if w := e.open(proofBody(client, server)); w.Code != 401 {
		t.Errorf("nonce after a wrong proof: %d", w.Code)
	}

	client, server = e.hello()
	if w := e.open(proofBody(client, session.Random())); w.Code != 401 {
		t.Errorf("unknown nonce: %d", w.Code)
	}
	if w := e.open(proofBody(session.Random(), server)); w.Code != 401 {
		t.Errorf("nonce of another client: %d", w.Code)
	}
}

func TestNonceExpires(t *testing.T) {
	e := newEnv(t)
	inTimeC, inTimeS := e.hello()
	lateC, lateS := e.hello()
	e.now = e.now.Add(59 * time.Second)
	e.key(proofBody(inTimeC, inTimeS))
	e.now = e.now.Add(2 * time.Second)
	if w := e.open(proofBody(lateC, lateS)); w.Code != 401 {
		t.Errorf("after 61 s: %d", w.Code)
	}
}

func TestOldestNonceIsDropped(t *testing.T) {
	e := newEnv(t)
	firstC, firstS := e.hello()
	secondC, secondS := e.hello()
	for range 63 {
		e.hello()
	}
	if w := e.open(proofBody(firstC, firstS)); w.Code != 401 {
		t.Errorf("first of 65: %d", w.Code)
	}
	e.key(proofBody(secondC, secondS))
}

func TestSessionFromCode(t *testing.T) {
	e := newEnv(t)
	code := e.code()
	key := e.key(codeBody(code))
	if key == code || key == testToken {
		t.Error("the session key is not new")
	}
	for _, bad := range []string{code, "", "x", testToken, key} {
		if w := e.open(codeBody(bad)); w.Code != 401 {
			t.Errorf("code %q: %d", bad, w.Code)
		}
	}
	late, inTime := e.code(), e.code()
	e.now = e.now.Add(59 * time.Second)
	e.key(codeBody(inTime))
	e.now = e.now.Add(time.Second)
	if w := e.open(codeBody(late)); w.Code != 401 {
		t.Errorf("after 60 s: %d", w.Code)
	}
}

func TestSessionLastsTwelveHours(t *testing.T) {
	e := newEnv(t)
	for _, key := range []string{e.key(proofBody(e.hello())), e.key(codeBody(e.code()))} {
		start := e.now
		e.now = start.Add(12*time.Hour - time.Second)
		if w := e.with(key, "GET", "/api/drives"); w.Code != 200 {
			t.Errorf("before the end: %d", w.Code)
		}
		e.now = start.Add(12 * time.Hour) // the use just before does not extend it
		if w := e.with(key, "GET", "/api/drives"); w.Code != 401 {
			t.Errorf("after 12 hours: %d", w.Code)
		}
		e.now = start
	}
}

func TestCookieIsIgnored(t *testing.T) {
	e := newEnv(t)
	for _, value := range []string{e.key(proofBody(e.hello())), testToken} {
		r := request("GET", "/api/drives", "")
		r.Header.Set("Origin", testOrigin)
		r.AddCookie(&http.Cookie{Name: "sentinel_session", Value: value})
		if w := e.do(r); w.Code != 401 {
			t.Errorf("status %d", w.Code)
		}
	}
}

func TestSessionRequestsAreStrict(t *testing.T) {
	e := newEnv(t)
	valid := session.Random()
	for _, body := range []string{``, `null`, `{}`, `[]`, `{"nonce": null}`, `{"nonce": ""}`, `{"nonce": "x"}`,
		fmt.Sprintf(`{"nonce": %q}`, valid[:42]), fmt.Sprintf(`{"nonce": %q}`, valid+"="),
		fmt.Sprintf(`{"nonce": %q}`, valid+"\n"), fmt.Sprintf(`{"nonce": %q, "x": 1}`, valid)} {
		if w := e.do(request("POST", "/api/session/hello", body)); w.Code != 400 {
			t.Errorf("hello %q: %d", body, w.Code)
		}
	}

	client, server := e.hello()
	code, proof := e.code(), proofBody(client, server)
	both := strings.TrimSuffix(proof, "}")
	for _, body := range []string{``, `null`, `{}`, `[]`, `{"code": null}`, `{"code": 1}`,
		fmt.Sprintf(`{"nonce": %q}`, server), `{"proof": "x"}`, fmt.Sprintf(`{"nonce": %q, "proof": null}`, server),
		both + fmt.Sprintf(`, "code": %q}`, code), both + `, "code": null}`,
		fmt.Sprintf(`{"code": %q, "nonce": null}`, code), fmt.Sprintf(`{"code": %q, "x": 1}`, code)} {
		if w := e.open(body); w.Code != 400 {
			t.Errorf("session %q: %d", body, w.Code)
		}
	}
	// None of them used the nonce or the code up.
	e.key(proof)
	e.key(codeBody(code))

	large := `{"code": "x"` + strings.Repeat(" ", maxBody) + `}`
	for _, target := range []string{"/api/session/hello", "/api/session"} {
		r := request("POST", target, large)
		r.ContentLength = -1 // chunked
		if w := e.do(r); w.Code != 413 {
			t.Errorf("large body to %s: %d", target, w.Code)
		}
	}
}

func TestDriveWithoutDataIsNull(t *testing.T) {
	e := newEnv(t)
	id, _, err := e.store.UpsertDevice("k", model.Device{Path: "/dev/x"})
	e.must(err)
	list := e.json("GET", "/api/drives", "")["drives"].([]any)
	d := list[0].(map[string]any)
	if len(list) != 1 || d["id"] != id || d["status"] != "unknown" || d["kind"] != "unknown" || d["stale"] != true {
		t.Errorf("drive %v", d)
	}
	for _, k := range []string{"model", "score", "confidence", "temperature_c", "last_read_at", "last_status"} {
		if v, ok := d[k]; !ok || v != nil {
			t.Errorf("%s = %v, %v", k, v, ok)
		}
	}
	detail := e.json("GET", "/api/drives/"+id, "")
	for _, k := range []string{"assessment", "metrics", "temperature_limits"} {
		if v, ok := detail[k]; !ok || v != nil {
			t.Errorf("%s = %v, %v", k, v, ok)
		}
	}
	device := detail["device"].(map[string]any)
	for _, k := range []string{"serial", "capacity_bytes", "rating_tbw_bytes"} {
		if v, ok := device[k]; !ok || v != nil {
			t.Errorf("%s = %v, %v", k, v, ok)
		}
	}
}

func TestDriveDetail(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	e.snapshot(id, t0.Add(-20*time.Minute), "ok", model.Metrics{TemperatureC: model.Ptr(40), MediaErrors: model.Ptr[uint64](0)})
	e.must(e.store.SaveAssessment(id, t0.Add(-20*time.Minute), scoring.Assessment{Score: model.Ptr(10), Status: "critical",
		Confidence: "medium", RulesetVersion: "v",
		Reasons: []scoring.Reason{{RuleID: "smart_failed", Message: "gagal", Cap: model.Ptr(10)}, {RuleID: "media_errors", Message: "m", Penalty: 10}},
		Wear:    scoring.WearEstimate{Reason: "belum cukup"}}))
	e.snapshot(id, t0.Add(-5*time.Minute), "standby", model.Metrics{})

	d := e.json("GET", "/api/drives", "")["drives"].([]any)[0].(map[string]any)
	if d["score"] != 10.0 || d["status"] != "critical" || d["confidence"] != "medium" || d["temperature_c"] != 40.0 ||
		d["last_read_at"] != "2026-03-10T07:40:00Z" || d["last_status"] != "standby" || d["stale"] != false {
		t.Errorf("drive %v", d)
	}
	detail := e.json("GET", "/api/drives/"+id, "")
	if s := detail["device"].(map[string]any)["serial"]; s != "SER-a" {
		t.Errorf("serial %v", s)
	}
	m := detail["metrics"].(map[string]any)
	if m["temperature_c"] != 40.0 || m["media_errors"] != 0.0 {
		t.Errorf("metrics %v", m)
	}
	for _, k := range []string{"percentage_used", "bytes_written", "smart_passed", "critical_warning", "pending_sectors"} {
		if v, ok := m[k]; !ok || v != nil {
			t.Errorf("%s = %v, %v", k, v, ok)
		}
	}
	a := detail["assessment"].(map[string]any)
	reasons := a["reasons"].([]any)
	first, second := reasons[0].(map[string]any), reasons[1].(map[string]any)
	if first["cap"] != 10.0 || first["penalty"] != nil || second["cap"] != nil || second["penalty"] != 10.0 {
		t.Errorf("reasons %v", reasons)
	}
	wear := a["wear"].(map[string]any)
	if wear["available"] != false || wear["min_days"] != nil || wear["max_days"] != nil || wear["reason"] != "belum cukup" {
		t.Errorf("wear %v", wear)
	}

	// The stored assessment was fresh then, but nothing was read for a day since.
	e.now = t0.Add(24 * time.Hour)
	if d := e.json("GET", "/api/drives/"+id, ""); d["assessment"].(map[string]any)["stale"] != true {
		t.Error("an old reading is not stale")
	}
	for _, target := range []string{"/api/drives/none", "/api/drives/none/history?range=all", "/api/drives/..%2f..%2fx"} {
		e.call(404, "GET", target, "")
	}
	e.call(404, "PUT", "/api/drives/none/rating", `{"rating_tbw_bytes": 1}`)
}

// The answer must agree with scoring, which keeps the last limits a drive reported.
func TestTemperatureLimits(t *testing.T) {
	p := model.Ptr[int]
	limits := func(warn, crit *int) model.Metrics { return model.Metrics{TempWarnC: warn, TempCritC: crit} }
	for name, c := range map[string]struct {
		kind     model.Kind
		readings []model.Metrics
		want     string
	}{
		"reported":         {"SSD", []model.Metrics{limits(p(65), p(75))}, "map[crit_c:75 crit_default:false default:false warn_c:65]"},
		"default of a HDD": {"HDD", []model.Metrics{{}}, "map[crit_c:60 crit_default:true default:true warn_c:50]"},
		"unknown kind":     {"unknown", []model.Metrics{{}}, "map[crit_c:80 crit_default:true default:true warn_c:70]"},
		"0 is no limit":    {"SSD", []model.Metrics{limits(p(0), p(75))}, "map[crit_c:75 crit_default:false default:true warn_c:70]"},
		"no longer reported": {"SSD", []model.Metrics{limits(p(60), p(68)), limits(nil, p(66)), {}},
			"map[crit_c:66 crit_default:false default:false warn_c:60]"},
	} {
		e := newEnv(t)
		id, _, err := e.store.UpsertDevice("k", model.Device{Kind: c.kind})
		e.must(err)
		for i, m := range c.readings {
			e.snapshot(id, t0.Add(time.Duration(i-10)*time.Minute), "ok", m)
		}
		e.snapshot(id, t0, "failed", model.Metrics{})
		if got := fmt.Sprint(e.json("GET", "/api/drives/"+id, "")["temperature_limits"]); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestHistory(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	points := func(query string) []any {
		t.Helper()
		return e.json("GET", "/api/drives/"+id+"/history"+query, "")["points"].([]any)
	}
	if p := points("?range=all"); p == nil || len(p) != 0 {
		t.Errorf("empty history: %v", p)
	}
	const n = 5000
	for i := range n {
		e.snapshot(id, t0.Add(-time.Duration(n-1-i)*15*time.Minute), "ok", model.Metrics{TemperatureC: model.Ptr(i)})
	}
	all := points("?range=all")
	if len(all) > 2000 || len(all) < 1000 {
		t.Errorf("%d points", len(all))
	}
	last := all[len(all)-1].(map[string]any)
	if last["temperature_c"] != n-1.0 || last["taken_at"] != "2026-03-10T08:00:00Z" {
		t.Errorf("last point %v", last)
	}
	for _, k := range []string{"bytes_written", "percentage_used", "media_errors", "pending_sectors", "crc_errors"} {
		if v, ok := last[k]; !ok || v != nil {
			t.Errorf("%s = %v, %v", k, v, ok)
		}
	}
	if d, w := len(points("?range=24h")), len(points("?range=7d")); d != 97 || w != 673 {
		t.Errorf("24h: %d, 7d: %d", d, w)
	}
	if m := len(points("?range=30d")); m > 2000 || m < 1000 {
		t.Errorf("30d: %d", m)
	}
	for _, q := range []string{"", "?range=abc", "?range=", "?range=24H"} {
		e.call(400, "GET", "/api/drives/"+id+"/history"+q, "")
	}
}

func TestRating(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	target := "/api/drives/" + id + "/rating"
	stored := func() any {
		return e.json("GET", "/api/drives/"+id, "")["device"].(map[string]any)["rating_tbw_bytes"]
	}
	e.call(200, "PUT", target, `{"rating_tbw_bytes": 600000000000000}`)
	for _, body := range []string{`{"rating_tbw_bytes": -1}`, `{"rating_tbw_bytes": 0}`, `{"rating_tbw_bytes": 1.5}`,
		`{"rating_tbw_bytes": "5"}`, `{}`, `null`, ``, `[]`, `{"rating_tbw_bytes": 1, "path": "/dev/sda"}`,
		`{"rating_tbw_bytes": 1} {}`, `{"rating_tbw_bytes": 1}x`} {
		e.call(400, "PUT", target, body)
	}
	if got := stored(); got != 6e14 {
		t.Errorf("rating %v", got)
	}
	e.call(200, "PUT", target, `{"rating_tbw_bytes": null}`)
	if got := stored(); got != nil {
		t.Errorf("rating %v after null", got)
	}
}

func TestLargeBody(t *testing.T) {
	e := newEnv(t)
	body := `{"rating_tbw_bytes": 1` + strings.Repeat(" ", maxBody) + `}`
	e.call(413, "PUT", "/api/drives/"+e.drive("a")+"/rating", body)
	r := request("PUT", "/api/settings", body)
	r.ContentLength = -1 // chunked
	r.Header.Set("Authorization", "Bearer "+testToken)
	if w := e.do(r); w.Code != 413 {
		t.Errorf("chunked: %d", w.Code)
	}
}

func TestAlerts(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	first := e.alert(id, "a", alert.Critical, "open")
	e.alert(id, "b", alert.Warning, "open")
	e.alert(id, "c", alert.Info, "resolved")
	rules := func(query string) string {
		t.Helper()
		var out []string
		for _, a := range e.json("GET", "/api/alerts"+query, "")["alerts"].([]any) {
			out = append(out, a.(map[string]any)["rule_id"].(string))
		}
		return strings.Join(out, "")
	}
	for query, want := range map[string]string{"": "cba", "?limit=2": "cb", "?state=open": "ba", "?severity=critical": "a",
		"?state=open&severity=warning&limit=500": "b", "?state=acknowledged": ""} {
		if got := rules(query); got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
	for _, q := range []string{"?state=x", "?severity=3", "?limit=0", "?limit=501", "?limit=-1", "?limit=x"} {
		e.call(400, "GET", "/api/alerts"+q, "")
	}
	a := e.json("GET", "/api/alerts?severity=critical", "")["alerts"].([]any)[0].(map[string]any)
	if a["severity"] != "critical" || a["resolved_at"] != nil || a["device_id"] != id || a["opened_at"] != "2026-03-10T08:00:00Z" {
		t.Errorf("alert %v", a)
	}

	ack := fmt.Sprintf("/api/alerts/%d/ack", first.ID)
	e.call(200, "POST", ack, "")
	if got := rules("?state=acknowledged"); got != "a" {
		t.Errorf("acknowledged: %q", got)
	}
	e.call(409, "POST", ack, "")
	e.call(404, "POST", "/api/alerts/999/ack", "")
	e.call(404, "POST", "/api/alerts/x/ack", "")

	for i := range 101 {
		e.alert(id, fmt.Sprint("n", i), alert.Warning, "open")
	}
	if n := len(e.json("GET", "/api/alerts", "")["alerts"].([]any)); n != 100 {
		t.Errorf("default limit gave %d", n)
	}
}

func TestNotifications(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	for _, rule := range []string{"a", "b"} {
		a := alert.Alert{DeviceID: id, RuleID: rule, Severity: alert.Critical, State: "open", Message: "m", OpenedAt: t0}
		e.must(e.store.SaveAlertAndQueue(&a, []string{"webhook", "desktop"}, t0))
	}
	all := e.json("GET", "/api/notifications", "")["notifications"].([]any)
	if len(all) != 2 {
		t.Fatalf("got %v", all)
	}
	n := all[0].(map[string]any)
	if n["rule_id"] != "a" || n["device_model"] != "M a" || n["severity"] != "critical" {
		t.Errorf("notification %v", n)
	}
	rest := e.json("GET", fmt.Sprintf("/api/notifications?after=%v", n["id"]), "")["notifications"].([]any)
	if len(rest) != 1 || rest[0].(map[string]any)["rule_id"] != "b" {
		t.Errorf("after the first: %v", rest)
	}
	for _, q := range []string{"?after=x", "?after=-1"} {
		e.call(400, "GET", "/api/notifications"+q, "")
	}
}

// useSeal replaces the platform's sealing. Sealed text does not contain the plain
// text on any OS, and breaking it makes every Unseal fail.
func useSeal(t *testing.T) (breakUnseal func()) {
	oldSeal, oldUnseal := seal, unseal
	t.Cleanup(func() { seal, unseal = oldSeal, oldUnseal })
	flip := func(b []byte) ([]byte, error) {
		b = bytes.Clone(b)
		for i := range b {
			b[i] ^= 0xff
		}
		return b, nil
	}
	seal, unseal = flip, flip
	return func() { unseal = func([]byte) ([]byte, error) { return nil, errors.New("other account") } }
}

func (e *env) webhook() (url, secret string) {
	e.t.Helper()
	c, err := config.Load(e.dir)
	e.must(err)
	u, err := unseal(c.WebhookURL)
	e.must(err)
	s, err := unseal(c.WebhookSecret)
	e.must(err)
	return string(u), string(s)
}

func (e *env) configFile() string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "config.json"))
	return string(b)
}

func TestSettings(t *testing.T) {
	useSeal(t)
	e := newEnv(t)
	configured := func(v map[string]any) any { return v["webhook"].(map[string]any)["configured"] }
	v := e.json("GET", "/api/settings", "")
	if v["interval_minutes"] != 15.0 || configured(v) != false {
		t.Errorf("defaults %v", v)
	}
	set := func(url, secret string) string {
		return fmt.Sprintf(`{"webhook_url": %q, "webhook_secret": %q}`, url, secret)
	}

	// Refused, with nothing stored.
	for _, body := range []string{
		`{"interval_minutes": 0}`, `{"interval_minutes": 1441}`, `{"interval_minutes": null}`, `{"interval_minutes": "5"}`,
		`{"smartctl": "/tmp/x"}`, `{"port": 1}`, `{"webhook_url": null}`, `{"webhook_secret": null}`,
		`{"webhook_url": "` + hookURL + `"}`, `{"webhook_secret": "` + hookSecret + `"}`,
		set("https://a.test/"+strings.Repeat("u", maxURL), hookSecret), set(hookURL, strings.Repeat("s", maxSecret+1)),
		set(hookURL, ""), set(hookURL, strings.Repeat(" ", 20)), set(hookURL, hookSecret[1:]), set("", hookSecret), set("http://example.test/"+hookSecret, hookSecret),
		set("://"+hookSecret, hookSecret), "{\"webhook_url\": \"" + hookURL + "\", \"webhook_secret\": \"\xff" + hookSecret + "\"}",
	} {
		w := e.call(400, "PUT", "/api/settings", body)
		if s := w.Body.String(); strings.Contains(s, hookSecret) || strings.Contains(s, hookURL) {
			t.Errorf("answer to %s: %s", body, s)
		}
	}
	if e.configFile() != "" || e.changed != 0 {
		t.Fatalf("changed %d, config %s", e.changed, e.configFile())
	}

	v = e.json("PUT", "/api/settings", set(hookURL, hookSecret))
	if u, s := e.webhook(); configured(v) != true || u != hookURL || s != hookSecret || e.changed != 1 {
		t.Errorf("answer %v, stored %q %q, changed %d", v, u, s, e.changed)
	}
	// Other fields leave the webhook alone, and the stored secret is never used
	// for another URL.
	e.call(200, "PUT", "/api/settings", `{"interval_minutes": 30}`)
	for _, u := range []string{"https://other.test/", hookURL} {
		e.call(400, "PUT", "/api/settings", fmt.Sprintf(`{"webhook_url": %q}`, u))
	}
	if u, s := e.webhook(); u != hookURL || s != hookSecret {
		t.Errorf("stored %q %q", u, s)
	}
	e.call(200, "PUT", "/api/settings", `{"webhook_secret": "new-secret-012345"}`)
	if u, s := e.webhook(); u != hookURL || s != "new-secret-012345" {
		t.Errorf("stored %q %q", u, s)
	}
	long, longSecret := "https://a.test/"+strings.Repeat("u", maxURL-15), strings.Repeat("s", maxSecret)
	e.call(200, "PUT", "/api/settings", set(long, longSecret))
	if u, s := e.webhook(); u != long || s != longSecret {
		t.Error("values of the greatest length were not stored")
	}
	e.json("PUT", "/api/settings", set(hookURL, hookSecret))
	body := e.call(200, "GET", "/api/settings", "").Body.String()
	for _, hidden := range []string{hookURL, hookSecret, "hooks.example.test"} {
		if strings.Contains(body, hidden) {
			t.Errorf("GET shows %q: %s", hidden, body)
		}
	}
	v = e.json("GET", "/api/settings", "")
	if v["interval_minutes"] != 30.0 || configured(v) != true {
		t.Errorf("settings %v", v)
	}

	// Nothing to change: no new file, no backup, no reload.
	before, changed := e.configFile(), e.changed
	e.call(200, "PUT", "/api/settings", `{}`)
	e.call(200, "PUT", "/api/settings", `{"interval_minutes": 30}`)
	if e.configFile() != before || e.changed != changed {
		t.Error("an unchanged setting was saved")
	}

	v = e.json("PUT", "/api/settings", `{"webhook_url": ""}`)
	if u, s := e.webhook(); configured(v) != false || u != "" || s != "" {
		t.Errorf("after disabling: %v, %q %q", v, u, s)
	}
	e.call(400, "PUT", "/api/settings", `{"webhook_url": "`+hookURL+`"}`) // the secret is gone too
}

func TestSettingsWhenSecretsCannotBeOpened(t *testing.T) {
	breakUnseal := useSeal(t)
	e := newEnv(t)
	full := fmt.Sprintf(`{"webhook_url": %q, "webhook_secret": %q}`, hookURL, hookSecret)
	e.call(200, "PUT", "/api/settings", full)
	stored, err := config.Load(e.dir)
	e.must(err)
	breakUnseal()

	hook := e.json("GET", "/api/settings", "")["webhook"].(map[string]any)
	if msg, _ := hook["error"].(string); hook["configured"] != true || msg == "" {
		t.Errorf("webhook %v", hook)
	}
	before := e.configFile()
	for _, body := range []string{`{"webhook_secret": "new-secret-012345"}`,
		`{"interval_minutes": 20, "webhook_secret": "new-secret-012345"}`} {
		e.call(409, "PUT", "/api/settings", body)
	}
	if e.configFile() != before {
		t.Error("a refused change was saved")
	}
	e.call(200, "PUT", "/api/settings", `{"interval_minutes": 20}`)
	got, err := config.Load(e.dir)
	e.must(err)
	if got.IntervalMinutes != 20 || !bytes.Equal(got.WebhookURL, stored.WebhookURL) || !bytes.Equal(got.WebhookSecret, stored.WebhookSecret) {
		t.Errorf("stored secrets changed: %+v", got)
	}
	// Entering both again repairs it.
	e.call(200, "PUT", "/api/settings", full)
}

func TestBrokenConfigIsNotReplaced(t *testing.T) {
	e := newEnv(t)
	const broken = `{"webhook_url": "leak-me`
	e.must(os.WriteFile(filepath.Join(e.dir, "config.json"), []byte(broken), 0o600))
	for _, method := range []string{"GET", "PUT"} {
		if w := e.call(500, method, "/api/settings", `{"interval_minutes": 5}`); strings.Contains(w.Body.String(), "leak-me") {
			t.Errorf("%s: %s", method, w.Body)
		}
	}
	if e.configFile() != broken || e.changed != 0 || len(e.errs) == 0 {
		t.Errorf("config %q, changed %d, errors %v", e.configFile(), e.changed, e.errs)
	}
}

// On Windows a reader that has the file open makes the rename of Save fail.
func TestSettingsConcurrently(t *testing.T) {
	e := newEnv(t)
	done := make(chan string)
	const n = 24
	for i := range n {
		go func() {
			method, body := "GET", ""
			if i%3 == 0 {
				method, body = "PUT", fmt.Sprintf(`{"interval_minutes": %d}`, i+1)
			}
			r := request(method, "/api/settings", body)
			r.Header.Set("Authorization", "Bearer "+testToken)
			if w := e.do(r); w.Code != 200 {
				done <- fmt.Sprint(method, w.Code, w.Body)
				return
			}
			done <- ""
		}()
	}
	for range n {
		if msg := <-done; msg != "" {
			t.Error(msg)
		}
	}
}

func TestDatabaseErrorIsNotShown(t *testing.T) {
	e := newEnv(t)
	e.store.Close()
	w := e.call(500, "GET", "/api/drives", "")
	if strings.Contains(w.Body.String(), "sql") || len(e.errs) != 1 {
		t.Errorf("body %s, errors %v", w.Body, e.errs)
	}
}

func TestHistoryRunsOneAtATime(t *testing.T) {
	e := newEnv(t)
	id := e.drive("a")
	var running, most atomic.Int32
	entered, release := make(chan struct{}, 4), make(chan struct{})
	old := sampled
	t.Cleanup(func() { sampled = old })
	sampled = func(s *store.Store, ctx context.Context, id string, since, until time.Time, limit int) ([]model.Snapshot, error) {
		most.Store(max(most.Load(), running.Add(1)))
		defer running.Add(-1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return old(s, ctx, id, since, until, limit)
	}
	get := func(ctx context.Context) <-chan int {
		r := request("GET", "/api/drives/"+id+"/history?range=all", "").WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+testToken)
		code := make(chan int, 1)
		go func() { code <- e.do(r).Code }()
		return code
	}

	// A client that leaves ends its query and lets the next one in.
	ctx, cancel := context.WithCancel(context.Background())
	first := get(ctx)
	<-entered
	waiting, leave := context.WithCancel(context.Background())
	second, third := get(waiting), get(context.Background())
	leave()
	if code := <-second; code != 503 {
		t.Errorf("left while waiting: %d", code)
	}
	select {
	case <-entered:
		t.Error("two queries at once")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if code := <-first; code != 503 {
		t.Errorf("left while reading: %d", code)
	}
	<-entered
	close(release)
	if code := <-third; code != 200 {
		t.Errorf("third: %d", code)
	}
	if most.Load() != 1 || len(e.errs) != 0 {
		t.Errorf("%d at once, errors %v", most.Load(), e.errs)
	}
}

func TestTokenIsSharedAgainWhenItExists(t *testing.T) {
	old := share
	t.Cleanup(func() { share = old })
	calls := 0
	share = func(f *os.File, dir string) error { calls++; return old(f, dir) }
	dir := t.TempDir()
	for want := 1; want <= 2; want++ {
		if _, err := EnsureToken(dir); err != nil || calls != want {
			t.Errorf("shared %d times, want %d: %v", calls, want, err)
		}
	}
	share = func(*os.File, string) error { return errors.New("refused") }
	if _, err := EnsureToken(dir); err == nil {
		t.Error("a token that cannot be shared was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, session.TokenFile)); err != nil {
		t.Errorf("the existing token is gone: %v", err)
	}
}

func TestEnsureToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api.token")
	token, err := EnsureToken(dir)
	if err != nil || len(token) != 43 {
		t.Fatalf("token of %d characters, %v", len(token), err)
	}
	if again, err := EnsureToken(dir); err != nil || again != token {
		t.Errorf("second call: same %v, %v", again == token, err)
	}
	if other, err := EnsureToken(t.TempDir()); err != nil || other == token {
		t.Errorf("another folder: same %v, %v", other == token, err)
	}
	// An editor may add a line break.
	if err := os.WriteFile(path, []byte(token+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, err := EnsureToken(dir); err != nil || again != token {
		t.Errorf("with a line break: %v", err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("!", 43)} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureToken(dir); err == nil || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("%q: %v", bad, err)
		}
		if got, _ := os.ReadFile(path); string(got) != bad {
			t.Errorf("%q was replaced", bad)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("files %v, %v", entries, err)
	}
}

func TestStatus(t *testing.T) {
	e := newEnv(t)
	e.now = t0.Add(time.Hour) // started_at stays when the handler was made
	got := e.json("GET", "/api/status", "")
	if len(got) != 2 || got["version"] != version.Version || got["started_at"] != "2026-03-10T08:00:00Z" {
		t.Errorf("status %v", got)
	}
	if w := e.do(request("GET", "/api/status", "")); w.Code != 401 {
		t.Errorf("without credentials: %d", w.Code)
	}

	h := New(Deps{Token: testToken, Port: 47800, Now: func() time.Time { return t0.In(time.FixedZone("WIB", 7*3600)) }})
	r := request("GET", "/api/status", "")
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"2026-03-10T08:00:00Z"`) {
		t.Errorf("not UTC: %s", w.Body)
	}
}

func TestNotificationsReportTheLatestID(t *testing.T) {
	e := newEnv(t)
	database, err := e.store.DatabaseID()
	e.must(err)
	check := func(query string, listed int, latest float64) {
		t.Helper()
		got := e.json("GET", "/api/notifications"+query, "")
		if list := got["notifications"].([]any); len(list) != listed || got["latest_id"] != latest || got["database_id"] != database {
			t.Errorf("%q: %v", query, got)
		}
	}
	check("", 0, 0)

	id := e.drive("a")
	for _, rule := range []string{"r1", "r2", "r3"} {
		a := alert.Alert{DeviceID: id, RuleID: rule, Severity: alert.Warning, State: "open", OpenedAt: t0}
		e.must(e.store.SaveAlertAndQueue(&a, []string{"desktop"}, t0))
	}
	other := alert.Alert{DeviceID: id, RuleID: "w", Severity: alert.Warning, State: "open", OpenedAt: t0}
	e.must(e.store.SaveAlertAndQueue(&other, []string{"webhook"}, t0))
	check("", 3, 3)
	check("?after=99", 0, 3)
}
