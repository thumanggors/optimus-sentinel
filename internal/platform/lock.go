package platform

import "errors"

// ErrLocked means that another process, or another part of this one, holds the lock.
var ErrLocked = errors.New("sudah dipakai proses lain")
