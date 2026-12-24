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

func TestSecureDataDirCreates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	err := SecureDataDir(dir)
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
	if err := SecureDataDir(dir); err != nil {
		t.Errorf("second call: %v", err)
	}
}

func TestLinksAreRejected(t *testing.T) {
	// The target is admin-only, so only the link itself can be the reason.
	target := filepath.Dir(systemExe(t))
	base := t.TempDir()
	makers := map[string]func(link string) error{
		"junction": func(link string) error {
			return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
		},
		"symlink": func(link string) error { return os.Symlink(target, link) },
	}
	for name, make := range makers {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(base, name)
			if err := make(link); err != nil {
				if name == "junction" {
					t.Fatal(err)
				}
				t.Skipf("cannot create a symlink here: %v", err)
			}
			for what, err := range map[string]error{
				"SecureDataDir":              SecureDataDir(link),
				"SecureDataDir with slash":   SecureDataDir(link + `\`),
				"CheckAdminOnly through dir": CheckAdminOnly(filepath.Join(link, filepath.Base(systemExe(t)))),
			} {
				if !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "berupa symlink") {
					t.Errorf("%s: err = %v", what, err)
				}
			}
		})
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
	if err := CheckAdminOnly(systemExe(t)); err != nil {
		t.Errorf("system file: %v", err)
	}
	if err := CheckAdminOnly(filepath.Dir(systemExe(t))); !errors.Is(err, ErrInsecure) {
		t.Errorf("folder instead of file: %v", err)
	}
	mine := filepath.Join(t.TempDir(), "smartctl.exe")
	if err := CheckAdminOnly(mine); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	if err := os.WriteFile(mine, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := CheckAdminOnly(mine); !errors.Is(err, ErrInsecure) {
		t.Errorf("user file: %v", err)
	}
}
