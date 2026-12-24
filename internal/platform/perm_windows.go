package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// newDirSDDL gives SYSTEM and Administrators full control, blocks inherited
// entries, and makes Administrators the owner.
const newDirSDDL = "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// Values from winnt.h that x/sys does not define.
const (
	fileDeleteChild = 0x40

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

// replaceMask lists the rights that let someone rename or delete a folder, or
// one inside it, or grant themselves those rights.
const replaceMask = windows.DELETE | fileDeleteChild | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL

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

// checkVolume accepts only local drive letters. On other path forms the
// folders above the file cannot be checked reliably, and opening a network path
// would send this account's credentials to another machine.
func checkVolume(path string, driveType func(root *uint16) uint32) error {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' {
		return fmt.Errorf("%w: path harus diawali huruf drive, misalnya C:", ErrInsecure)
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return err
	}
	if driveType(root) == windows.DRIVE_REMOTE {
		return fmt.Errorf("%w: %s adalah drive jaringan", ErrInsecure, vol)
	}
	return nil
}

// checkAncestors checks every folder above path. It starts at the drive root,
// so nothing is opened through a folder that has not passed yet.
func checkAncestors(path string) error {
	if err := checkVolume(path, windows.GetDriveType); err != nil {
		return err
	}
	var dirs []string
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for _, dir := range slices.Backward(dirs) {
		if err := inspectAncestor(dir); err != nil {
			return fmt.Errorf("folder %q: %w", dir, err)
		}
	}
	return nil
}

func inspectAncestor(dir string) error {
	_, sd, err := open(dir)
	if err != nil {
		return err
	}
	return checkAncestorDescriptor(sd, dir == filepath.Dir(dir))
}

func checkFile(path string, inspect func(path string) (isDir bool, err error)) error {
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
	return checkEntries(dir, inspect)
}

// checkEntries inspects what lies directly in dir, because Windows loads DLLs
// from the folder of the program.
func checkEntries(dir string, inspect func(path string) (isDir bool, err error)) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("isi folder %q tidak bisa diperiksa: %w", dir, err)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if _, err := inspect(path); err != nil {
			return fmt.Errorf("%q di folder program ditolak: %w", path, err)
		}
	}
	return nil
}

// inspect rejects links and anything a non-admin can change.
func inspect(path string) (isDir bool, err error) {
	isDir, sd, err := open(path)
	if err != nil {
		return false, err
	}
	return isDir, checkDescriptor(sd)
}

// open reads the type and permissions of path and rejects links. Both come from
// one handle, so they describe the same object.
func open(path string) (isDir bool, sd *windows.SECURITY_DESCRIPTOR, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, nil, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false, nil, &os.PathError{Op: "CreateFile", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false, nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, nil, fmt.Errorf("%w: berupa symlink atau junction", ErrInsecure)
	}
	sd, err = windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, nil, err
	}
	return info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0, sd, nil
}

// checkDescriptor accepts sd only if SYSTEM, Administrators or
// TrustedInstaller owns the object and nobody else may write to it. Deny
// entries never make an allow entry acceptable.
func checkDescriptor(sd *windows.SECURITY_DESCRIPTOR) error {
	return checkACL(sd, false, func(ace *windows.ACCESS_ALLOWED_ACE, sid *windows.SID) bool {
		// Inherited by new files as a grant to whoever creates them. Other
		// inherit-only entries do count: they would open up those files.
		template := isInheritOnly(ace) && sid.Equals(creatorOwnerSID)
		return template || ace.Mask&^readOnlyMask == 0
	})
}

// checkAncestorDescriptor is the looser rule for folders above the checked one.
// Users may add things there, as they can in ProgramData, but must not be able
// to replace what is already there. A drive root cannot be deleted or renamed.
func checkAncestorDescriptor(sd *windows.SECURITY_DESCRIPTOR, isRoot bool) error {
	mask := windows.ACCESS_MASK(replaceMask)
	if isRoot {
		mask &^= windows.DELETE
	}
	return checkACL(sd, true, func(ace *windows.ACCESS_ALLOWED_ACE, _ *windows.SID) bool {
		return ace.Mask&mask == 0
	})
}

func isInheritOnly(ace *windows.ACCESS_ALLOWED_ACE) bool {
	return ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
}

// checkACL requires a trusted owner, and requires harmless to accept every
// allow entry that names someone else. Inherit-only entries do not apply to the
// object itself, and skipInheritOnly leaves them out.
func checkACL(sd *windows.SECURITY_DESCRIPTOR, skipInheritOnly bool, harmless func(*windows.ACCESS_ALLOWED_ACE, *windows.SID) bool) error {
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
		if skipInheritOnly && isInheritOnly(ace) {
			continue
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE, aceDeniedObject, aceDeniedCallback, aceDeniedCallbackObject:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE, aceAllowedCallback: // same layout
		default:
			return fmt.Errorf("%w: jenis izin %d tidak dikenal", ErrInsecure, ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !isTrusted(sid) && !harmless(ace, sid) {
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
