package platform

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSessionUser(t *testing.T) {
	old := querySession
	t.Cleanup(func() { querySession = old })
	for name, c := range map[string]struct {
		user, domain string
		fail         uint32 // the class that cannot be read
		want         string
	}{
		"usual":        {user: "nama saya", domain: "PC", want: `PC\nama saya`},
		"no user":      {domain: "PC"},      // session 0, or nobody is logged on
		"no domain":    {user: "nama saya"}, // the name alone could be another account
		"user fails":   {user: "a", domain: "PC", fail: wtsUserName},
		"domain fails": {user: "a", domain: "PC", fail: wtsDomainName},
	} {
		querySession = func(class uint32) (string, error) {
			if c.fail == class && c.fail != 0 {
				return "", errors.New("alasan")
			}
			return map[uint32]string{wtsUserName: c.user, wtsDomainName: c.domain}[class], nil
		}
		got, err := SessionUser()
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if c.fail != 0 && !strings.Contains(err.Error(), "alasan") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUTF16FromBuffer(t *testing.T) {
	units := append(utf16.Encode([]rune("Agnès")), 0, 'x')
	p := unsafe.Pointer(&units[0])
	for bytes, want := range map[uint32]string{0: "", 1: "", 4: "Ag", 12: "Agnès", 14: "Agnès"} {
		if got := utf16Text(p, bytes); got != want {
			t.Errorf("%d bytes: %q, want %q", bytes, got, want)
		}
	}
}

// Tests run in the session of whoever is logged on, or in one without a user.
func TestSessionUserOfThisSession(t *testing.T) {
	got, err := SessionUser()
	if err != nil {
		t.Skip(err)
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil || session == 0 {
		t.Errorf("session %d has the user %q, %v", session, got, err)
	}
	if _, account, err := LookupUser(got); err != nil || !strings.EqualFold(account, got) {
		t.Errorf("%q is the account %q, %v", got, account, err)
	}
}
