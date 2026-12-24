package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"optimus-sentinel/internal/platform"
)

func TestSecondMonitorOnTheSameFolderIsRefused(t *testing.T) {
	s := newSetup(t)
	r := start(t, s)
	r.wait("cycle", func() bool { return r.noted() == 1 })

	second := newSetup(t)
	second.DataDir = s.DataDir
	second.Options.Log = nil // its own log would be that of the first
	err := Run(context.Background(), second.Options)
	if !errors.Is(err, platform.ErrLocked) || !strings.Contains(err.Error(), "sudah dipakai") {
		t.Errorf("second Run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.DataDir, logName)); err == nil || second.fake.scans.Load() != 0 {
		t.Error("the second one wrote a log or read the drives")
	}
	must(t, r.stop())

	third := newSetup(t)
	third.DataDir = s.DataDir
	must(t, start(t, third).stop())
}

// Not being able to lock must not leave the drives unwatched.
func TestMonitoringGoesOnWithoutALock(t *testing.T) {
	s := newSetup(t)
	must(t, os.Mkdir(filepath.Join(s.DataDir, lockName), 0o700))
	r := start(t, s)
	r.wait("cycle", func() bool { return r.noted() == 1 })
	if !strings.Contains(r.log.String(), lockName) {
		t.Errorf("log:\n%s", r.log)
	}
}
