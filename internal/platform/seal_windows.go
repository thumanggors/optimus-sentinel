package platform

import (
	"bytes"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Seal encrypts a secret with DPAPI. Only the account that sealed it can read
// it again, on this machine; for the service that account is SYSTEM. An empty
// secret stays empty.
func Seal(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	in := blob(plain)
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("rahasia tidak bisa disegel: %w", err)
	}
	return takeBlob(out), nil
}

// Unseal reverses Seal.
func Unseal(sealed []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, nil
	}
	in := blob(sealed)
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("rahasia tidak bisa dibuka (disegel oleh akun atau komputer lain, atau rusak): %w", err)
	}
	return takeBlob(out), nil
}

func blob(b []byte) windows.DataBlob {
	return windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

// takeBlob copies what DPAPI returned, then wipes and frees the original.
func takeBlob(b windows.DataBlob) []byte {
	mem := unsafe.Slice(b.Data, b.Size)
	out := bytes.Clone(mem)
	clear(mem)
	windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return out
}
