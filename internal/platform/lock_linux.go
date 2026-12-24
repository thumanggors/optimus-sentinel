package platform

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// Lock creates the file at path if needed and holds it until the result is closed
// or the process ends. It returns ErrLocked while someone else does.
func Lock(path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	switch {
	case err == nil:
		return f, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		err = ErrLocked
	default:
		err = &os.PathError{Op: "flock", Path: path, Err: err}
	}
	f.Close()
	return nil, err
}
