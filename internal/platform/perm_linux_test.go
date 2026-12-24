package platform

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckMode(t *testing.T) {
	for _, tc := range []struct {
		uid  uint32
		mode fs.FileMode
		ok   bool
	}{
		{0, 0o750, true},
		{0, 0o755, true},
		{0, 0o775, false},
		{0, 0o757, false},
		{0, 0o777 | fs.ModeSticky, false},
		{1000, 0o750, false},
	} {
		err := checkMode(tc.uid, tc.mode)
		if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrInsecure) {
			t.Errorf("checkMode(%d, %v) = %v", tc.uid, tc.mode, err)
		}
	}
}

func TestSecureDataDirLeavesOpenFolderAlone(t *testing.T) {
	dir := t.TempDir()
	// Group and other write make the folder unsafe even when the test runs as root.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := SecureDataDir(dir); !errors.Is(err, ErrInsecure) {
		t.Fatalf("err = %v", err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o777 {
		t.Errorf("mode changed: %v, %v", fi, err)
	}
}

func TestSecureDataDirCreates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	err := SecureDataDir(dir)
	if os.Geteuid() != 0 {
		if err == nil {
			t.Error("created without root")
		}
		if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("folder left behind: %v", statErr)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("mode = %v, %v", fi, err)
	}
}

func TestCheckAncestorMode(t *testing.T) {
	for _, tc := range []struct {
		uid  uint32
		mode fs.FileMode
		ok   bool
	}{
		{0, 0o755, true},
		{0, 0o777 | fs.ModeSticky, true},
		{0, 0o777, false},
		{0, 0o775, false},
		{1000, 0o755, false},
		{1000, 0o777 | fs.ModeSticky, false},
	} {
		err := checkAncestorMode(tc.uid, tc.mode)
		if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrInsecure) {
			t.Errorf("checkAncestorMode(%d, %v) = %v", tc.uid, tc.mode, err)
		}
	}
}

func TestSymlinkIsRejected(t *testing.T) {
	base := t.TempDir()
	for name, target := range map[string]string{"dir": "/usr", "dangling": filepath.Join(base, "none")} {
		link := filepath.Join(base, name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := checkTree(link, inspect); !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "berupa symlink") {
			t.Errorf("%s: err = %v", link, err)
		}
		for _, p := range []string{link, link + "/"} {
			if err := SecureDataDir(p); !errors.Is(err, ErrInsecure) {
				t.Errorf("%s: err = %v", p, err)
			}
		}
	}
}

func TestCheckAdminOnlyAcceptsSystemShell(t *testing.T) {
	// Often reached through two links: /bin to /usr/bin, and sh to dash.
	if err := CheckAdminOnly("/bin/sh"); err != nil {
		t.Error(err)
	}
}

func TestCheckAdminOnlyRejectsUnsafeLinkLocation(t *testing.T) {
	base := t.TempDir()
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil { // the umask removed bits
		t.Fatal(err)
	}
	direct := filepath.Join(open, "smartctl")
	if err := os.Symlink("/bin/sh", direct); err != nil {
		t.Fatal(err)
	}
	// Only the second link of the chain is in the unsafe folder.
	chained := filepath.Join(base, "smartctl")
	if err := os.Symlink("open/smartctl", chained); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{direct, chained} {
		if err := CheckAdminOnly(p); !errors.Is(err, ErrInsecure) {
			t.Errorf("%s: err = %v", p, err)
		}
	}
}

func TestResolveRejectsLinkLoop(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if err := CheckAdminOnly(loop); err == nil {
		t.Error("a link loop passed")
	}
}
