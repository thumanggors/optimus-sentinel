// Package client talks to the local API for the programs of the user. Any program
// can take the port while the service is stopped, so the server has to prove that
// it knows the API token before a proof, a session key or a request is sent.
//
// The proof does not cover the request that follows it on a connection of its own.
// A program that takes the port in the milliseconds between them can still learn
// the session key, and answer that request itself. It never learns the token. An
// answer to Notifications given that way can also move the position that package
// notify saves, and so hide alerts from the desktop or repeat them.
package client

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"optimus-sentinel/internal/session"
)

const maxAnswer = 16 << 20

var (
	ErrNoToken     = errors.New("token API tidak bisa dibaca")
	ErrUnreachable = errors.New("service Optimus Sentinel tidak bisa dihubungi")
	ErrImpostor    = errors.New("program yang menjawab di port API bukan service Optimus Sentinel")

	errAnswer = errors.New("jawaban API tidak bisa dipahami")
)

// Client can be used concurrently.
type Client struct {
	port      int
	tokenPath string
	http      *http.Client

	mu  sync.Mutex
	key string // of the last session, empty before the first
}

// New returns a client for the API on port of this machine. The token is read
// anew for each session, because the service may have made another one.
func New(port int, tokenPath string) *Client {
	return &Client{port: port, tokenPath: tokenPath, http: &http.Client{
		// No proxy. A connection kept open would not survive a restart of the service.
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       10 * time.Second,
	}}
}

// DashboardURL returns an address that opens the dashboard once. It always checks
// the server again, because a browser is about to trust it.
func (c *Client) DashboardURL(ctx context.Context) (string, error) {
	key, err := c.login(ctx)
	if err != nil {
		return "", err
	}
	var answer struct{ Code string }
	status, err := c.do(ctx, http.MethodPost, "/api/session/code", key, nil, &answer)
	switch {
	case err != nil:
		return "", err
	case status != http.StatusOK:
		return "", statusError(status)
	case answer.Code == "":
		return "", errAnswer
	}
	return c.address("/#code=" + answer.Code), nil
}

// Get decodes the answer to path into out, which may be nil. It checks the server
// each time, also when it has a session already.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	if !strings.HasPrefix(path, "/") { // could change the host in the address
		return errors.New("alamat API harus diawali /")
	}
	c.mu.Lock()
	key := c.key
	c.mu.Unlock()
	if key != "" {
		if _, err := c.verify(ctx); err != nil {
			c.forget(key)
			return err
		}
		status, err := c.do(ctx, http.MethodGet, path, key, nil, out)
		if err != nil || status == http.StatusOK {
			return err
		}
		if status != http.StatusUnauthorized {
			return statusError(status)
		}
	}
	key, err := c.login(ctx)
	if err != nil {
		return err
	}
	status, err := c.do(ctx, http.MethodGet, path, key, nil, out)
	if err == nil && status != http.StatusOK {
		err = statusError(status)
	}
	return err
}

// Notification is an alert that the service queued for the desktop.
type Notification struct {
	ID          int64     `json:"id"`
	AlertID     int64     `json:"alert_id"`
	DeviceModel *string   `json:"device_model"` // nil if not known
	Severity    string    `json:"severity"`
	State       string    `json:"state"`
	Message     string    `json:"message"`
	CreatedAt   time.Time `json:"created_at"`
}

// NotificationPage is one answer to Notifications.
type NotificationPage struct {
	Notifications []Notification `json:"notifications"` // oldest first, at most 100
	Latest        int64          `json:"latest_id"`     // of the newest one there is
	DatabaseID    string         `json:"database_id"`   // empty from an older service
}

// Notifications returns the notifications queued after the id. To go on, ask again
// after the last id in the list, not after Latest, which may be beyond the list.
// Another DatabaseID than before, or a Latest below after, means that the ids belong
// to another database.
func (c *Client) Notifications(ctx context.Context, after int64) (NotificationPage, error) {
	var page NotificationPage
	if err := c.Get(ctx, fmt.Sprintf("/api/notifications?after=%d", after), &page); err != nil {
		return NotificationPage{}, err
	}
	return page, nil
}

// forget drops key, unless another call has opened a new session since.
func (c *Client) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == key {
		c.key = ""
	}
}

// exchange is a hello that the server answered with a right proof.
type exchange struct{ token, nonce, serverNonce string }

// verify makes the server prove that it knows the token.
func (c *Client) verify(ctx context.Context) (exchange, error) {
	data, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return exchange{}, fmt.Errorf("%w: %w", ErrNoToken, err)
	}
	token := strings.TrimSpace(string(data))
	if !session.Valid(token) { // anyone could prove to know an empty one
		return exchange{}, fmt.Errorf("%w: isi file %q tidak valid", ErrNoToken, c.tokenPath)
	}

	nonce := session.Random()
	var server struct{ Nonce, Proof string }
	status, err := c.do(ctx, http.MethodPost, "/api/session/hello", "", map[string]string{"nonce": nonce}, &server)
	if err != nil && !errors.Is(err, errAnswer) {
		return exchange{}, err
	}
	want := session.Proof(token, session.Server, c.port, nonce, server.Nonce)
	if err != nil || status != http.StatusOK || subtle.ConstantTimeCompare([]byte(server.Proof), []byte(want)) != 1 {
		return exchange{}, ErrImpostor
	}
	return exchange{token, nonce, server.Nonce}, nil
}

// login opens a new session.
func (c *Client) login(ctx context.Context) (key string, err error) {
	x, err := c.verify(ctx)
	if err != nil {
		return "", err
	}
	var answer struct{ Session string }
	status, err := c.do(ctx, http.MethodPost, "/api/session", "", map[string]string{
		"nonce": x.serverNonce, "proof": session.Proof(x.token, session.Client, c.port, x.nonce, x.serverNonce)}, &answer)
	switch {
	case err != nil:
		return "", err
	case status != http.StatusOK:
		return "", statusError(status)
	case answer.Session == "":
		return "", errAnswer
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key = answer.Session
	return answer.Session, nil
}

// do sends one request, with key if it is not empty, and decodes an answer with
// status 200 into out. Its errors never quote an answer, which may hold a key.
func (c *Client) do(ctx context.Context, method, path, key string, in, out any) (status int, err error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.address(path), body)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, unreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || out == nil {
		return resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, unreachable(err)
	}
	if json.Unmarshal(data, out) != nil {
		return resp.StatusCode, errAnswer
	}
	return resp.StatusCode, nil
}

// unreachable leaves the text of err out, because it can quote whoever answered.
func unreachable(err error) error {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			return fmt.Errorf("%w: %w", ErrUnreachable, cause)
		}
	}
	return ErrUnreachable
}

func (c *Client) address(path string) string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", c.port, path)
}

func statusError(status int) error {
	return fmt.Errorf("API menjawab dengan status %d", status)
}
