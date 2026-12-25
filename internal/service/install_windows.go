package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/api"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/session"
)

// ManualSteps is empty where Install and Uninstall work.
const ManualSteps = ""

// manager is the part of the Service Control Manager that is needed here. Tests
// replace it, so that they never touch a real service.
type manager interface {
	Exists(name string) (bool, error)
	// Create leaves no service behind when it fails. exe is not quoted.
	Create(name, exe string, args []string) error
	Start(name string) error // returns once the service runs
	Stop(name string) error  // returns once it has stopped, also if it did not run
	Delete(name string) error
}

type installer struct {
	manager     manager
	exe, dir    string
	checkBinary func(path string) error
	secureDir   func(path string) error
	sessionUser func() (string, error)
	lookup      func(user string) (sid *windows.SID, account string, err error)
	share       func(path string, user *windows.SID) error
}

func newRealInstaller() (*installer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("lokasi program tidak diketahui: %w", err)
	}
	return &installer{manager: scm{}, exe: exe, dir: platform.DefaultDataDir(),
		checkBinary: platform.CheckAdminOnly, secureDir: platform.SecureDataDir,
		sessionUser: platform.SessionUser, lookup: platform.LookupUser, share: platform.ShareRead}, nil
}

// Install registers this program as a service that runs as SYSTEM, and starts it.
func Install(o InstallOptions) (Installed, error) {
	in, err := newRealInstaller()
	if err != nil {
		return Installed{}, err
	}
	return in.install(o)
}

// Uninstall stops and removes the service. The data folder is left alone.
func Uninstall() error { return uninstall(scm{}) }

func (in *installer) install(o InstallOptions) (done Installed, err error) {
	// Whoever can change these files would become SYSTEM.
	if err := in.checkBinary(in.exe); err != nil {
		return done, fmt.Errorf("program ini tidak bisa dijadikan service: %w", err)
	}
	if o.Smartctl != "" {
		if err := in.checkBinary(o.Smartctl); err != nil {
			return done, fmt.Errorf("smartctl tidak dipakai: %w", err)
		}
	}
	user, account, err := in.account(o)
	if err != nil {
		return done, err
	}
	switch exists, err := in.manager.Exists(Name); {
	case err != nil:
		return done, err
	case exists:
		return done, fmt.Errorf("service %s sudah terpasang", Name)
	}

	kept, err := in.prepareData(o, user)
	if err != nil {
		return done, err
	}
	if err := in.manager.Create(Name, in.exe, []string{"run"}); err != nil {
		return done, in.dataRemains(err)
	}
	if err := in.manager.Start(Name); err != nil {
		if undo := remove(in.manager); undo != nil {
			return done, fmt.Errorf("%w; service juga tidak bisa dihapus lagi, jalankan uninstall: %w", err, undo)
		}
		return done, in.dataRemains(fmt.Errorf("%w; service sudah dihapus lagi", err))
	}
	return Installed{Account: account, TokenKept: kept}, nil
}

// account finds whoever may read the API token.
func (in *installer) account(o InstallOptions) (sid *windows.SID, name string, err error) {
	if o.SessionUser {
		if o.User, err = in.sessionUser(); err != nil {
			return nil, "", err
		}
	}
	return in.lookup(o.User)
}

func (in *installer) dataRemains(err error) error {
	return fmt.Errorf("%w; folder data %q tetap ada, jadi pemasangan berikutnya butuh --use-existing-data", err, in.dir)
}

// prepareData creates the data folder with the token and, if needed, the config.
// Files that are already there keep their content, also the token: tokenKept.
func (in *installer) prepareData(o InstallOptions, user *windows.SID) (tokenKept bool, err error) {
	if err := in.secureDir(in.dir); err != nil {
		return false, err
	}
	// Only now, because from here on no user can add anything.
	entries, err := os.ReadDir(in.dir)
	if err != nil {
		return false, fmt.Errorf("isi folder data tidak bisa diperiksa: %w", err)
	}
	if len(entries) > 0 && !o.UseExistingData {
		return false, fmt.Errorf("folder data %q sudah berisi file, dan asal file itu tidak bisa dipastikan. "+
			"Periksa isinya, lalu tambahkan --use-existing-data bila memang milik pemasangan sebelumnya", in.dir)
	}
	c, err := config.Load(in.dir)
	if err != nil {
		return false, err
	}
	if o.Smartctl != "" && !strings.EqualFold(filepath.Clean(o.Smartctl), filepath.Clean(c.Smartctl)) {
		for _, e := range entries {
			if strings.EqualFold(e.Name(), "config.json") {
				return false, errors.New("config.json yang sudah ada menyebut smartctl lain dan tidak diubah. " +
					"Pasang tanpa --smartctl, atau ubah dulu file itu")
			}
		}
		c.Smartctl = o.Smartctl
		if err := config.Save(in.dir, c); err != nil {
			return false, err
		}
	}
	// The service would refuse it too, but then it would already exist.
	if err := in.checkBinary(c.Smartctl); err != nil {
		return false, fmt.Errorf("smartctl tidak dipakai: %w", err)
	}
	for _, e := range entries {
		tokenKept = tokenKept || strings.EqualFold(e.Name(), session.TokenFile)
	}
	if _, err := api.EnsureToken(in.dir); err != nil {
		return false, err
	}
	if err := in.share(filepath.Join(in.dir, session.TokenFile), user); err != nil {
		return false, in.dataRemains(fmt.Errorf("izin baca token API tidak bisa diberikan: %w", err))
	}
	// The new files must pass the check that the service makes at every start. They
	// do not if Windows is set to make the person, not the group, their owner.
	if err := in.secureDir(in.dir); err != nil {
		return false, in.dataRemains(err)
	}
	return tokenKept, nil
}

func uninstall(m manager) error {
	switch exists, err := m.Exists(Name); {
	case err != nil:
		return err
	case !exists:
		return fmt.Errorf("service %s tidak terpasang", Name)
	}
	return remove(m)
}

func remove(m manager) error {
	if err := m.Stop(Name); err != nil {
		return err
	}
	return m.Delete(Name)
}
