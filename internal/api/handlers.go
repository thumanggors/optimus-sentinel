// Package api serves the dashboard, the stored data and the settings over HTTP to
// programs and pages on this machine. The service behind it runs as SYSTEM or root,
// so no request is trusted, and none can name a program, a device or a file.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/store"
	"optimus-sentinel/internal/version"
)

const (
	maxBody          = 64 << 10
	maxPoints        = 2000
	defaultAlerts    = 100
	maxAlerts        = 500
	maxNotifications = 100
	maxURL           = 2048 // bytes
	minSecret        = 16   // bytes
	maxSecret        = 512  // bytes
	staleAfter       = 24 * time.Hour
)

// Replaced in tests.
var (
	seal, unseal = platform.Seal, platform.Unseal
	sampled      = (*store.Store).Sampled
)

type Deps struct {
	Store   *store.Store
	Token   string // from EnsureToken; empty lets nobody in
	Port    int    // the port that clients connect to
	DataDir string // holds config.json
	// ConfigChanged, if set, is called after new settings were saved. The API does
	// not touch config.json until it returns, so it can load the file. It must not
	// wait for a request to the API.
	ConfigChanged func()
	Now           func() time.Time // nil = time.Now
	// OnError, if set, receives the cause of each answer with status 500. It may be
	// called concurrently.
	OnError func(error)
}

type server struct {
	Deps
	guard    *guard
	started  time.Time
	configMu sync.Mutex // held while config.json is read or written
	// Holds a value while history is read. That can take long, and the database
	// serves one query at a time, those of the monitoring included.
	historySlot chan struct{}
}

// New returns the handler of the API. It checks the Host header, but binding to
// 127.0.0.1 and setting timeouts are up to the server that uses it.
func New(d Deps) http.Handler {
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &server{Deps: d, guard: newGuard(d.Token, d.Port, d.Now), started: d.Now().UTC(),
		historySlot: make(chan struct{}, 1)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/drives", s.drives)
	mux.HandleFunc("GET /api/drives/{id}", s.drive)
	mux.HandleFunc("GET /api/drives/{id}/history", s.history)
	mux.HandleFunc("PUT /api/drives/{id}/rating", s.setRating)
	mux.HandleFunc("GET /api/alerts", s.alerts)
	mux.HandleFunc("POST /api/alerts/{id}/ack", s.acknowledge)
	mux.HandleFunc("GET /api/notifications", s.notifications)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PUT /api/settings", s.setSettings)
	mux.HandleFunc("POST /api/session/hello", s.hello)
	mux.HandleFunc("POST /api/session", s.openSession)
	mux.HandleFunc("POST /api/session/code", s.sessionCode)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusNotFound, unknownAddress)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		if !s.guard.local(r) {
			fail(w, http.StatusForbidden, "permintaan ditolak karena Host atau Origin tidak cocok")
			return
		}
		if r.ContentLength > maxBody {
			fail(w, http.StatusRequestEntityTooLarge, tooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			static(w, r)
			return
		}

		// These two are how a client gets its credentials. Without a token, anyone could
		// prove to know it.
		open := s.Token != "" && r.Method == http.MethodPost &&
			(r.URL.Path == "/api/session/hello" || r.URL.Path == "/api/session")
		if !open && s.guard.access(r) == none {
			fail(w, http.StatusUnauthorized, "token atau sesi tidak valid")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	reply(w, statusDTO{Version: version.Version, StartedAt: s.started})
}

func (s *server) drives(w http.ResponseWriter, r *http.Request) {
	devices, err := s.Store.Devices()
	if err != nil {
		s.internal(w, err)
		return
	}
	out := []driveDTO{}
	for _, d := range devices {
		detail, err := s.detail(d.Device)
		if err != nil {
			s.internal(w, err)
			return
		}
		x := driveDTO{ID: d.ID, Model: detail.Device.Model, Kind: d.Kind, Status: "unknown", Stale: true,
			LastReadAt: detail.LastReadAt, LastStatus: detail.LastStatus}
		if a := detail.Assessment; a != nil {
			x.Status, x.Score, x.Confidence, x.Stale = a.Status, a.Score, &a.Confidence, a.Stale
		}
		if m := detail.Metrics; m != nil {
			x.TemperatureC = m.TemperatureC
		}
		out = append(out, x)
	}
	reply(w, map[string]any{"drives": out})
}

func (s *server) drive(w http.ResponseWriter, r *http.Request) {
	d, ok := s.device(w, r)
	if !ok {
		return
	}
	detail, err := s.detail(d)
	if err != nil {
		s.internal(w, err)
		return
	}
	if detail.Metrics != nil {
		reportedWarn, reportedCrit, err := s.Store.ReportedTemperatureLimits(d.ID)
		if err != nil {
			s.internal(w, err)
			return
		}
		warn, crit := scoring.TemperatureLimits(d.Kind, reportedWarn, reportedCrit)
		detail.TemperatureLimits = &temperatureLimitsDTO{WarnC: warn.C, CritC: crit.C, WarnDefault: warn.Default, CritDefault: crit.Default}
	}
	reply(w, detail)
}

// device returns the device in the path, or answers the request.
func (s *server) device(w http.ResponseWriter, r *http.Request) (model.Device, bool) {
	d, ok, err := s.Store.Device(r.PathValue("id"))
	switch {
	case err != nil:
		s.internal(w, err)
	case !ok:
		fail(w, http.StatusNotFound, noDrive)
	}
	return d, ok && err == nil
}

func (s *server) detail(d model.Device) (driveDetailDTO, error) {
	out := driveDetailDTO{Device: toDevice(d)}
	read, last, err := s.Store.LatestSnapshots(d.ID)
	if err != nil {
		return out, err
	}
	if last != nil {
		out.LastStatus = &last.Status
	}
	if read != nil {
		out.LastReadAt, out.Metrics = &read.TakenAt, toMetrics(read.Metrics)
	}
	a, at, ok, err := s.Store.LatestAssessment(d.ID)
	if err != nil || !ok {
		return out, err
	}
	out.Assessment = toAssessment(a, at)
	// It gets old when the drive sleeps or the service was stopped.
	if read == nil || s.Now().Sub(read.TakenAt).Abs() > staleAfter {
		out.Assessment.Stale = true
	}
	return out, nil
}

func (s *server) history(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("range")
	length, ok := map[string]time.Duration{
		"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "all": 0,
	}[name]
	if !ok {
		fail(w, http.StatusBadRequest, "range harus 24h, 7d, 30d, atau all")
		return
	}
	d, ok := s.device(w, r)
	if !ok {
		return
	}
	var since, until time.Time
	if length > 0 {
		until = s.Now()
		since = until.Add(-length)
	}
	select {
	case s.historySlot <- struct{}{}:
	case <-r.Context().Done():
		fail(w, http.StatusServiceUnavailable, stopped)
		return
	}
	snapshots, err := func() ([]model.Snapshot, error) {
		defer func() { <-s.historySlot }()
		return sampled(s.Store, r.Context(), d.ID, since, until, maxPoints)
	}()
	if err != nil && r.Context().Err() != nil {
		fail(w, http.StatusServiceUnavailable, stopped)
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	points := []pointDTO{}
	for _, sn := range snapshots {
		points = append(points, toPoint(sn))
	}
	reply(w, map[string]any{"range": name, "points": points})
}

func (s *server) setRating(w http.ResponseWriter, r *http.Request) {
	var req ratingRequest
	if !decode(w, r, &req) {
		return
	}
	rating := req.RatingTBWBytes
	if !rating.set || !rating.null && rating.value == 0 {
		fail(w, http.StatusBadRequest, "rating_tbw_bytes wajib berupa bilangan bulat di atas 0, atau null untuk mengosongkan")
		return
	}
	var value *uint64
	if !rating.null {
		value = &rating.value
	}
	ok, err := s.Store.SetRating(r.PathValue("id"), value)
	switch {
	case err != nil:
		s.internal(w, err)
	case !ok:
		fail(w, http.StatusNotFound, noDrive)
	default:
		reply(w, map[string]any{"rating_tbw_bytes": value})
	}
}

func (s *server) alerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.AlertFilter{State: alert.State(q.Get("state")), Limit: defaultAlerts}
	switch f.State {
	case "", "open", "acknowledged", "resolved":
	default:
		fail(w, http.StatusBadRequest, "state harus open, acknowledged, atau resolved")
		return
	}
	if name := q.Get("severity"); name != "" {
		for severity, n := range severityNames {
			if n == name {
				f.Severity = severity
			}
		}
		if f.Severity == 0 {
			fail(w, http.StatusBadRequest, "severity harus info, warning, atau critical")
			return
		}
	}
	if text := q.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > maxAlerts {
			fail(w, http.StatusBadRequest, "limit harus antara 1 dan 500")
			return
		}
		f.Limit = n
	}
	found, err := s.Store.Alerts(f)
	if err != nil {
		s.internal(w, err)
		return
	}
	out := []alertDTO{}
	for _, a := range found {
		out = append(out, toAlert(a))
	}
	reply(w, map[string]any{"alerts": out})
}

func (s *server) acknowledge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusNotFound, store.ErrAlertNotFound.Error())
		return
	}
	switch err := s.Store.AcknowledgeAlert(id); {
	case errors.Is(err, store.ErrAlertNotFound):
		fail(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrAlertNotOpen):
		fail(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internal(w, err)
	default:
		reply(w, map[string]any{"id": id, "state": "acknowledged"})
	}
}

func (s *server) notifications(w http.ResponseWriter, r *http.Request) {
	var after int64
	if text := r.URL.Query().Get("after"); text != "" {
		var err error
		if after, err = strconv.ParseInt(text, 10, 64); err != nil || after < 0 {
			fail(w, http.StatusBadRequest, "after harus berupa id notifikasi")
			return
		}
	}
	// database_id and latest_id only show a client that its after belongs to another
	// database, or to a later state of this one. They say nothing about what was sent:
	// the list is capped, so a client goes on after the last id in it.
	database, err := s.Store.DatabaseID()
	if err != nil {
		s.internal(w, err)
		return
	}
	latest, err := s.Store.LatestQueued("desktop")
	if err != nil {
		s.internal(w, err)
		return
	}
	queued, err := s.Store.After("desktop", after, maxNotifications)
	if err != nil {
		s.internal(w, err)
		return
	}
	out := []notificationDTO{}
	models := map[string]string{}
	for _, q := range queued {
		if _, ok := models[q.DeviceID]; !ok {
			d, _, err := s.Store.Device(q.DeviceID)
			if err != nil {
				s.internal(w, err)
				return
			}
			models[q.DeviceID] = d.Model
		}
		out = append(out, toNotification(q, models[q.DeviceID]))
	}
	reply(w, map[string]any{"notifications": out, "latest_id": latest, "database_id": database})
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	c, err := config.Load(s.DataDir)
	if err != nil {
		s.badConfig(w, err)
		return
	}
	reply(w, toSettings(c))
}

func toSettings(c config.Config) settingsDTO {
	out := settingsDTO{IntervalMinutes: c.IntervalMinutes}
	if len(c.WebhookURL) == 0 || len(c.WebhookSecret) == 0 {
		return out
	}
	out.Webhook.Configured = true
	if !opens(c.WebhookURL) || !opens(c.WebhookSecret) {
		out.Webhook.Error = known(cannotOpen)
	}
	return out
}

// opens reports whether this account can read the sealed value. The reason why
// it cannot is always the same, and the value itself is not needed.
func opens(sealed []byte) bool {
	_, err := unseal(sealed)
	return err == nil
}

func (s *server) setSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsRequest
	if !decode(w, r, &req) {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	c, err := config.Load(s.DataDir)
	if err != nil {
		s.badConfig(w, err)
		return
	}
	changed := false
	if v := req.IntervalMinutes; v.set {
		changed = v.value != c.IntervalMinutes
		c.IntervalMinutes = v.value // null is 0, which is not valid
		if err := c.Validate(); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.WebhookURL.set || req.WebhookSecret.set {
		if status, msg := checkWebhook(req, c); status != 0 {
			fail(w, status, msg)
			return
		}
		if err := applyWebhook(req, &c); err != nil {
			s.internal(w, err)
			return
		}
		changed = true
	}
	// Every save leaves a backup behind, so nothing is saved without need.
	if changed {
		if err := config.Save(s.DataDir, c); err != nil {
			s.badConfig(w, err)
			return
		}
		if s.ConfigChanged != nil {
			s.ConfigChanged()
		}
	}
	reply(w, toSettings(c))
}

// checkWebhook returns the status and message to refuse the request with, or 0.
func checkWebhook(req settingsRequest, c config.Config) (status int, msg string) {
	url, secret := req.WebhookURL, req.WebhookSecret
	switch {
	case url.null || secret.null:
		return http.StatusBadRequest, "webhook_url dan webhook_secret tidak boleh null, kosongkan webhook_url untuk mematikan webhook"
	case url.set && url.value == "" && secret.value != "":
		return http.StatusBadRequest, "webhook_secret tidak bisa diisi bersama webhook_url kosong"
	case url.set && url.value == "":
		return 0, ""
	case len(url.value) > maxURL:
		return http.StatusBadRequest, "webhook_url maksimal 2048 byte"
	case len(secret.value) > maxSecret:
		return http.StatusBadRequest, "webhook_secret maksimal 512 byte"
	case url.set && alert.ValidateURL(url.value) != nil:
		return http.StatusBadRequest, "webhook_url harus berupa URL https yang valid (http hanya untuk localhost dan 127.0.0.1)"
	case !url.set && len(c.WebhookURL) == 0:
		return http.StatusBadRequest, "webhook_url wajib diisi"
	// The stored secret is not used for a new URL: whoever may change the URL could
	// otherwise have alerts signed with a secret they do not know.
	case strings.TrimSpace(secret.value) == "":
		return http.StatusBadRequest, "webhook_secret wajib diisi, juga setiap kali webhook_url diganti"
	case len(secret.value) < minSecret:
		return http.StatusBadRequest, "webhook_secret minimal 16 byte"
	case !url.set && !opens(c.WebhookURL):
		return http.StatusConflict, cannotOpen // half of the pair would stay useless
	}
	return 0, ""
}

// applyWebhook changes the webhook in c as an accepted request asks.
func applyWebhook(req settingsRequest, c *config.Config) error {
	if req.WebhookURL.set && req.WebhookURL.value == "" {
		c.WebhookURL, c.WebhookSecret = nil, nil
		return nil
	}
	for _, field := range []struct {
		from optional[string]
		to   *[]byte
	}{{req.WebhookURL, &c.WebhookURL}, {req.WebhookSecret, &c.WebhookSecret}} {
		if !field.from.set {
			continue
		}
		sealed, err := seal([]byte(field.from.value))
		if err != nil {
			return err
		}
		*field.to = sealed
	}
	return nil
}

// hello proves to a client that this API knows the token, before the client has to
// prove anything itself.
func (s *server) hello(w http.ResponseWriter, r *http.Request) {
	var req helloRequest
	if !decode(w, r, &req) {
		return
	}
	if !session.Valid(req.Nonce) {
		fail(w, http.StatusBadRequest, "nonce harus berupa 32 byte dalam base64url tanpa padding")
		return
	}
	nonce, proof := s.guard.hello(req.Nonce)
	reply(w, map[string]any{"nonce": nonce, "proof": proof})
}

// openSession exchanges a proof or a code for a session.
func (s *server) openSession(w http.ResponseWriter, r *http.Request) {
	var req sessionRequest
	if !decode(w, r, &req) {
		return
	}
	nonce, proof, code := req.Nonce, req.Proof, req.Code
	byProof := nonce.set && proof.set && !code.set
	byCode := code.set && !nonce.set && !proof.set
	if !byProof && !byCode || nonce.null || proof.null || code.null {
		fail(w, http.StatusBadRequest, "isi permintaan harus nonce dan proof, atau code saja")
		return
	}
	var key string
	var ok bool
	if byProof {
		key, ok = s.guard.prove(nonce.value, proof.value)
	} else {
		key, ok = s.guard.redeem(code.value)
	}
	if !ok {
		fail(w, http.StatusUnauthorized, "bukti atau kode sesi salah, sudah dipakai, atau kedaluwarsa")
		return
	}
	reply(w, map[string]any{"session": key, "expires_in_seconds": int(sessionLife / time.Second)})
}

func (s *server) sessionCode(w http.ResponseWriter, r *http.Request) {
	if s.guard.access(r) != full {
		fail(w, http.StatusForbidden, "kode sesi tidak bisa dibuat dari sesi yang dibuka dengan kode")
		return
	}
	reply(w, map[string]any{"code": s.guard.newCode(), "expires_in_seconds": int(codeLife / time.Second)})
}

const (
	unknownAddress = "alamat atau metode tidak dikenal"
	tooLarge       = "isi permintaan melebihi 64 KiB"
	noDrive        = "drive tidak ditemukan"
	stopped        = "permintaan dihentikan sebelum selesai"
	cannotOpen     = "webhook tersimpan tetapi tidak bisa dibuka oleh akun service ini, isi ulang URL dan rahasianya bersama-sama"
)

// decode reads the JSON body into v, or answers the request. The decoder's
// message can quote the body, which may hold a secret, so it is not passed on.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(r.Body)
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, http.StatusRequestEntityTooLarge, tooLarge)
		return false
	}
	if err == nil && !utf8.Valid(body) {
		err = errors.New("not UTF-8") // would be altered silently
	}
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(body))
		d.DisallowUnknownFields()
		if err = d.Decode(v); err == nil {
			if _, end := d.Token(); end != io.EOF {
				err = errors.New("more than one value")
			}
		}
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "isi permintaan bukan JSON yang benar atau memuat field yang tidak dikenal")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) { write(w, http.StatusOK, v) }

func fail(w http.ResponseWriter, status int, msg string) {
	write(w, status, map[string]string{"error": msg})
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) // fails only when the client is gone
}

func (s *server) internal(w http.ResponseWriter, err error) {
	s.report(err)
	fail(w, http.StatusInternalServerError, "kesalahan internal, lihat log service")
}

// badConfig passes on errors of the config package, which never hold a secret.
func (s *server) badConfig(w http.ResponseWriter, err error) {
	s.report(err)
	fail(w, http.StatusInternalServerError, err.Error())
}

func (s *server) report(err error) {
	if s.OnError != nil {
		s.OnError(err)
	}
}
