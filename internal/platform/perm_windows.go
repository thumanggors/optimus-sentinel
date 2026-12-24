package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// newDirSDDL gives SYSTEM and Administrators full control, blocks inherited
// entries, and makes Administrators the owner.
const newDirSDDL = "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// ACE types from winnt.h that x/sys does not define.
const (
	aceDeniedObject         = 0x6
	aceAllowedCallback      = 0x9
	aceDeniedCallback       = 0xA
	aceDeniedCallbackObject = 0xC
)

// readOnlyMask lists the rights that cannot change anything. Every other right
// counts as write, including rights unknown to this code.
const readOnlyMask = windows.FILE_READ_DATA | windows.FILE_READ_EA | windows.FILE_EXECUTE |
	windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE |
	windows.GENERIC_READ | windows.GENERIC_EXECUTE

var (
	trustedSIDs = []*windows.SID{
		mustSID("S-1-5-18"),     // SYSTEM
		mustSID("S-1-5-32-544"), // Administrators
		mustSID("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"), // TrustedInstaller
	}
	creatorOwnerSID = mustSID("S-1-3-0")
)

func mustSID(s string) *windows.SID {
	sid, err := windows.StringToSid(s)
	if err != nil {
		panic(err)
	}
	return sid
}

// DefaultDataDir returns the data folder under ProgramData.
func DefaultDataDir() string {
	return filepath.Join(knownFolder(windows.FOLDERID_ProgramData, `C:\ProgramData`), "OptimusSentinel")
}

// DefaultSmartctl returns where the smartmontools installer puts smartctl.
func DefaultSmartctl() string {
	return filepath.Join(knownFolder(windows.FOLDERID_ProgramFiles, `C:\Program Files`), "smartmontools", "bin", "smartctl.exe")
}

// knownFolder asks Windows instead of reading the environment, because a user
// can override environment variables for programs started from their session.
func knownFolder(id *windows.KNOWNFOLDERID, fallback string) string {
	if p, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT); err == nil && filepath.IsAbs(p) {
		return p
	}
	return fallback
}

// createDir sets the permissions in the same call that creates the folder, so
// there is no moment in which a user can write to it.
func createDir(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(newDirSDDL)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return windows.CreateDirectory(name, &sa)
}

func checkFile(path string) error {
	isDir, err := inspect(path)
	if err != nil {
		return fmt.Errorf("file %q ditolak: %w", path, err)
	}
	if isDir {
		return fmt.Errorf("file %q ditolak: %w: ini folder, bukan file", path, ErrInsecure)
	}
	dir := filepath.Dir(path)
	if _, err := inspect(dir); err != nil {
		return fmt.Errorf("folder %q ditolak: %w", dir, err)
	}
	return nil
}

// inspect rejects links and anything a non-admin can change. The attributes
// and permissions come from one handle, so both describe the same object.
func inspect(path string) (isDir bool, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false, &os.PathError{Op: "CreateFile", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, fmt.Errorf("%w: berupa symlink atau junction", ErrInsecure)
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	return info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0, checkDescriptor(sd)
}

// checkDescriptor accepts sd only if SYSTEM, Administrators or
// TrustedInstaller owns the object and nobody else may write to it. Deny
// entries never make an allow entry acceptable.
func checkDescriptor(sd *windows.SECURITY_DESCRIPTOR) error {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("%w: pemilik tidak diketahui", ErrInsecure)
	}
	if !isTrusted(owner) {
		return fmt.Errorf("%w: pemiliknya %s", ErrInsecure, owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil { // a missing DACL grants everyone full access
		return fmt.Errorf("%w: tidak punya daftar izin", ErrInsecure)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("%w: daftar izin tidak terbaca", ErrInsecure)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE, aceDeniedObject, aceDeniedCallback, aceDeniedCallbackObject:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE, aceAllowedCallback: // same layout
		default:
			return fmt.Errorf("%w: jenis izin %d tidak dikenal", ErrInsecure, ace.Header.AceType)
		}
		if ace.Mask&^readOnlyMask == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		// Inherited by new files as a grant to whoever creates them. Other
		// inherit-only entries do count: they would open up those files.
		template := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.Equals(creatorOwnerSID)
		if !template && !isTrusted(sid) {
			return fmt.Errorf("%w: %s punya izin tulis", ErrInsecure, sid)
		}
	}
	return nil
}

func isTrusted(sid *windows.SID) bool {
	for _, t := range trustedSIDs {
		if sid.Equals(t) {
			return true
		}
	}
	return false
}
