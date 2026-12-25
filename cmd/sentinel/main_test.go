package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/notify"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/version"
)

// execute runs the program with fake commands and returns what reached them.
func execute(t *testing.T, args ...string) (ran string, o options, code int, stdout, stderr string) {
	t.Helper()
	real := commands
	defer func() { commands = real }()
	fake := func(name string) command {
		return func(_ context.Context, got options, _, _ io.Writer) int {
			ran, o = name, got
			return 7
		}
	}
	commands = map[string]command{"": fake("window"), "open": fake("open")}
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, &out, &errOut)
	return ran, o, code, out.String(), errOut.String()
}

func TestOptions(t *testing.T) {
	dir := t.TempDir()
	std := platform.DefaultDataDir()
	for _, tc := range []struct {
		args string
		ran  string
		want options
	}{
		{"", "window", options{47800, std}},
		{"open", "open", options{47800, std}},
		{"open|--port|47801", "open", options{47801, std}},
		{"open|--port=65535|--data=" + dir, "open", options{65535, dir}},
		{"--data|" + dir + "|--port|1", "window", options{1, dir}},
	} {
		args := strings.FieldsFunc(tc.args, func(r rune) bool { return r == '|' })
		if ran, o, code, _, stderr := execute(t, args...); ran != tc.ran || o != tc.want || code != 7 || stderr != "" {
			t.Errorf("%q: ran %q with %+v, code %d, stderr %q", args, ran, o, code, stderr)
		}
	}
}

func TestMisuse(t *testing.T) {
	for _, args := range [][]string{
		{"rahasia"},
		{"OPEN"},
		{""},
		{"open", "rahasia"},
		{"open", "--rahasia"},
		{"open", "--port"},
		{"open", "--port", "0"},
		{"open", "--port", "65536"},
		{"open", "--port", "-1"},
		{"open", "--port", "rahasia"},
		{"open", "--data", ""},
		{"open", "--data", filepath.Join("rahasia", "x")},
		{"--port", "47801", "open"},
	} {
		ran, _, code, stdout, stderr := execute(t, args...)
		if ran != "" || code != 2 || stdout != "" || !strings.Contains(stderr, "Kesalahan: ") || !strings.Contains(stderr, "Pemakaian:") {
			t.Errorf("%q: ran %q, code %d, stdout %q, stderr %q", args, ran, code, stdout, stderr)
		}
		if strings.Contains(stderr, "rahasia") {
			t.Errorf("%q: quoted in %q", args, stderr)
		}
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}, {"open", "--help"}} {
		if ran, _, code, stdout, stderr := execute(t, args...); ran != "" || code != 0 || !strings.Contains(stdout, "Pemakaian:") || stderr != "" {
			t.Errorf("%q: ran %q, code %d, stdout %q, stderr %q", args, ran, code, stdout, stderr)
		}
	}
}

func TestVersion(t *testing.T) {
	ran, _, code, stdout, _ := execute(t, "--version")
	if ran != "" || code != 0 || stdout != version.Version+"\n" {
		t.Errorf("ran %q, code %d, stdout %q", ran, code, stdout)
	}
}

type source func() error

func (s source) Notifications(context.Context, int64) (client.NotificationPage, error) {
	return client.NotificationPage{}, s()
}

func poller(t *testing.T, s source) *notify.Poller {
	return &notify.Poller{Source: s, Show: func(notify.Message) error { return nil }, Now: time.Now,
		StatePath: filepath.Join(t.TempDir(), "notify.json")}
}

func TestPollGivesUpWithoutAToken(t *testing.T) {
	calls := 0
	p := poller(t, func() error { calls++; return client.ErrNoToken })
	if err := poll(context.Background(), p, func(error) {}); !errors.Is(err, client.ErrNoToken) || calls != 1 {
		t.Errorf("error %v after %d calls", err, calls)
	}
}

func TestPollKeepsGoingWhenTheTokenGoesAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		p := poller(t, func() error {
			if calls++; calls > 1 {
				return client.ErrNoToken
			}
			return nil
		})
		var steps []error
		err := poll(ctx, p, func(err error) {
			if steps = append(steps, err); len(steps) == 3 {
				cancel()
			}
		})
		if err != nil || len(steps) != 3 || !errors.Is(steps[2], client.ErrNoToken) {
			t.Errorf("error %v, steps %v", err, steps)
		}
	})
}

func TestReporterLeavesOutRepeats(t *testing.T) {
	var out bytes.Buffer
	report := reporter(&out)
	for _, err := range []error{nil, client.ErrUnreachable, client.ErrUnreachable, client.ErrImpostor, nil, nil, client.ErrImpostor} {
		report(err)
	}
	want := "Peringatan: " + client.ErrUnreachable.Error() + "\nPeringatan: " + client.ErrImpostor.Error() +
		"\nBerjalan normal lagi\nPeringatan: " + client.ErrImpostor.Error() + "\n"
	if out.String() != want {
		t.Errorf("%q", out.String())
	}
}
