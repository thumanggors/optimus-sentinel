package platform

import (
	"path/filepath"
	"testing"
)

// A second instance must get past SecureDataDir to say that the folder is in use.
func TestLockedFileCanStillBeInspected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	lock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, _, err := open(path); err != nil {
		t.Error(err)
	}
}
