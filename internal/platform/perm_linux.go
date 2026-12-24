package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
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
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	// checkAncestors has shown that only root can replace the new folder. Using
	// one handle that refuses links keeps both changes on the same folder.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(0, gid); err != nil {
		return err
	}
	return f.Chmod(0o750)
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

// checkAncestors checks every folder above path, following links.
func checkAncestors(path string) error {
	_, err := resolve(path, false)
	return err
}

// checkFile follows links, because /usr/sbin is a link on some distributions.
func checkFile(path string, inspect func(path string) (isDir bool, err error)) error {
	target, err := resolve(path, true)
	if err != nil {
		return fmt.Errorf("file %q ditolak: %w", path, err)
	}
	fi, err := os.Lstat(target)
	if err != nil {
		return fmt.Errorf("file %q tidak bisa diperiksa: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("file %q ditolak: %w: bukan file biasa", path, ErrInsecure)
	}
	for _, p := range []string{target, filepath.Dir(target)} {
		if _, err := inspect(p); err != nil {
			return fmt.Errorf("%q ditolak: %w", p, err)
		}
	}
	return nil
}

// resolve follows path one component at a time and returns it without links.
// Every folder it passes through, including those that only hold a link, must
// be one in which no user can replace the next component. The last component
// is followed only if followLast is set, and is not checked itself.
func resolve(path string, followLast bool) (string, error) {
	const maxLinks = 40 // the kernel's limit
	split := func(p string) []string {
		return strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
	}
	cur, links := "/", 0
	if err := checkAncestor(cur); err != nil {
		return "", err
	}
	for rest := split(path); len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case ".":
			continue
		case "..":
			cur = filepath.Dir(cur) // cur has no links, so this is its real parent
			continue
		}
		next := filepath.Join(cur, name)
		if len(rest) == 0 && !followLast {
			return next, nil
		}
		fi, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			if links++; links > maxLinks {
				return "", fmt.Errorf("%q: terlalu banyak symlink", path)
			}
			// In a sticky folder, users can still replace their own links.
			if err := checkOwner(fi); err != nil {
				return "", fmt.Errorf("symlink %q: %w", next, err)
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				cur = "/"
			}
			rest = append(split(target), rest...)
			continue
		}
		if len(rest) == 0 {
			return next, nil
		}
		if err := checkAncestor(next); err != nil {
			return "", err
		}
		cur = next
	}
	return cur, nil
}

func checkAncestor(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	uid, err := ownerOf(fi)
	if err == nil {
		err = checkAncestorMode(uid, fi.Mode())
	}
	if err != nil {
		return fmt.Errorf("folder %q: %w", dir, err)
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

func ownerOf(fi fs.FileInfo) (uint32, error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("%w: pemilik tidak diketahui", ErrInsecure)
	}
	return st.Uid, nil
}

func checkOwner(fi fs.FileInfo) error {
	uid, err := ownerOf(fi)
	if err != nil {
		return err
	}
	return checkMode(uid, 0) // the mode of a link means nothing
}

func checkInfo(fi fs.FileInfo) error {
	uid, err := ownerOf(fi)
	if err != nil {
		return err
	}
	return checkMode(uid, fi.Mode())
}

// checkAncestorMode is the looser rule for folders above the checked one: in a
// sticky folder users may add entries, but not replace those of root.
func checkAncestorMode(uid uint32, mode fs.FileMode) error {
	if mode&fs.ModeSticky != 0 {
		mode &^= 0o022
	}
	return checkMode(uid, mode)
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
