package platform

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCheckDescriptor(t *testing.T) {
	const ti = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	good := map[string]string{
		"new folder":             newDirSDDL,
		"users read":             "O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)",
		"system owner":           "O:SYD:(A;;FA;;;SY)",
		"trusted installer":      "O:" + ti + "D:(A;;FA;;;" + ti + ")(A;;FA;;;SY)",
		"creator owner template": "O:BAD:(A;;FA;;;SY)(A;OICIIO;GA;;;CO)",
		"users inherit read":     "O:BAD:(A;;FA;;;SY)(A;OICIIO;GXGR;;;BU)",
		"deny entry":             "O:BAD:(D;;FA;;;BU)(A;;FA;;;SY)",
		"empty DACL":             "O:BAD:",
	}
	bad := map[string]string{
		"users full":              "O:BAD:(A;;FA;;;SY)(A;;FA;;;BU)",
		"everyone write data":     "O:BAD:(A;;FA;;;SY)(A;;0x2;;;WD)",
		"users own":               "O:BUD:(A;;FA;;;SY)",
		"no DACL":                 "O:BA",
		"null DACL":               "O:BAD:NO_ACCESS_CONTROL",
		"no owner":                "D:(A;;FA;;;SY)",
		"append":                  "O:BAD:(A;;0x4;;;BU)",
		"write EA":                "O:BAD:(A;;0x10;;;BU)",
		"delete child":            "O:BAD:(A;;0x40;;;BU)",
		"write attributes":        "O:BAD:(A;;0x100;;;BU)",
		"delete":                  "O:BAD:(A;;SD;;;BU)",
		"write DACL":              "O:BAD:(A;;WD;;;BU)",
		"write owner":             "O:BAD:(A;;WO;;;BU)",
		"generic write":           "O:BAD:(A;;GW;;;BU)",
		"generic all":             "O:BAD:(A;;GA;;;BU)",
		"users inherit write":     "O:BAD:(A;;FA;;;SY)(A;OICIIO;FA;;;BU)",
		"creator owner effective": "O:BAD:(A;;FA;;;CO)",
		"deny does not excuse":    "O:BAD:(D;;FA;;;BU)(A;;FA;;;BU)",
		"conditional allow":       `O:BAD:(XA;;FA;;;BU;(Member_of {SID(BU)}))`,
		"object allow":            "O:BAD:(OA;;FA;bf967aba-0de6-11d0-a285-00aa003049e2;;BU)",
	}
	parse := func(t *testing.T, sddl string) *windows.SECURITY_DESCRIPTOR {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		return sd
	}
	for name, sddl := range good {
		t.Run(name, func(t *testing.T) {
			if err := checkDescriptor(parse(t, sddl)); err != nil {
				t.Errorf("%s: %v", sddl, err)
			}
		})
	}
	for name, sddl := range bad {
		t.Run(name, func(t *testing.T) {
			if err := checkDescriptor(parse(t, sddl)); !errors.Is(err, ErrInsecure) {
				t.Errorf("%s: err = %v", sddl, err)
			}
		})
	}
}

func sddlOf(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func TestSecureDataDirLeavesUserFolderAlone(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(file, []byte("isi"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirACL, fileACL := sddlOf(t, dir), sddlOf(t, file)

	if err := SecureDataDir(dir); !errors.Is(err, ErrInsecure) {
		t.Fatalf("err = %v", err)
	}

	if got := sddlOf(t, dir); got != dirACL {
		t.Errorf("folder ACL changed:\n%s\n%s", dirACL, got)
	}
	if got := sddlOf(t, file); got != fileACL {
		t.Errorf("file ACL changed:\n%s\n%s", fileACL, got)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "isi" {
		t.Errorf("content = %q, %v", b, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("entries = %v, %v", entries, err)
	}
}

func TestCreateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	err := createDir(dir)
	if !windows.GetCurrentProcessToken().IsElevated() {
		// Administrators cannot be made the owner, so nothing may be left behind.
		if err == nil {
			t.Error("created without elevation")
		}
		if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("folder left behind: %v", statErr)
		}
		t.Skipf("creation itself needs elevation: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := checkTree(dir, inspect); err != nil {
		t.Errorf("new folder: %v", err)
	}
	if err := createDir(dir); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second call: %v", err)
	}
}

func TestCheckAncestorDescriptor(t *testing.T) {
	const (
		ti = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
		// Copied from a real Windows 11 machine.
		driveC      = "O:" + ti + "D:PAI(A;;LC;;;AU)(A;OICIIO;SDGXGWGR;;;AU)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)(A;;0x1000a1;;;S-1-15-3-65536-1888954469-739942743-1668119174-2468466756-4239452838-1296943325-355587736-700089176)"
		programData = "O:SYD:PAI(A;OICIIO;GA;;;CO)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)(A;CI;DCLCRPCR;;;BU)"
	)
	for _, tc := range []struct {
		name, sddl string
		root, ok   bool
	}{
		{"drive C", driveC, true, true},
		{"ProgramData", programData, false, true},
		{"delete on the root", "O:BAD:(A;;SD;;;AU)", true, true},
		{"delete", "O:BAD:(A;;SD;;;AU)", false, false},
		{"users modify", "O:BAD:(A;;FA;;;BA)(A;OICI;0x1301bf;;;AU)", false, false},
		{"delete child", "O:BAD:(A;;0x40;;;BU)", false, false},
		{"delete child on the root", "O:BAD:(A;;0x40;;;BU)", true, false},
		{"write DACL", "O:BAD:(A;;WD;;;BU)", false, false},
		{"write owner", "O:BAD:(A;;WO;;;BU)", false, false},
		{"generic all", "O:BAD:(A;;GA;;;BU)", false, false},
		{"users own", "O:BUD:(A;;FA;;;SY)", false, false},
		{"no DACL", "O:BA", false, false},
		{"object allow for children", "O:BAD:(OA;OICIIO;0x1;bf967aba-0de6-11d0-a285-00aa003049e2;;BU)", false, true},
		{"object allow", "O:BAD:(OA;;0x1;bf967aba-0de6-11d0-a285-00aa003049e2;;BU)", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			err = checkAncestorDescriptor(sd, tc.root)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrInsecure) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestRealAncestorsAreAccepted(t *testing.T) {
	// These need not exist, only the folders above them.
	for _, p := range []string{DefaultDataDir(), filepath.Dir(filepath.Dir(DefaultSmartctl()))} {
		if err := checkAncestors(p); err != nil {
			t.Error(err)
		}
	}
}

func TestLinksAreRejected(t *testing.T) {
	// The target is admin-only, so only the link itself can be the reason.
	target := filepath.Dir(filepath.Dir(systemExe(t)))
	base := t.TempDir()
	makers := map[string]func(link string) error{
		"junction": func(link string) error {
			return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
		},
		"symlink": func(link string) error { return os.Symlink(target, link) },
	}
	for name, create := range makers {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(base, name)
			if err := create(link); err != nil {
				if name == "junction" {
					t.Fatal(err)
				}
				t.Skipf("cannot create a symlink here: %v", err)
			}
			// Folders above the link are the user's own, so the public
			// functions may stop there. These two look at the link itself.
			for what, err := range map[string]error{
				"data folder": checkTree(link, inspect),
				"ancestor":    inspectAncestor(link),
			} {
				if !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "berupa symlink") {
					t.Errorf("%s: err = %v", what, err)
				}
			}
			for what, err := range map[string]error{
				"SecureDataDir":              SecureDataDir(link),
				"SecureDataDir with slash":   SecureDataDir(link + `\`),
				"SecureDataDir below link":   SecureDataDir(filepath.Join(link, "data")),
				"CheckAdminOnly link folder": CheckAdminOnly(filepath.Join(link, "explorer.exe")),
				"CheckAdminOnly above":       CheckAdminOnly(filepath.Join(link, "System32", "cmd.exe")),
			} {
				// The wording shows that a folder above was the reason.
				if !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "ditolak: folder ") {
					t.Errorf("%s: err = %v", what, err)
				}
			}
		})
	}
}

func TestOnlyLocalDriveLetters(t *testing.T) {
	for _, p := range []string{
		`\\?\C:\Windows\System32\cmd.exe`, `\\.\C:\Windows\System32\cmd.exe`,
		`\\127.0.0.1\C$\Windows\System32\cmd.exe`, `\\?\UNC\127.0.0.1\C$\x`,
	} {
		if err := CheckAdminOnly(p); !errors.Is(err, ErrInsecure) {
			t.Errorf("CheckAdminOnly(%s) = %v", p, err)
		}
		if err := SecureDataDir(p); !errors.Is(err, ErrInsecure) {
			t.Errorf("SecureDataDir(%s) = %v", p, err)
		}
	}
	drive := func(kind uint32) func(*uint16) uint32 { return func(*uint16) uint32 { return kind } }
	if err := checkVolume(`Z:\data`, drive(windows.DRIVE_REMOTE)); !errors.Is(err, ErrInsecure) {
		t.Errorf("mapped network drive: %v", err)
	}
	if err := checkVolume(`Z:\data`, drive(windows.DRIVE_FIXED)); err != nil {
		t.Errorf("local drive: %v", err)
	}
}

func systemExe(t *testing.T) string {
	t.Helper()
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "cmd.exe")
}

func TestCheckAdminOnly(t *testing.T) {
	if err := CheckAdminOnly(filepath.Dir(systemExe(t))); !errors.Is(err, ErrInsecure) {
		t.Errorf("folder instead of file: %v", err)
	}
	missing := filepath.Join(filepath.Dir(systemExe(t)), "optimus-sentinel-no-such-file.exe")
	if err := CheckAdminOnly(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	mine := filepath.Join(t.TempDir(), "smartctl.exe")
	if err := os.WriteFile(mine, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := CheckAdminOnly(mine); !errors.Is(err, ErrInsecure) {
		t.Errorf("user file: %v", err)
	}
}

func TestCheckAdminOnlyInstalledSmartctl(t *testing.T) {
	if _, err := os.Stat(DefaultSmartctl()); err != nil {
		t.Skip("smartmontools is not installed")
	}
	if err := CheckAdminOnly(DefaultSmartctl()); err != nil {
		t.Error(err)
	}
}

func TestCheckFileRejectsPlantedLibrary(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"smartctl.exe", "version.dll"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(bad string) func(string) (bool, error) {
		return func(path string) (bool, error) {
			if filepath.Base(path) == bad {
				return false, ErrInsecure
			}
			return false, nil
		}
	}
	err := checkFile(filepath.Join(dir, "smartctl.exe"), reject("version.dll"))
	if !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "version.dll") {
		t.Errorf("err = %v", err)
	}
	if err := checkFile(filepath.Join(dir, "smartctl.exe"), reject("")); err != nil {
		t.Errorf("clean folder: %v", err)
	}
}
