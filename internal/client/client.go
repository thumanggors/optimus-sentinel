// Package client talks to the local API for the programs of the user. Any program
// can take the port while the service is stopped, so the server has to prove that
// it knows the API token before it learns anything.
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

// Get decodes the answer to path into out, which may be nil.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	c.mu.Lock()
	key := c.key
	c.mu.Unlock()
	if key != "" {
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

// login opens a new session.
func (c *Client) login(ctx context.Context) (key string, err error) {
	data, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoToken, err)
	}
	token := strings.TrimSpace(string(data))
	if !session.Valid(token) { // anyone could prove to know an empty one
		return "", fmt.Errorf("%w: isi file %q tidak valid", ErrNoToken, c.tokenPath)
	}

	nonce := session.Random()
	var server struct{ Nonce, Proof string }
	status, err := c.do(ctx, http.MethodPost, "/api/session/hello", "", map[string]string{"nonce": nonce}, &server)
	if err != nil && !errors.Is(err, errAnswer) {
		return "", err
	}
	want := session.Proof(token, session.Server, c.port, nonce, server.Nonce)
	if err != nil || status != http.StatusOK || subtle.ConstantTimeCompare([]byte(server.Proof), []byte(want)) != 1 {
		return "", ErrImpostor
	}

	var answer struct{ Session string }
	status, err = c.do(ctx, http.MethodPost, "/api/session", "", map[string]string{
		"nonce": server.Nonce, "proof": session.Proof(token, session.Client, c.port, nonce, server.Nonce)}, &answer)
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
		return 0, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || out == nil {
		return resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if json.Unmarshal(data, out) != nil {
		return resp.StatusCode, errAnswer
	}
	return resp.StatusCode, nil
}

func (c *Client) address(path string) string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", c.port, path)
}

func statusError(status int) error {
	return fmt.Errorf("API menjawab dengan status %d", status)
}
