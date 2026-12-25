//go:build amd64

package window

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// Only the loader of go-webview2 is used. Its window cannot block navigations, new
// windows and downloads, does not say which page sent a message, has no private mode,
// and ends the process without a word when something fails.

// ErrNoRuntime means that WebView2 is not installed.
var ErrNoRuntime = errors.New("Microsoft Edge WebView2 Runtime belum terpasang")

type Options struct {
	Title    string
	DataPath string // folder for WebView2, made when it is missing
	URL      func(ctx context.Context) (string, error)
}

const (
	startWidth, startHeight = 1180, 800 // in units of 1/96 inch
	minWidth, minHeight     = 480, 480
	background              = 0x0F172A // --bg of the dashboard
)

// window is the native window with the browser in it. Everything runs on one thread.
type window struct {
	hwnd       uintptr
	controller *object // nil until WebView2 has started
	page       *object
	profile    *object
	view       *view
	err        error // why the window closed

	cleared  uintptr       // the callback for clear
	clearing []func(error) // who waits for it, in the order of asking

	mu    sync.Mutex
	queue []func()
}

// Run shows the dashboard until the window is closed. A process can call it once.
func Run(o Options) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// The loader asks Windows for WebView2Loader.dll by its name before it takes its
	// own copy. Nothing in the current folder or in PATH may answer to that.
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		return fmt.Errorf("pencarian DLL tidak bisa dibatasi: %w", err)
	}
	version, err := webviewloader.GetInstalledVersion()
	if err != nil {
		return fmt.Errorf("WebView2 Runtime tidak bisa diperiksa: %w", err)
	}
	if version == "" {
		return ErrNoRuntime
	}
	// S_FALSE: it was started before on this thread, and counts all the same.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return fmt.Errorf("COM tidak bisa dimulai: %w", err)
	}
	defer windows.CoUninitialize()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &window{}
	w.cleared = newCallback(func(result, _ uintptr) {
		done := w.clearing[0]
		w.clearing = w.clearing[1:]
		done(check(result))
	})
	w.view = &view{browser: w, url: o.URL, ctx: ctx, run: w.run, now: time.Now}
	if err := w.create(o.Title); err != nil {
		return err
	}
	if err := w.start(o.DataPath); err != nil {
		w.close(err)
	}
	if err := loop(); err != nil && w.err == nil {
		return fmt.Errorf("pesan Windows tidak bisa dibaca: %w", err)
	}
	return w.err
}

// run calls f on the thread of the window, from any goroutine.
func (w *window) run(f func()) {
	w.mu.Lock()
	w.queue = append(w.queue, f)
	w.mu.Unlock()
	postMessage(w.hwnd, wmRun)
}

func (w *window) runQueue() {
	w.mu.Lock()
	queue := w.queue
	w.queue = nil
	w.mu.Unlock()
	for _, f := range queue {
		f()
	}
}

func (w *window) close(err error) {
	if w.err == nil {
		w.err = err
	}
	destroyWindow(w.hwnd)
}

// start asks for the browser, which is there after two callbacks.
func (w *window) start(dataPath string) error {
	folder, err := windows.UTF16PtrFromString(dataPath)
	if err != nil {
		return err
	}
	failed := func(err error) { w.close(fmt.Errorf("WebView2 tidak bisa dimulai: %w", err)) }
	r, err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(nil, folder, 0, newCallback(func(result, environment uintptr) {
		err := check(result)
		if err == nil {
			err = w.createController(asObject(environment), func(controller *object, err error) {
				ready := func(err error) {
					if err != nil {
						failed(err)
						return
					}
					w.view.open()
				}
				if err == nil {
					err = w.setUp(controller, ready)
				}
				if err != nil {
					failed(err)
				}
			})
		}
		if err != nil {
			failed(err)
		}
	}))
	runtime.KeepAlive(folder)
	if err == nil {
		err = check(r)
	}
	if err != nil {
		return fmt.Errorf("WebView2 tidak bisa dimulai: %w", err)
	}
	return nil
}

// createController asks for private mode: nothing that a page stores, nor the session
// key, comes to the disk or into a later run.
func (w *window) createController(environment *object, done func(*object, error)) error {
	const createOptions, createWithOptions, putInPrivate = 20, 21, 6
	environment, err := environment.as("{ee0eb9df-6f12-46ce-b53f-3f47b9c928e0}") // ICoreWebView2Environment10
	if err != nil {
		return err
	}
	options, err := environment.get(createOptions)
	if err != nil {
		return err
	}
	if err := options.call(putInPrivate, 1); err != nil {
		return err
	}
	return environment.call(createWithOptions, w.hwnd, uintptr(unsafe.Pointer(options)), newCallback(func(result, controller uintptr) {
		if err := check(result); err != nil {
			done(nil, err)
			return
		}
		c := asObject(controller)
		c.call(1) // AddRef: it is only lent
		done(c, nil)
	}))
}

// setUp prepares the browser before it shows anything. If one of the protections
// cannot be set, the window does not open. ready follows only if setUp returns nil.
func (w *window) setUp(controller *object, ready func(error)) error {
	const getPage, getSettings, getProfile, addScript = 25, 3, 105, 27
	page, err := controller.get(getPage)
	if err != nil {
		return err
	}
	settings, err := page.get(getSettings)
	if err != nil {
		return err
	}
	settings, err = settings.as("{9e6b0e8f-86ad-4e81-8147-a9b5edb68650}") // ICoreWebView2Settings8
	if err != nil {
		return err
	}
	page13, err := page.as("{f75f09a8-667e-4983-88d6-c8773f315e84}") // ICoreWebView2_13
	if err != nil {
		return err
	}
	profile, err := page13.get(getProfile)
	if err != nil {
		return err
	}
	if w.profile, err = profile.as("{fa740d4b-5eae-4344-a8ad-74be31925397}"); err != nil { // ICoreWebView2Profile2
		return err
	}
	controller2, err := controller.as("{c979903e-d4ca-4228-92eb-47ee3fa96eab}") // ICoreWebView2Controller2
	if err != nil {
		return err
	}
	w.page = page

	const (
		putScriptDialogs, putStatusBar, putDevTools, putContextMenus, putHostObjects = 8, 10, 12, 14, 16
		putErrorPage, putPasswordAutosave, putAutofill, putReputationChecking        = 20, 26, 28, 36
	)
	for _, setting := range []int{putScriptDialogs, putStatusBar, putDevTools, putContextMenus, putHostObjects,
		putErrorPage, putPasswordAutosave, putAutofill,
		putReputationChecking, // sends addresses to Microsoft, and only one origin can be opened
	} {
		if err := settings.call(setting, 0); err != nil {
			return err
		}
	}
	if err := w.addEvents(controller); err != nil {
		return err
	}
	// Shown until a page has drawn something. The bytes are alpha, red, green, blue.
	const putBackground = 27
	if err := controller2.call(putBackground, 0xFF|(background>>16&0xFF)<<8|(background>>8&0xFF)<<16|(background&0xFF)<<24); err != nil {
		return err
	}
	w.controller = controller
	w.resize()
	w.focus()

	// Without window.sentinelCode the dashboard would take the window for a browser,
	// and send secrets without a check of the service.
	script, err := windows.UTF16PtrFromString(bindScript)
	if err != nil {
		return err
	}
	return page.call(addScript, uintptr(unsafe.Pointer(script)), newCallback(func(result, _ uintptr) { ready(check(result)) }))
}

func (w *window) addEvents(controller *object) error {
	const (
		addNavigationStarting, addNavigationCompleted, addFrameNavigationStarting = 7, 15, 17
		addPermissionRequested, addProcessFailed, addMessage, addNewWindow        = 23, 25, 34, 44
		addDownloadStarting, addMoveFocusRequested, addAcceleratorKey             = 75, 13, 19
	)
	page4, err := w.page.as("{20d02d59-6df2-42dc-bd06-f98a694b1302}") // ICoreWebView2_4
	if err != nil {
		return err
	}
	yes := func(method int) func(*object) {
		return func(args *object) { args.call(method, 1) }
	}
	return errors.Join(
		w.page.onEvent(addNavigationStarting, func(args *object) {
			const getURI, putCancel, getID = 3, 8, 9
			var id uint64
			if args.call(getID, uintptr(unsafe.Pointer(&id))) != nil || !w.view.starting(id, args.text(getURI)) {
				args.call(putCancel, 1)
			}
		}),
		w.page.onEvent(addNavigationCompleted, func(args *object) {
			const getSuccess, getError, getID, canceled = 3, 4, 5, 14
			var ok, reason int32
			var id uint64
			args.call(getSuccess, uintptr(unsafe.Pointer(&ok)))
			args.call(getID, uintptr(unsafe.Pointer(&id)))
			args.call(getError, uintptr(unsafe.Pointer(&reason)))
			w.view.completed(id, ok != 0, reason == canceled)
		}),
		w.page.onEvent(addFrameNavigationStarting, yes(8)), // Cancel: the dashboard has no frames
		w.page.onEvent(addNewWindow, yes(6)),               // Handled, without a window
		page4.onEvent(addDownloadStarting, yes(5)),         // Cancel
		w.page.onEvent(addPermissionRequested, func(args *object) {
			const putState, deny = 7, 2
			args.call(putState, deny)
		}),
		w.page.onEvent(addMessage, func(args *object) {
			const getSource, getText = 3, 5
			w.view.message(args.text(getSource), args.text(getText))
		}),
		w.page.onEvent(addProcessFailed, func(args *object) {
			const getKind, browserExited, rendererExited = 3, 0, 1
			var kind int32
			args.call(getKind, uintptr(unsafe.Pointer(&kind)))
			if kind == browserExited || kind == rendererExited && !w.view.stopped() {
				w.quit(errors.New("WebView2 berhenti bekerja. Buka lagi Optimus Sentinel"))
			}
		}),
		// A reload that WebView2 begins aborts the page that is on its way, even though
		// it is not allowed. So it does not get to see the keys for that.
		controller.onEvent(addAcceleratorKey, func(args *object) {
			const getKind, getKey, putHandled, down = 3, 4, 8, 0
			var kind int32
			var key uint32
			args.call(getKind, uintptr(unsafe.Pointer(&kind)))
			args.call(getKey, uintptr(unsafe.Pointer(&key)))
			if isReload(key, controlPressed()) {
				args.call(putHandled, 1)
				if kind == down {
					w.run(w.view.reload)
				}
			}
		}),
		// Tab after the last control goes on with the first one: there is nothing else.
		controller.onEvent(addMoveFocusRequested, func(args *object) {
			const getReason, putHandled = 3, 5
			var reason int32
			args.call(getReason, uintptr(unsafe.Pointer(&reason)))
			controller.call(moveFocus, uintptr(reason))
			args.call(putHandled, 1)
		}),
	)
}

const moveFocus = 12 // of the controller

func (w *window) focus() {
	const programmatic = 0
	if w.controller != nil {
		w.controller.call(moveFocus, programmatic)
	}
}

func (w *window) resize() {
	const putBounds = 6
	if w.controller != nil {
		r := clientRect(w.hwnd)
		w.controller.call(putBounds, uintptr(unsafe.Pointer(&r))) // this architecture passes it by address
	}
}

func (w *window) moved() {
	const notifyPositionChanged = 23
	if w.controller != nil {
		w.controller.call(notifyPositionChanged)
	}
}

func (w *window) destroyed() {
	const closeController = 24
	if w.controller != nil {
		w.controller.call(closeController)
		w.controller = nil
	}
}

// The methods of browser. Errors here show up as pages that do not come, except in
// clear, on which the safety of the next page depends.

func (w *window) navigate(address string) { w.pass(5, address) }
func (w *window) show(html string)        { w.pass(6, html) }
func (w *window) post(json string)        { w.pass(32, json) }

func (w *window) pass(method int, text string) {
	p, err := windows.UTF16PtrFromString(text)
	if err == nil {
		err = w.page.call(method, uintptr(unsafe.Pointer(p)))
	}
	if err != nil {
		w.quit(fmt.Errorf("WebView2 tidak menjawab: %w", err))
	}
}

func (w *window) clear(done func(error)) {
	const clearAll = 12
	w.clearing = append(w.clearing, done)
	if err := w.profile.call(clearAll, w.cleared); err != nil { // then the callback is not called
		w.clearing = w.clearing[:len(w.clearing)-1]
		done(err)
	}
}

func (w *window) quit(err error) { w.run(func() { w.close(err) }) }
