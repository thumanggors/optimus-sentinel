package api

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestTokenIsReadableByTheGroupOfTheFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureToken(dir); err != nil {
		t.Fatal(err)
	}
	folder, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(filepath.Join(dir, tokenFile))
	if err != nil {
		t.Fatal(err)
	}
	if file.Mode().Perm() != 0o640 || file.Sys().(*syscall.Stat_t).Gid != folder.Sys().(*syscall.Stat_t).Gid {
		t.Errorf("mode %v, %+v", file.Mode(), file.Sys())
	}
}
