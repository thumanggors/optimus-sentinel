package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"optimus-sentinel/internal/session"
)

const (
	nonceLife   = time.Minute
	codeLife    = time.Minute
	sessionLife = 12 * time.Hour
	maxNonces   = 64 // anyone on this machine can ask for one
)

// Replaced in tests.
var share = shareWithGroup

// EnsureToken returns the API token kept in dir, creating it the first time. An
// existing file is never replaced, not even an invalid one, but it is shared
// again, because the group of dir may have changed since.
func EnsureToken(dir string) (string, error) {
	path := filepath.Join(dir, session.TokenFile)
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
	token := session.Random()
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
	if !session.Valid(token) {
		return "", fmt.Errorf("isi file token %q tidak valid, hapus file itu agar token baru dibuat", f.Name())
	}
	if err := share(f, dir); err != nil {
		return "", fmt.Errorf("izin file token API tidak bisa diatur: %w", err)
	}
	return token, nil
}

// access is what the credentials of a request allow.
type access int

const (
	none    access = iota
	limited        // all but new codes: a session could renew itself for ever with one
	full
)

type grant struct {
	end    time.Time
	access access
}

// challenge is one answered hello. Its nonces are no secrets.
type challenge struct {
	client, server string
	end            time.Time
}

// guard decides who may talk to the API.
type guard struct {
	hosts []string
	port  int
	token string
	now   func() time.Time

	mu         sync.Mutex
	challenges []challenge // oldest first
	// Codes and sessions by hash: a lookup by the value itself would take a time
	// that depends on it.
	codes, sessions map[[sha256.Size]byte]grant
}

func newGuard(token string, port int, now func() time.Time) *guard {
	g := &guard{port: port, token: token, now: now,
		codes: map[[sha256.Size]byte]grant{}, sessions: map[[sha256.Size]byte]grant{}}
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

// access returns what the token or the session key in the request allows.
func (g *guard) access(r *http.Request) access {
	scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if g.token == "" || !strings.EqualFold(scheme, "Bearer") {
		return none
	}
	// Hashes have equal lengths, so the comparison does not reveal the token's.
	got, want := sha256.Sum256([]byte(key)), sha256.Sum256([]byte(g.token))
	if subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
		return full
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.sessions[got]; ok && g.now().Before(s.end) {
		return s.access
	}
	return none
}

// hello answers the nonce of a client with one of its own, and with the proof that
// this API knows the token.
func (g *guard) hello(client string) (server, proof string) {
	server = session.Random()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.challenges) == maxNonces {
		g.challenges = slices.Delete(g.challenges, 0, 1)
	}
	g.challenges = append(g.challenges, challenge{client, server, g.now().Add(nonceLife)})
	return server, session.Proof(g.token, session.Server, g.port, client, server)
}

// prove exchanges the proof of a client for a session. A wrong proof uses the nonce
// up as well.
func (g *guard) prove(server, proof string) (key string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.IndexFunc(g.challenges, func(c challenge) bool { return c.server == server })
	if i < 0 {
		return "", false
	}
	c := g.challenges[i]
	g.challenges = slices.Delete(g.challenges, i, i+1)
	want := session.Proof(g.token, session.Client, g.port, c.client, c.server)
	if !g.now().Before(c.end) || subtle.ConstantTimeCompare([]byte(proof), []byte(want)) != 1 {
		return "", false
	}
	return g.issue(g.sessions, sessionLife, full), true
}

// newCode returns a code that can be exchanged for a session once.
func (g *guard) newCode() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.issue(g.codes, codeLife, limited)
}

// redeem exchanges a code for a session.
func (g *guard) redeem(code string) (key string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	hash := sha256.Sum256([]byte(code))
	c, ok := g.codes[hash]
	delete(g.codes, hash)
	if !ok || !g.now().Before(c.end) {
		return "", false
	}
	return g.issue(g.sessions, sessionLife, c.access), true
}

// issue adds a new random value to set and drops those that have ended.
func (g *guard) issue(set map[[sha256.Size]byte]grant, life time.Duration, a access) string {
	now := g.now()
	for hash, old := range set {
		if !now.Before(old.end) {
			delete(set, hash)
		}
	}
	value := session.Random()
	set[sha256.Sum256([]byte(value))] = grant{now.Add(life), a}
	return value
}
