package service

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	logName = "sentineld.log"
	maxLog  = 5 << 20
	// Shorter values identify nothing, and hiding them would garble the log.
	minHidden = 4
)

// logger writes one line per message. It may be used concurrently.
type logger struct {
	mu     sync.Mutex
	w      io.Writer
	hidden []string // longest first
}

func newLogger(w io.Writer) *logger { return &logger{w: w} }

// hide keeps the values out of everything that is logged from now on.
func (l *logger) hide(values ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, v := range values {
		if len(v) >= minHidden && !slices.Contains(l.hidden, v) {
			l.hidden = append(l.hidden, v)
		}
	}
	// A value may contain another one.
	slices.SortStableFunc(l.hidden, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
}

func (l *logger) printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	for _, v := range l.hidden {
		msg = strings.ReplaceAll(msg, v, "[disembunyikan]")
	}
	// Joined errors span lines, and text from a drive could fake one.
	msg = strings.ReplaceAll(strings.TrimSpace(msg), "\n", "; ")
	msg = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, msg)
	line := time.Now().UTC().Format(time.RFC3339) + " " + msg + "\n"
	if _, err := io.WriteString(l.w, line); err != nil {
		os.Stderr.WriteString(line)
	}
}

// Write lets an HTTP server log here.
func (l *logger) Write(p []byte) (int, error) {
	l.printf("API: %s", p)
	return len(p), nil
}

// rotatingFile is a log file that is renamed to path.1, replacing the one before,
// when it would grow beyond limit. It is opened by the first write.
type rotatingFile struct {
	path  string
	limit int64

	mu   sync.Mutex // Close can meet the last words of an abandoned cycle
	f    *os.File
	size int64
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return 0, err
	}
	if r.size > 0 && r.size+int64(len(p)) > r.limit {
		r.close() // Windows renames no open file
		// If this fails, a log that is too long is better than none.
		os.Rename(r.path, r.path+".1")
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) open() error {
	if r.f != nil {
		return nil
	}
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	r.f, r.size = f, fi.Size()
	return nil
}

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.close()
}

func (r *rotatingFile) close() error {
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// notes logs a problem when it starts, changes or ends, instead of in every
// cycle. It must not be used concurrently.
type notes struct {
	log  *logger
	last map[string]string
}

// set records what is wrong with subject now, if anything.
func (n *notes) set(subject string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	switch {
	case msg == n.last[subject]:
		return
	case msg == "":
		n.log.printf("%s: kembali normal", subject)
	default:
		n.log.printf("%s: %s", subject, withStack(err))
	}
	if n.last == nil {
		n.last = map[string]string{}
	}
	n.last[subject] = msg
}
