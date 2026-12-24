package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TokenFile is the name of the file in the data folder that holds the API token.
const TokenFile = "api.token"

const (
	cookieName  = "sentinel_session"
	codeLife    = time.Minute
	sessionLife = 12 * time.Hour
)

// Replaced in tests.
var share = shareWithGroup

// EnsureToken returns the API token kept in dir, creating it the first time. An
// existing file is never replaced, not even an invalid one, but it is shared
// again, because the group of dir may have changed since.
func EnsureToken(dir string) (string, error) {
	path := filepath.Join(dir, TokenFile)
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		return existingToken(f, dir)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("token API tidak bisa dibaca: %w", err)
	}

	f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("token API tidak bisa dibuat: %w", err)
	}
	token := randomToken()
	_, err = f.WriteString(token + "\n")
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = share(f, dir)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path) // a partial token would block every later start
		return "", fmt.Errorf("token API tidak bisa disimpan: %w", err)
	}
	return token, nil
}

func existingToken(f *os.File, dir string) (string, error) {
	data, err := io.ReadAll(f)
	if err != nil {
		return "", fmt.Errorf("token API tidak bisa dibaca: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if raw, err := base64.RawURLEncoding.DecodeString(token); err != nil || len(raw) != 32 {
		return "", fmt.Errorf("isi file token %q tidak valid, hapus file itu agar token baru dibuat", f.Name())
	}
	if err := share(f, dir); err != nil {
		return "", fmt.Errorf("izin file token API tidak bisa diatur: %w", err)
	}
	return token, nil
}

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// guard decides who may talk to the API.
type guard struct {
	hosts []string
	token string
	now   func() time.Time

	mu sync.Mutex
	// When each code and session ends, by hash: a lookup by the value itself would
	// take a time that depends on it.
	codes, sessions map[[sha256.Size]byte]time.Time
}

func newGuard(token string, port int, now func() time.Time) *guard {
	g := &guard{token: token, now: now,
		codes: map[[sha256.Size]byte]time.Time{}, sessions: map[[sha256.Size]byte]time.Time{}}
	for _, name := range []string{"127.0.0.1", "localhost"} {
		g.hosts = append(g.hosts, name+":"+strconv.Itoa(port))
		if port == 80 {
			g.hosts = append(g.hosts, name) // browsers leave the default port out
		}
	}
	return g
}

// local reports whether the request was addressed to this API by a page of its
// own or by a program that is no browser. A foreign name in Host means that a
// web site had its name resolve to this machine.
func (g *guard) local(r *http.Request) bool {
	ok := false
	for _, h := range g.hosts {
		ok = ok || r.Host == h
	}
	for _, origin := range r.Header["Origin"] {
		ok = ok && origin == "http://"+r.Host
	}
	return ok
}

// hasToken reports whether the request carries the token.
func (g *guard) hasToken(r *http.Request) bool {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	// Hashes have equal lengths, so the comparison does not reveal the token's.
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(g.token))
	return g.token != "" && strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// hasSession reports whether the request carries the cookie of a live session.
// Cookies are shared by all ports of a host, so another program may have set one
// with the same name.
func (g *guard) hasSession(r *http.Request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range r.CookiesNamed(cookieName) {
		if end, ok := g.sessions[sha256.Sum256([]byte(c.Value))]; ok && g.now().Before(end) {
			return true
		}
	}
	return false
}

// newCode returns a code that can be exchanged for a session once.
func (g *guard) newCode() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.issue(g.codes, codeLife)
}

// redeem exchanges a code for the value of a session cookie.
func (g *guard) redeem(code string) (session string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := sha256.Sum256([]byte(code))
	end, ok := g.codes[key]
	delete(g.codes, key)
	if !ok || !g.now().Before(end) {
		return "", false
	}
	return g.issue(g.sessions, sessionLife), true
}

// issue adds a new random value to set and drops those that have ended.
func (g *guard) issue(set map[[sha256.Size]byte]time.Time, life time.Duration) string {
	now := g.now()
	for key, end := range set {
		if !now.Before(end) {
			delete(set, key)
		}
	}
	value := randomToken()
	set[sha256.Sum256([]byte(value))] = now.Add(life)
	return value
}
