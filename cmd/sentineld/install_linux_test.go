package main

import (
	"strings"
	"testing"
)

func TestInstallPointsToSystemd(t *testing.T) {
	for _, args := range [][]string{{"install"}, {"install", "--user", "a"}, {"uninstall"}, {"precheck"}, {"check-data"}, {"close-app"}, {"delete-data", "--yes"}} {
		code, _, stderr := exec(t, "", args...)
		if code != 2 || !strings.Contains(stderr, "systemctl") {
			t.Errorf("%q: code %d, stderr %q", args, code, stderr)
		}
	}
}
