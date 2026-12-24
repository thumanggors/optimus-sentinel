package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"optimus-sentinel/internal/model"
)

// Webhook delivers an alert as signed JSON. It is the only code that sends data
// off the machine. Its errors never carry the secret, the URL (which may embed
// a token) or anything the server answered besides the status code.
type Webhook struct {
	URL    string
	Secret []byte
	Client *http.Client                               // nil = http.DefaultClient
	Sleep  func(context.Context, time.Duration) error // nil = wait for real
	// SingleAttempt makes Send return after one request, for a caller that
	// schedules the retries itself.
	SingleAttempt bool
}

// ErrPermanent matches, with errors.Is, a failure that would only repeat: the
// server refused this payload (400, 413, 422), or the settings allow no request
// at all, in which case Send reports 0 attempts. Other refusals, such as 401 or
// 404, do not match, because the receiver can be repaired.
var ErrPermanent = errors.New("webhook: retrying will not help")

// permanent marks an error as ErrPermanent and leaves its text as it is.
type permanent struct{ error }

func (p permanent) Is(target error) bool { return target == ErrPermanent }
func (p permanent) Unwrap() error        { return p.error }

const (
	signatureHeader  = "X-Sentinel-Signature"
	attemptTimeout   = 10 * time.Second
	maxResponseBytes = 64 << 10
)

var retryDelays = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

type payload struct {
	SchemaVersion int           `json:"schema_version"`
	Severity      string        `json:"severity"`
	RuleID        string        `json:"rule_id"`
	State         State         `json:"state"`
	Message       string        `json:"message"`
	OpenedAt      string        `json:"opened_at"`
	Device        payloadDevice `json:"device"`
}

type payloadDevice struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Serial string `json:"serial"`
}

func (s Severity) name() string {
	switch s {
	case Info:
		return "info"
	case Warning:
		return "warning"
	case Critical:
		return "critical"
	}
	return "unknown"
}

// Send posts the alert, retrying network errors, 429 and 5xx unless
// SingleAttempt is set. It blocks between attempts, for up to 36 minutes in
// total unless ctx is cancelled. attempts is the number of requests made.
func (w Webhook) Send(ctx context.Context, a Alert, dev model.Device) (attempts int, err error) {
	if len(w.Secret) == 0 {
		return 0, permanent{errors.New("webhook: secret is empty")}
	}
	if err := checkURL(w.URL); err != nil {
		return 0, permanent{err}
	}
	body, err := json.Marshal(payload{
		SchemaVersion: 1,
		Severity:      a.Severity.name(),
		RuleID:        a.RuleID,
		State:         a.State,
		Message:       a.Message,
		OpenedAt:      a.OpenedAt.UTC().Format(time.RFC3339),
		Device:        payloadDevice{ID: dev.ID, Model: dev.Model, Serial: dev.Serial},
	})
	if err != nil {
		return 0, fmt.Errorf("webhook: encode payload: %w", err)
	}
	mac := hmac.New(sha256.New, w.Secret)
	mac.Write(body)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	client := w.client()
	sleep := w.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	for {
		if ctx.Err() != nil {
			return attempts, fmt.Errorf("webhook: %w", ctx.Err())
		}
		attempts++
		retry, err := post(ctx, client, w.URL, signature, body)
		if err == nil || !retry || w.SingleAttempt || attempts > len(retryDelays) {
			return attempts, err
		}
		if waitErr := sleep(ctx, retryDelays[attempts-1]); waitErr != nil {
			return attempts, fmt.Errorf("%w; retries stopped: %w", err, waitErr)
		}
	}
}

// ValidateURL reports whether Send would accept the URL, so that a bad one can
// be refused before there is an alert to lose. Its error never quotes the URL.
func ValidateURL(raw string) error { return checkURL(raw) }

// checkURL allows https, and plain http only to this machine.
func checkURL(raw string) error {
	// The parse error quotes the URL, so it is not wrapped.
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return errors.New("webhook: URL is not valid")
	}
	local := u.User == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
	if u.Scheme == "https" || (u.Scheme == "http" && local) {
		return nil
	}
	return errors.New("webhook: URL must use https (http is allowed only for localhost and 127.0.0.1)")
}

// client returns a copy of w.Client that does not follow redirects and has no
// cookie jar, so only the payload and its signature are sent.
func (w Webhook) client() *http.Client {
	var c http.Client
	if w.Client != nil {
		c = *w.Client
	}
	c.Jar = nil
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = noRedirect{next}
	return &c
}

// noRedirect drops the Location header, leaving the client nothing to follow.
// CheckRedirect alone is not enough: the client parses Location before calling
// it, and reports a malformed one as a failed request that would be retried.
type noRedirect struct{ next http.RoundTripper }

func (t noRedirect) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if resp != nil {
		resp.Header.Del("Location")
	}
	return resp, err
}

// post makes one attempt and reports whether a failure is worth retrying.
func post(ctx context.Context, client *http.Client, target, signature string, body []byte) (retry bool, err error) {
	attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attempt, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("webhook: cannot build the request")
	}
	// The transport logs bytes a server sends past Content-Length on an idle
	// connection. A connection that is never idle keeps them out of our log.
	req.Close = true
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(signatureHeader, signature)

	resp, err := client.Do(req)
	if err != nil {
		// The client's error quotes the URL, so only its kind is reported.
		var timeout interface{ Timeout() bool }
		switch {
		case ctx.Err() != nil:
			return false, fmt.Errorf("webhook: %w", ctx.Err())
		case errors.As(err, &timeout) && timeout.Timeout():
			return true, errors.New("webhook: request timed out")
		}
		return true, errors.New("webhook: network error")
	}
	defer resp.Body.Close()
	// Lets the server finish a short answer; the content is of no interest.
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	err = fmt.Errorf("webhook: server answered status %d", resp.StatusCode)
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		err = permanent{err}
	}
	retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return retry, err
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
