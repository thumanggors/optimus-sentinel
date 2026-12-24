package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

const groupName = "sentinel"

// DefaultDataDir returns the data folder under /var/lib.
func DefaultDataDir() string { return "/var/lib/optimus-sentinel" }

// DefaultSmartctl returns where distributions install smartctl.
func DefaultSmartctl() string { return "/usr/sbin/smartctl" }

func createDir(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fs.ErrExist
	}
	if os.Geteuid() != 0 {
		return errors.New("harus dijalankan sebagai root")
	}
	gid, err := sentinelGID()
	if err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o750); err != nil {
		return err
	}
	// The folder is new and belongs to root, so nobody else can swap it here.
	if err := os.Lchown(path, 0, gid); err != nil {
		return err
	}
	return os.Chmod(path, 0o750) // the umask may have removed bits
}

// sentinelGID returns the sentinel group, or root's group if there is none.
func sentinelGID() (int, error) {
	g, err := user.LookupGroup(groupName)
	var unknown user.UnknownGroupError
	if errors.As(err, &unknown) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// checkFile follows links, because /usr/sbin is a link on some distributions.
// It checks the folder that holds the link as well as the final location.
func checkFile(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("file %q tidak bisa diperiksa: %w", path, err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return fmt.Errorf("file %q tidak bisa diperiksa: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("file %q ditolak: %w: bukan file biasa", path, ErrInsecure)
	}
	for _, p := range []string{real, filepath.Dir(real), filepath.Dir(path)} {
		fi, err := os.Stat(p)
		if err == nil {
			err = checkInfo(fi)
		}
		if err != nil {
			return fmt.Errorf("%q ditolak: %w", p, err)
		}
	}
	return nil
}

// inspect rejects links and anything a non-root user can change.
func inspect(path string) (isDir bool, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: berupa symlink", ErrInsecure)
	}
	return fi.IsDir(), checkInfo(fi)
}

func checkInfo(fi fs.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: pemilik tidak diketahui", ErrInsecure)
	}
	return checkMode(st.Uid, fi.Mode())
}

// checkMode also covers POSIX ACLs: a write entry in one shows up as the group
// write bit.
func checkMode(uid uint32, mode fs.FileMode) error {
	if uid != 0 {
		return fmt.Errorf("%w: pemiliknya uid %d, bukan root", ErrInsecure, uid)
	}
	if mode.Perm()&0o022 != 0 {
		return fmt.Errorf("%w: grup atau pengguna lain punya izin tulis (mode %04o)", ErrInsecure, mode.Perm())
	}
	return nil
}
