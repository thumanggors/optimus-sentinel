// Package session holds what the API and its clients share to prove to each other
// that they know the API token, without sending it.
package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// TokenFile is the name of the file in the data folder that holds the API token.
const TokenFile = "api.token"

// Role says who made a proof, so that nobody can answer with the proof of the
// other side.
type Role string

const (
	Server Role = "sentinel-server"
	Client Role = "sentinel-client"
)

// Proof shows knowledge of token in one exchange of nonces. The port keeps a
// program on another port from passing on what the API answers.
func Proof(token string, role Role, port int, clientNonce, serverNonce string) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "%s\n%d\n%s\n%s", role, port, clientNonce, serverNonce)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Random returns 32 random bytes as base64url, the form of the token, of nonces
// and of session keys.
func Random() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// Valid reports whether value has the form that Random returns. The decoder skips
// line breaks, so the length is checked too.
func Valid(value string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(raw) == 32 && len(value) == 43
}
