// Package platform holds the parts that differ between Windows and Linux.
package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// ErrInsecure means someone other than an administrator can change the path.
var ErrInsecure = errors.New("bisa diubah oleh pengguna selain admin")

// SecureDataDir creates path with admin-only permissions. An existing folder
// is only checked, together with everything in it, and is never changed.
// The parent folder must exist.
//
// Passing means that only administrators can write there now. It does not
// prove who wrote the files that were already there.
func SecureDataDir(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("folder data %q: %w: path harus absolut", path, ErrInsecure)
	}
	path = filepath.Clean(path)
	if err := createDir(path); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("folder data %q tidak bisa dibuat: %w", path, err)
	}
	if err := checkTree(path, inspect); err != nil {
		return fmt.Errorf("folder data ditolak: %w", err)
	}
	return nil
}

// CheckAdminOnly checks that only administrators can change the file at path
// or the folder that holds it. Folders further up are not checked.
func CheckAdminOnly(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("file %q: %w: path harus absolut", path, ErrInsecure)
	}
	return checkFile(filepath.Clean(path))
}

// checkTree inspects root and every entry below it. A user can plant a
// database, config or link before the folder itself is secured, and such an
// entry keeps its own owner and permissions.
func checkTree(root string, inspect func(path string) (isDir bool, err error)) error {
	return filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		isDir, err := inspect(path)
		if err == nil {
			err = walkErr
		}
		switch {
		case path != root && errors.Is(err, fs.ErrNotExist):
			return nil // SQLite removes its side files while running
		case err != nil:
			return fmt.Errorf("%q: %w", path, err)
		case path == root && !isDir:
			return fmt.Errorf("%q: %w: bukan folder", path, ErrInsecure)
		}
		return nil
	})
}
