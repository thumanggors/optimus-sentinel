package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/store"
)

// What the Windows installer needs besides Install and Uninstall. It is here and not
// in the script of the installer, so that it can be tested.

const appFile = "sentinel.exe"

// Precheck looks for reasons that would make Install refuse the session user and the
// data of the service that is installed now. It changes nothing, and returns the
// account that Install would use.
func Precheck() (account string, err error) {
	in, err := newRealInstaller()
	if err != nil {
		return "", err
	}
	return in.precheck()
}

func (in *installer) precheck() (account string, err error) {
	if err := in.checkBinary(in.exe); err != nil {
		return "", fmt.Errorf("program ini tidak bisa dijadikan service: %w", err)
	}
	_, account, err = in.account(InstallOptions{SessionUser: true})
	if err != nil {
		return "", err
	}
	// secureDir would create it.
	if _, err := os.Lstat(in.dir); err == nil {
		if err := in.secureDir(in.dir); err != nil {
			return "", err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	c, err := config.Load(in.dir)
	if err != nil {
		return "", err
	}
	if err := in.checkBinary(c.Smartctl); err != nil {
		return "", fmt.Errorf("smartctl tidak dipakai: %w", err)
	}
	return account, nil
}

var dataPatience = 15 * time.Second

// CheckData tells whether this program can read the database of the service and whether
// a program has it open. The service also runs without its database, so that it is not
// enough to look at the service. It changes nothing. With wait it gives the service some
// time to open and migrate the database.
func CheckData(wait bool) (store.State, error) {
	patience := time.Duration(0)
	if wait {
		patience = dataPatience
	}
	return checkData(filepath.Join(platform.DefaultDataDir(), dbName), patience)
}

func checkData(path string, patience time.Duration) (store.State, error) {
	for end := time.Now().Add(patience); ; time.Sleep(200 * time.Millisecond) {
		s, err := store.Check(path)
		if err == nil && s.InUse && s.Version >= s.Supported || !time.Now().Before(end) {
			if err != nil {
				err = fmt.Errorf("database tidak bisa dibaca: %w", err)
			}
			return s, err
		}
	}
}

// DeleteData deletes the data folder. It refuses while the service is installed, and
// if a user could have changed the folder or anything in it.
func DeleteData() error { return deleteData(scm{}, platform.DefaultDataDir(), platform.SecureDataDir) }

var lockPatience = 15 * time.Second // the process of the service may still be ending

func deleteData(m manager, dir string, secure func(path string) error) error {
	switch exists, err := m.Exists(Name); {
	case err != nil:
		return err
	case exists:
		return fmt.Errorf("service %s masih terpasang, jalankan uninstall dulu", Name)
	}
	// secure would create it.
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := secure(dir); err != nil {
		return err
	}
	for end := time.Now().Add(lockPatience); ; {
		lock, err := platform.Lock(filepath.Join(dir, lockName))
		if err == nil {
			lock.Close()
			break
		}
		if !errors.Is(err, platform.ErrLocked) || time.Now().After(end) {
			return fmt.Errorf("folder data %q: %w", dir, err)
		}
	}
	// It deletes links, but nothing behind them.
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("folder data %q tidak terhapus seluruhnya: %w", dir, err)
	}
	return nil
}

// CloseApp ends every sentinel.exe that runs from the folder of this program, in all
// sessions, and returns how many there were.
func CloseApp() (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("lokasi program tidak diketahui: %w", err)
	}
	seeAllProcesses()
	return closeApp(filepath.Join(filepath.Dir(exe), appFile))
}

var (
	closePatience = 5 * time.Second

	pFindWindowEx = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")
	pPostMessage  = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")

	// Replaced in tests.
	askToClose  = closeWindows
	openProcess = func(access, pid uint32) (windows.Handle, error) { return windows.OpenProcess(access, false, pid) }
)

func closeApp(path string) (closed int, err error) {
	target, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// The window starts the icon, so one more may appear while the others are closed.
	for range 5 {
		found, err := closeAll(path, target)
		if err != nil || found == 0 {
			return closed, err
		}
		closed += found
	}
	return closed, fmt.Errorf("%s terus dimulai lagi", appFile)
}

func closeAll(path string, target os.FileInfo) (found int, err error) {
	pids, err := processes(target.Name())
	if err != nil {
		return 0, err
	}
	var handles []windows.Handle
	defer func() {
		for _, h := range handles {
			windows.CloseHandle(h)
		}
	}()
	open := map[uint32]windows.Handle{}
	for _, pid := range pids {
		h, err := openProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, pid)
		if err != nil {
			// It has ended, or it is protected even from an administrator, which the
			// program of this folder is not.
			continue
		}
		handles = append(handles, h) // keeps the id from passing on to another process
		if !runs(h, path, target) {
			continue
		}
		if h, err = openProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, pid); errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			continue // it has ended
		} else if err != nil {
			return 0, fmt.Errorf("proses %s dengan ID %d tidak bisa ditutup: %w", appFile, pid, err)
		}
		handles = append(handles, h)
		open[pid] = h
	}
	for pid := range open {
		askToClose(pid)
	}
	end := time.Now().Add(closePatience)
	for pid, h := range open {
		if ended(h, time.Until(end)) {
			continue
		}
		// Windows does not pass messages on to other sessions.
		if err := windows.TerminateProcess(h, 1); err != nil && !ended(h, 0) {
			return 0, fmt.Errorf("proses %s dengan ID %d tidak bisa ditutup: %w", appFile, pid, err)
		}
		if !ended(h, closePatience) {
			return 0, fmt.Errorf("proses %s dengan ID %d tidak mau berhenti", appFile, pid)
		}
	}
	return len(open), nil
}

func ended(process windows.Handle, within time.Duration) bool {
	event, err := windows.WaitForSingleObject(process, uint32(max(within, 0).Milliseconds()))
	return err == nil && event == windows.WAIT_OBJECT_0
}

// processes returns the ids of all processes whose program has the name.
func processes(name string) ([]uint32, error) {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("daftar proses tidak bisa dibaca: %w", err)
	}
	defer windows.CloseHandle(list)
	var pids []uint32
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(list, &e); err == nil; err = windows.Process32Next(list, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), name) {
			pids = append(pids, e.ProcessID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("daftar proses tidak bisa dibaca: %w", err)
	}
	return pids, nil
}

// runs tells whether the program of a process is the target, whose path is own. A
// program whose path or file cannot be read is not.
func runs(process windows.Handle, own string, target os.FileInfo) bool {
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(process, 0, &path[0], &size) != nil {
		return false
	}
	// Looking at a file on a server would send the credentials of the administrator there.
	name := windows.UTF16ToString(path[:size])
	if !sameDrive(name, own) {
		return false
	}
	info, err := os.Stat(name)
	return err == nil && os.SameFile(info, target)
}

// sameDrive tells whether both are absolute paths on the same drive letter.
func sameDrive(path, own string) bool {
	drive := filepath.VolumeName(path)
	return len(drive) == 2 && drive[1] == ':' && filepath.IsAbs(path) && strings.EqualFold(drive, filepath.VolumeName(own))
}

// closeWindows asks the icon and the window of a process to close. Both do so.
func closeWindows(pid uint32) {
	const wmClose = 0x0010
	for _, class := range []string{"OptimusSentinelTray", "OptimusSentinelWindow"} {
		name, _ := windows.UTF16PtrFromString(class)
		var hwnd uintptr
		for {
			hwnd, _, _ = pFindWindowEx.Call(0, hwnd, uintptr(unsafe.Pointer(name)), 0)
			if hwnd == 0 {
				break
			}
			var owner uint32
			if windows.GetWindowThreadProcessId(windows.HWND(hwnd), &owner); owner == pid {
				pPostMessage.Call(hwnd, wmClose, 0, 0)
			}
		}
	}
}

// seeAllProcesses lets an administrator open the processes of other users. Without it
// those are skipped.
func seeAllProcesses() {
	var token windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES, &token) != nil {
		return
	}
	defer token.Close()
	name, _ := windows.UTF16PtrFromString("SeDebugPrivilege")
	p := windows.Tokenprivileges{PrivilegeCount: 1}
	p.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	if windows.LookupPrivilegeValue(nil, name, &p.Privileges[0].Luid) == nil {
		windows.AdjustTokenPrivileges(token, false, &p, 0, nil, nil)
	}
}
