package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"optimus-sentinel/internal/app"
)

func TestLogRotatesAtItsLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), logName)
	f := &rotatingFile{path: path, limit: maxLog}
	defer f.Close()
	size := func(name string) int64 {
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	write := func(fill byte, n int) {
		t.Helper()
		if _, err := f.Write(bytes.Repeat([]byte{fill}, n)); err != nil {
			t.Fatal(err)
		}
	}
	write('a', 5<<20)
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Error("rotated before 5 MB were exceeded")
	}
	write('b', 10)
	if size(path) != 10 || size(path+".1") != 5<<20 {
		t.Errorf("sizes %d and %d", size(path), size(path+".1"))
	}

	// The size counts what an earlier run wrote, and there is only one old file.
	f.Close()
	f = &rotatingFile{path: path, limit: 15}
	defer f.Close()
	write('c', 5)
	write('d', 5)
	old, err := os.ReadFile(path + ".1")
	if err != nil || string(old) != "bbbbbbbbbbccccc" || size(path) != 5 {
		t.Errorf("old file %.20q, size %d, %v", old, size(path), err)
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 2 {
		t.Errorf("files %v", files)
	}
}

func TestLogKeepsWritingWhenItCannotRotate(t *testing.T) {
	path := filepath.Join(t.TempDir(), logName)
	if err := os.MkdirAll(filepath.Join(path+".1", "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &rotatingFile{path: path, limit: 5}
	defer f.Close()
	for range 3 {
		if _, err := f.Write([]byte("1234")); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(path); string(got) != "123412341234" {
		t.Errorf("log %q", got)
	}
}

func TestLogLines(t *testing.T) {
	var out bytes.Buffer
	l := newLogger(&out)
	l.hide("", "ABC", "SER-1234", "SER-1234-LONG", "https://h.test/x")
	l.printf("gagal: %v", errors.Join(errors.New("satu SER-1234-LONG"), errors.New("dua\r\x1b[2J SER-1234 https://h.test/x ABC")))
	got := out.String()
	if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") || strings.ContainsAny(got, "\r\x1b") {
		t.Errorf("not one clean line: %q", got)
	}
	for _, hidden := range []string{"SER-1234", "LONG", "h.test"} {
		if strings.Contains(got, hidden) {
			t.Errorf("%q in %q", hidden, got)
		}
	}
	if !strings.Contains(got, "satu") || !strings.Contains(got, "dua") {
		t.Errorf("text lost: %q", got)
	}
}

func TestNotesLogOnlyChanges(t *testing.T) {
	var out bytes.Buffer
	n := notes{log: newLogger(&out)}
	x := errors.New("x")
	for _, err := range []error{nil, x, x, errors.New("y"), nil, nil, x,
		&app.PanicError{Value: "p", Stack: "stack 1"}, &app.PanicError{Value: "p", Stack: "stack 2"}} {
		n.set("drive /dev/sda", err)
	}
	var got []string
	for line := range strings.Lines(out.String()) {
		_, msg, _ := strings.Cut(line, "drive /dev/sda: ")
		got = append(got, strings.TrimSpace(msg))
	}
	if want := "x|y|kembali normal|x|panic: p; stack 1"; strings.Join(got, "|") != want {
		t.Errorf("got %v", got)
	}
}
