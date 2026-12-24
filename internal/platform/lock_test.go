package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	lock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Lock(path); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock: %v, %v", again, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// The file stays, and must not count as held.
	if lock, err = Lock(path); err != nil {
		t.Fatalf("after release: %v", err)
	}
	lock.Close()
}

func TestLockFailureIsNotTakenForALock(t *testing.T) {
	if _, err := Lock(filepath.Join(t.TempDir(), "missing", "x.lock")); !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrLocked) {
		t.Errorf("err = %v", err)
	}
}
