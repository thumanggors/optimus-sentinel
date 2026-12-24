package api

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"optimus-sentinel/internal/session"
)

func TestTokenIsReadableByTheGroupOfTheFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureToken(dir); err != nil {
		t.Fatal(err)
	}
	checkShared(t, dir)
	// The group may have been created, or its access lost, after the token.
	if err := os.Chmod(filepath.Join(dir, session.TokenFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureToken(dir); err != nil {
		t.Fatal(err)
	}
	checkShared(t, dir)
}

func checkShared(t *testing.T, dir string) {
	t.Helper()
	folder, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(filepath.Join(dir, session.TokenFile))
	if err != nil {
		t.Fatal(err)
	}
	if file.Mode().Perm() != 0o640 || file.Sys().(*syscall.Stat_t).Gid != folder.Sys().(*syscall.Stat_t).Gid {
		t.Errorf("mode %v, %+v", file.Mode(), file.Sys())
	}
}
