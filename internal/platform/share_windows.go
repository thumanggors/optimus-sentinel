package platform

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// LookupUser returns the SID of a user account and its full name, DOMAIN\name.
// Groups are refused, because whoever gets access through it is meant to be one
// person.
func LookupUser(name string) (sid *windows.SID, account string, err error) {
	sid, _, kind, err := windows.LookupSID("", name)
	if err != nil {
		return nil, "", fmt.Errorf("pengguna %q tidak ditemukan: %w", name, err)
	}
	if kind != windows.SidTypeUser {
		return nil, "", fmt.Errorf("%q bukan akun pengguna", name)
	}
	// Windows may have found another account than the one that was meant.
	short, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return nil, "", fmt.Errorf("nama lengkap akun %q tidak bisa dibaca: %w", name, err)
	}
	return sid, domain + `\` + short, nil
}

// ShareRead lets one user read the file at path. SYSTEM and Administrators keep
// full control, and every other access is removed.
func ShareRead(path string, user *windows.SID) error {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;" + user.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Without FILE_FLAG_BACKUP_SEMANTICS this opens no folder.
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.PathError{Op: "CreateFile", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	return windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
