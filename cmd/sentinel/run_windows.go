package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/notify"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/tray"
	"optimus-sentinel/internal/window"
)

const usage = `Pemakaian:
  sentinel [--port <n>] [--data <folder>]
  sentinel tray [--port <n>] [--data <folder>]

Tanpa perintah, dashboard dibuka di jendela aplikasi, dan tray dimulai bila belum
berjalan. tray menampilkan ikon di area notifikasi dan alert baru sebagai notifikasi.
`

const (
	appName = "Optimus Sentinel"

	// One of each for a session of a user, whatever the options are.
	trayMutex   = `Local\OptimusSentinelTray`
	windowMutex = `Local\OptimusSentinelWindow`

	otherWindowLimit = 10 * time.Second
	iconLimit        = 5 * time.Second // the taskbar may come later, or never
)

var commands = map[string]command{"": openWindow, "tray": showTray, linkCommand: openLink}

var errTaken = errors.New("sudah berjalan")

// Replaced in tests.
var (
	claim       = claimMutex
	isTaken     = mutexExists
	start       = startDetached
	raiseWindow = window.Raise
	runWindow   = window.Run
	runTray     = (*tray.Tray).Run
	tell        = messageBox

	urgentBlocked = tray.UrgentBlocked

	// registeredCommand returns what Windows starts for an address of scheme.
	registeredCommand = func(scheme string) (string, error) {
		k, err := registry.OpenKey(registry.CLASSES_ROOT, scheme, registry.QUERY_VALUE)
		if err != nil {
			return "", err
		}
		defer k.Close()
		if _, _, err := k.GetStringValue("URL Protocol"); err != nil { // not a scheme without it
			return "", err
		}
		command, err := registry.OpenKey(k, `shell\open\command`, registry.QUERY_VALUE)
		if err != nil {
			return "", err
		}
		defer command.Close()
		s, _, err := command.GetStringValue("")
		return s, err
	}

	// openSettings needs a thread that stays and has a message loop, as that of the icon.
	openSettings = func() error {
		// ShellExecute wants COM. It may go on after the call, so COM stays initialised.
		windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
		address, err := windows.UTF16PtrFromString("ms-settings:notifications")
		if err != nil {
			return err
		}
		return windows.ShellExecute(0, nil, address, nil, nil, windows.SW_SHOWNORMAL)
	}

	// allowForeground passes the right to the foreground, which a click gave to this
	// process, on to the next one.
	allowForeground = func() {
		const anyProcess = 0xFFFFFFFF
		pAllowSetForegroundWindow.Call(anyProcess)
	}

	// identify gives this process the AppUserModelID of the shortcut in the Start Menu,
	// so that the taskbar takes both for the same program.
	identify = func() {
		if id, err := windows.UTF16PtrFromString(tray.AppID); err == nil {
			pSetAppID.Call(uintptr(unsafe.Pointer(id)))
		}
	}
)

func openWindow(ctx context.Context, o options, _, _ io.Writer) int {
	if !isTaken(trayMutex) { // of two that start now, the mutex keeps one
		if err := start(append([]string{"tray"}, o.args()...)...); err != nil {
			tell("Notifikasi alert tidak bisa dimulai. " + err.Error())
		}
	}
	return showWindow(ctx, o, tell)
}

// openLink runs after a click on a toast, but any website or program can cause
// it too. So it only shows the window: no message, and no tray that the user has ended.
func openLink(ctx context.Context, o options, _, _ io.Writer) int {
	return showWindow(ctx, o, func(string) {})
}

func showWindow(ctx context.Context, o options, tell func(string)) int {
	// Only a build with a console gets here. There is nothing to save.
	defer context.AfterFunc(ctx, func() { os.Exit(exitFailed) })()
	identify()

	release, err := claimWindow()
	if err != nil {
		tell(err.Error())
		return exitFailed
	}
	if release == nil {
		return 0
	}
	defer release()
	state, err := notify.DefaultStatePath()
	if err == nil {
		err = runWindow(window.Options{Title: appName, DataPath: filepath.Join(filepath.Dir(state), "webview"),
			URL: o.client().DashboardURL})
	}
	switch {
	case errors.Is(err, window.ErrNoRuntime):
		tell("Jendela Optimus Sentinel memerlukan Microsoft Edge WebView2 Runtime, yang belum terpasang di komputer ini.\n\n" +
			"Unduh \"Evergreen Bootstrapper\" dari situs Microsoft, pasang, lalu buka lagi Optimus Sentinel:\n" +
			"https://developer.microsoft.com/microsoft-edge/webview2/")
	case err != nil:
		tell("Jendela tidak bisa dibuka. " + err.Error() + ".")
	default:
		return 0
	}
	return exitFailed
}

// claimWindow returns nil if there is a window already, which it brings to the front.
// That one may be only starting or closing.
func claimWindow() (release func(), err error) {
	for deadline := time.Now().Add(otherWindowLimit); ; time.Sleep(100 * time.Millisecond) {
		release, err := claim(windowMutex)
		switch {
		case err == nil:
			return release, nil
		case !errors.Is(err, errTaken):
			return nil, fmt.Errorf("Jendela tidak bisa dibuka. %w.", err)
		case raiseWindow():
			return nil, nil
		case time.Now().After(deadline):
			return nil, errors.New("Optimus Sentinel sudah berjalan, tetapi jendelanya tidak ditemukan. Coba lagi sebentar lagi.")
		}
	}
}

// linkOpensThis tells whether a link of the toasts opens the window that a tray with
// the options o belongs to: the link always starts the installed program without options.
func linkOpensThis(o options) bool {
	if o.port != defaultPort || o.data != platform.DefaultDataDir() {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	command, err := registeredCommand(tray.Scheme)
	return err == nil && strings.EqualFold(command, `"`+exe+`" `+linkCommand)
}

func showTray(ctx context.Context, o options, _, _ io.Writer) int {
	release, err := claim(trayMutex)
	if errors.Is(err, errTaken) {
		return 0
	}
	if err != nil {
		return exitFailed
	}
	defer release()
	state, err := notify.DefaultStatePath()
	if err != nil {
		return exitFailed
	}
	ctx, quit := context.WithCancel(ctx)
	defer quit()

	ready := make(chan struct{})
	t := &tray.Tray{OnQuit: quit, Link: linkOpensThis(o), OnReady: sync.OnceFunc(func() { close(ready) }), OnOpen: func() {
		allowForeground()
		if err := start(o.args()...); err != nil {
			go tell("Jendela tidak bisa dibuka. " + err.Error())
		}
	}, OnAllow: func() {
		allowForeground()
		if err := openSettings(); err != nil {
			go tell("Pengaturan Windows tidak bisa dibuka. " + err.Error())
		}
	}}
	p := &notify.Poller{Source: o.client(), Show: t.Notify, StatePath: state, Now: time.Now}
	// The shortcut in Startup is for all accounts. Those without access get no icon.
	if err := p.Step(ctx); errors.Is(err, client.ErrNoToken) {
		return 0
	}
	t.Tooltip = tooltip(p)
	polled := make(chan struct{})
	go func() {
		defer close(polled)
		defer quit() // if the token has gone since
		waitForIcon(ctx, ready)
		poll(ctx, p, func(error) { t.SetTooltip(tooltip(p)) })
	}()
	err = runTray(t, ctx)
	quit()
	<-polled
	if err != nil {
		return exitFailed
	}
	return 0
}

// waitForIcon ends when messages can be shown. Without a taskbar it ends all the same, so
// that the connection is watched.
func waitForIcon(ctx context.Context, ready <-chan struct{}) {
	limit := time.NewTimer(iconLimit)
	defer limit.Stop()
	select {
	case <-ready:
	case <-limit.C:
	case <-ctx.Done():
	}
}

func tooltip(p *notify.Poller) string {
	var problems []string
	if !p.Connected() {
		problems = append(problems, "tidak terhubung")
	}
	if urgentBlocked() {
		problems = append(problems, "alert kritis belum diizinkan saat Jangan Ganggu")
	}
	if len(problems) == 0 {
		return appName
	}
	return appName + ": " + strings.Join(problems, ", ")
}

// args returns the options for another process of this program.
func (o options) args() []string {
	return []string{"--port", strconv.Itoa(o.port), "--data", o.data}
}

// claimMutex returns errTaken if another process has the mutex. It ends with the
// process at the latest.
func claimMutex(name string) (release func(), err error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	switch {
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
		windows.CloseHandle(h)
		return nil, errTaken
	case errors.Is(err, windows.ERROR_ACCESS_DENIED): // one that runs as administrator
		return nil, errTaken
	case err != nil:
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

func mutexExists(name string) bool {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, p)
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	windows.CloseHandle(h)
	return true
}

// startDetached starts this program again, to live on without this process.
func startDetached(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe) // does not keep the present folder in use
	cmd.SysProcAttr = &syscall.SysProcAttr{NoInheritHandles: true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

var (
	pAllowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")
	pSetAppID                 = windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")
)

func messageBox(text string) {
	t, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	caption, _ := windows.UTF16PtrFromString(appName)
	windows.MessageBox(0, t, caption, windows.MB_OK|windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
}
