package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultPathsAreAbsolute(t *testing.T) {
	for _, p := range []string{DefaultDataDir(), DefaultSmartctl()} {
		if !filepath.IsAbs(p) {
			t.Errorf("%q is not absolute", p)
		}
	}
}

func TestRelativePathsAreRejected(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, p := range []string{"", "data"} {
		if err := SecureDataDir(p); !errors.Is(err, ErrInsecure) {
			t.Errorf("SecureDataDir(%q) = %v", p, err)
		}
		if err := CheckAdminOnly(p); !errors.Is(err, ErrInsecure) {
			t.Errorf("CheckAdminOnly(%q) = %v", p, err)
		}
	}
	if _, err := os.Lstat("data"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("folder was created: %v", err)
	}
}

func TestCheckTreeRejectsPlantedEntry(t *testing.T) {
	root := t.TempDir()
	planted := filepath.Join(root, "sub", "config.json")
	if err := os.Mkdir(filepath.Dir(planted), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planted, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Every entry passes except the planted one.
	err := checkTree(root, func(path string) (bool, error) {
		if path == planted {
			return false, fmt.Errorf("%w: milik pengguna", ErrInsecure)
		}
		return true, nil
	})
	if !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "config.json") {
		t.Errorf("err = %v", err)
	}
}

func TestCheckTreeVanishingEntries(t *testing.T) {
	root := t.TempDir()
	gone := func(target string) func(string) (bool, error) {
		return func(path string) (bool, error) {
			if path == target {
				return false, fs.ErrNotExist
			}
			return path == root, nil
		}
	}
	for name, ok := range map[string]bool{
		"sentinel.db-wal": true, "sentinel.db-shm": true, "sentinel.db-journal": true,
		"sentinel.db": false, "config.json": false,
	} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkTree(root, gone(path)); (err == nil) != ok {
			t.Errorf("%s removed during the check: %v", name, err)
		}
	}
	if err := checkTree(root, gone(root)); err == nil {
		t.Error("a missing data folder passed")
	}
}

func TestCheckTreeRejectsFileAsRoot(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkTree(f, func(string) (bool, error) { return false, nil })
	if !errors.Is(err, ErrInsecure) {
		t.Errorf("err = %v", err)
	}
}
