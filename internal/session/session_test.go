package session

import (
	"strings"
	"testing"
)

func TestProof(t *testing.T) {
	proof := func(role Role) string { return Proof("test-token", role, 47800, "client-nonce", "server-nonce") }
	// Computed with openssl dgst -sha256 -hmac.
	for role, want := range map[Role]string{Server: "hts1IDqU3n_c4mU30kMNqo6f0iCMs4OYGliHuZ6Ha-s", Client: "52SOSUml8KbXEsr4Ee4yxNUGigShYjeKTFycoip32cI"} {
		if got := proof(role); got != want {
			t.Errorf("%s: %s, want %s", role, got, want)
		}
	}
	for name, other := range map[string]string{
		"token":        Proof("other", Server, 47800, "client-nonce", "server-nonce"),
		"port":         Proof("test-token", Server, 47801, "client-nonce", "server-nonce"),
		"client nonce": Proof("test-token", Server, 47800, "x", "server-nonce"),
		"server nonce": Proof("test-token", Server, 47800, "client-nonce", "x"),
	} {
		if other == proof(Server) {
			t.Errorf("the %s does not change the proof", name)
		}
	}
}

func TestRandomIsValid(t *testing.T) {
	a, b := Random(), Random()
	if a == b || !Valid(a) || !Valid(b) {
		t.Errorf("%q and %q", a, b)
	}
	for _, bad := range []string{"", a[:42], a + "A", a + "=", a + "\n", a[:20] + "\n" + a[21:], strings.Repeat("+", 43)} {
		if Valid(bad) {
			t.Errorf("%q is valid", bad)
		}
	}
}
