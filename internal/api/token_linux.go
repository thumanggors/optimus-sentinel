package api

import (
	"os"
	"syscall"
)

// shareWithGroup lets the group of the data folder read the token. For the
// service that is the sentinel group, whose members may use the API.
func shareWithGroup(f *os.File, dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil // stays readable by its owner only
	}
	if err := f.Chown(-1, int(st.Gid)); err != nil {
		return err
	}
	return f.Chmod(0o640)
}
