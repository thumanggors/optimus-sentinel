package window

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/client"
)

func TestFailurePages(t *testing.T) {
	for _, tc := range []struct {
		err     error
		want    []string
		command bool
	}{
		{client.ErrUnreachable, []string{"Service pemantau tidak menjawab"}, true},
		{fmt.Errorf("%w: x", client.ErrUnreachable), []string{"Service pemantau tidak menjawab"}, true},
		{fmt.Errorf("%w: x", client.ErrNoToken), []string{"Akun ini tidak punya izin membuka data pemantauan."}, false},
		{client.ErrImpostor, []string{"Yang menjawab bukan service pemantau"}, true},
		{errStopped, []string{"Dashboard berhenti bekerja"}, false},
		{errors.New("API menjawab dengan status 500"), []string{"Dashboard tidak bisa dibuka", "status 500"}, true},
	} {
		got := failurePage(tc.err).html()
		for _, want := range append(tc.want, "Coba lagi") {
			if !strings.Contains(got, want) {
				t.Errorf("%v: no %q", tc.err, want)
			}
		}
		if strings.Contains(got, "sc.exe query OptimusSentinel") != tc.command {
			t.Errorf("%v: command shown: %v", tc.err, !tc.command)
		}
		if strings.Contains(got, "\u2014") {
			t.Errorf("%v: em dash", tc.err)
		}
	}
}

func TestPagesEscapeText(t *testing.T) {
	const evil = `<img src=x onerror=alert(1)>"'&`
	p := failurePage(errors.New(evil))
	p.title, p.status, p.command = evil, evil, evil
	got := p.html()
	if strings.Contains(got, "<img") || strings.Count(got, "&lt;img") != 4 {
		t.Error(got)
	}
}

// The policy names the hashes of what is in the page, or the browser would run nothing.
func TestPagePolicy(t *testing.T) {
	got := failurePage(client.ErrUnreachable).html()
	policy := regexp.MustCompile(`Content-Security-Policy" content="([^"]*)"`).FindStringSubmatch(got)[1]
	want := "default-src 'none'"
	for _, tag := range []string{"style", "script"} {
		text := regexp.MustCompile(`(?s)<` + tag + `>(.*)</` + tag + `>`).FindStringSubmatch(got)[1]
		sum := sha256.Sum256([]byte(text))
		want += "; " + tag + "-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	if want += "; base-uri 'none'; form-action 'none'"; policy != want {
		t.Errorf("%s\nwant %s", policy, want)
	}
}

func TestFailedAgain(t *testing.T) {
	if got := failedAgain(time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)); got != "Masih gagal, dicoba pukul 03.04.05." {
		t.Error(got)
	}
}

func TestOrigin(t *testing.T) {
	for address, want := range map[string]string{
		"http://127.0.0.1:47801/#code=x":  "http://127.0.0.1:47801",
		"http://127.0.0.1:80/":            "http://127.0.0.1", // as the browser writes it
		"http://127.0.0.1/":               "http://127.0.0.1",
		"https://127.0.0.1:47801/":        "",
		"http://localhost:47801/":         "",
		"http://127.0.0.1.example:47801/": "",
		"http://a@127.0.0.1:47801/":       "",
		"about:blank":                     "",
		"":                                "",
		"%":                               "",
	} {
		if got := origin(address); got != want {
			t.Errorf("%q: %q", address, got)
		}
	}
}
