package service

import (
	"errors"

	"optimus-sentinel/internal/store"
)

// ManualSteps tells how to install and remove the service here.
const ManualSteps = `Di Linux, service dipasang lewat systemd, bukan lewat perintah ini.

Pasang, sebagai root, dari folder proyek (belum pernah diuji):
  install -m 0755 dist/sentineld /usr/local/bin/sentineld
  groupadd --system --force sentinel
  install -d -o root -g sentinel -m 0750 /var/lib/optimus-sentinel
  install -m 0644 packaging/linux/sentineld.service /etc/systemd/system/
  systemctl daemon-reload
  systemctl enable --now sentineld

Periksa:
  systemctl status sentineld
  journalctl -u sentineld

Hapus (folder data tidak disentuh):
  systemctl disable --now sentineld
  rm /etc/systemd/system/sentineld.service
  systemctl daemon-reload
`

var errManual = errors.New("pakai systemd")

// Install is not available on Linux, see ManualSteps.
func Install(InstallOptions) (Installed, error) { return Installed{}, errManual }

// Uninstall is not available on Linux, see ManualSteps.
func Uninstall() error { return errManual }

// The parts for the Windows installer are not available on Linux either.
func Precheck() (string, error)           { return "", errManual }
func CheckData(bool) (store.State, error) { return store.State{}, errManual }
func CloseApp() (int, error)              { return 0, errManual }
func DeleteData() error                   { return errManual }

// Host does nothing: systemd needs no protocol, and keeps what is written to stderr.
func Host(Program) (code int, hosted bool) { return 0, false }
