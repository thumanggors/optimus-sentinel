package service

import (
	"os"
	"strings"
	"testing"
)

func TestUnitFile(t *testing.T) {
	data, err := os.ReadFile("../../packaging/linux/sentineld.service")
	must(t, err)
	lines := map[string]string{}
	section := ""
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
		}
		lines[line] = section
	}
	for line, section := range map[string]string{
		"StartLimitIntervalSec=0":                  "[Unit]",
		"ExecStart=/usr/local/bin/sentineld run":   "[Service]",
		"Restart=on-failure":                       "[Service]",
		"RestartSec=60":                            "[Service]",
		"ProtectSystem=strict":                     "[Service]",
		"ReadWritePaths=/var/lib/optimus-sentinel": "[Service]",
		"NoNewPrivileges=yes":                      "[Service]",
		"WantedBy=multi-user.target":               "[Install]",
	} {
		if lines[line] != section {
			t.Errorf("%s is in %q, want %s", line, lines[line], section)
		}
	}
	if strings.Contains(string(data), "PrivateDevices=") {
		t.Error("PrivateDevices hides the drives")
	}
}
