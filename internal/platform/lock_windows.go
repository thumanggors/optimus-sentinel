package platform

import (
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Lock creates the file at path if needed and holds it until the result is closed
// or the process ends. It returns ErrLocked while someone else does.
func Lock(path string) (io.Closer, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for try := 1; ; try++ {
		// Share mode 0. Only reading is asked for, which also works on a full disk.
		h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
		switch {
		case err == nil:
			return os.NewFile(uintptr(h), path), nil
		case !errors.Is(err, windows.ERROR_SHARING_VIOLATION):
			return nil, &os.PathError{Op: "CreateFile", Path: path, Err: err}
		case try == 10:
			return nil, ErrLocked
		}
		time.Sleep(100 * time.Millisecond) // a virus scanner or backup may be reading it
	}
}
