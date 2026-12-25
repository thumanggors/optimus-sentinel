package platform

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Values of WTS_INFO_CLASS.
const (
	wtsUserName   = 5
	wtsDomainName = 7
)

var pWTSQuerySessionInformation = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

// Replaced in tests.
var querySession = func(class uint32) (string, error) {
	const currentServer, currentSession = 0, 0xFFFFFFFF
	var buf unsafe.Pointer
	var bytes uint32
	ok, _, err := pWTSQuerySessionInformation.Call(currentServer, currentSession, uintptr(class),
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&bytes)))
	if ok == 0 {
		return "", err
	}
	defer windows.WTSFreeMemory(uintptr(buf))
	return utf16Text(buf, bytes), nil
}

// utf16Text reads the text at p, up to its end or the end of the buffer.
func utf16Text(p unsafe.Pointer, bytes uint32) string {
	return windows.UTF16ToString(unsafe.Slice((*uint16)(p), bytes/2))
}

// SessionUser returns DOMAIN\name of the user of the desktop session that this
// process runs in. That is whoever is logged on, also if the process runs with the
// administrator account that was given to User Account Control.
func SessionUser() (string, error) {
	user, err := querySession(wtsUserName)
	if err != nil {
		return "", fmt.Errorf("pengguna sesi desktop ini tidak bisa dibaca: %w", err)
	}
	domain, err := querySession(wtsDomainName)
	if err != nil {
		return "", fmt.Errorf("domain pengguna sesi desktop ini tidak bisa dibaca: %w", err)
	}
	if user == "" || domain == "" {
		return "", errors.New("tidak ada pengguna yang login di sesi desktop ini")
	}
	return domain + `\` + user, nil
}
