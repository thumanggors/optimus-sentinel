package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func currentUser(t *testing.T) *windows.SID {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid
}

// setDACL also works for the owner of a path that gives them no access.
func setDACL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestShareReadGivesOneUserReadOnly(t *testing.T) {
	sid := currentUser(t)
	dir := t.TempDir()
	path, other := filepath.Join(dir, "api.token"), filepath.Join(dir, "sentinel.db")
	for _, p := range []string{path, other} {
		if err := os.WriteFile(p, []byte("isi"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// An earlier installation may have given it to someone else.
	setDACL(t, path, "D:P(A;;FA;;;"+sid.String()+")(A;;FR;;;BU)")
	otherACL := sddlOf(t, other)
	for range 2 { // the second time as when installing again
		if err := ShareRead(path, sid); err != nil {
			t.Fatal(err)
		}
	}

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	want, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;" + sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	// AI only records how the list was set.
	if strings.Replace(sd.String(), "D:PAI", "D:P", 1) != want.String() {
		t.Errorf("ACL %s, want %s", sd, want)
	}
	if got := sddlOf(t, other); got != otherACL {
		t.Errorf("another file changed: %s", got)
	}
	// The service must still accept a data folder with this entry in it.
	service, err := windows.SecurityDescriptorFromString("O:BA" + sd.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := checkDescriptor(service); err != nil {
		t.Error(err)
	}
	if err := ShareRead(dir, sid); err == nil {
		t.Error("a folder was accepted")
	}
}

// The folder itself gives the user nothing. The token is still reachable by its
// full path, because Windows lets everyone pass through folders by default.
func TestSharedFileIsReachableInAClosedFolder(t *testing.T) {
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("an elevated account may enter the folder anyway")
	}
	sid := currentUser(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "api.token")
	if err := os.WriteFile(path, []byte("isi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ShareRead(path, sid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // the owner may always change the permissions back
		setDACL(t, dir, "D:P(A;OICI;FA;;;"+sid.String()+")")
		setDACL(t, path, "D:P(A;;FA;;;"+sid.String()+")")
	})
	setDACL(t, dir, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if _, err := os.ReadDir(dir); err == nil {
		t.Fatal("the folder is not closed")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "isi" {
		t.Errorf("content %q, %v", b, err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err == nil {
		t.Error("the user can write")
	}
}

func TestLookupUser(t *testing.T) {
	sid := currentUser(t)
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		t.Fatal(err)
	}
	full := domain + `\` + account
	for _, name := range []string{full, strings.ToUpper(full)} {
		got, resolved, err := LookupUser(name)
		if err != nil || !got.Equals(sid) || resolved != full {
			t.Errorf("%q gave %v %q, %v", name, got, resolved, err)
		}
	}
	everyone, _, _, err := mustSID("S-1-1-0").LookupAccount("")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", everyone, `NT AUTHORITY\SYSTEM`, "optimus-sentinel-no-such-user"} {
		if sid, _, err := LookupUser(name); err == nil {
			t.Errorf("%q gave %s", name, sid)
		}
	}
}
