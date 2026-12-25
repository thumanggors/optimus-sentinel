package tray

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/notify"
)

// The interfaces that are used. Ids and places of methods come from the metadata of
// Windows, C:\Windows\System32\WinMetadata; the methods that are its own start at 6.
const (
	iidManager   = "{50AC103F-D235-4598-BBEF-98FE4D1A3AD4}" // IToastNotificationManagerStatics
	iidFactory   = "{04124B20-82C6-4229-B109-FD9ED4662B53}" // IToastNotificationFactory
	iidDocument  = "{F7F3A506-1E87-42D6-BCFB-B8C809FA5494}" // IXmlDocument
	iidDocIO     = "{6CD0E74E-EE65-4489-9EBF-CA43E87BA637}" // IXmlDocumentIO
	iidNodeText  = "{5CC5B382-E6DD-4991-ABEF-06D8D2E7BD0C}" // IXmlNodeSerializer
	iidShellItem = "{43826D1E-E718-42EE-BC55-A1E261C37BFE}" // IShellItem, from ShObjIdl_core.h

	// TypedEventHandler of ToastNotification with Object and ToastFailedEventArgs. Such
	// ids are computed from the names, see the test.
	iidActivated = "{AB54DE2D-97D9-5528-B6AD-105AFE156530}"
	iidFailed    = "{95E3E803-C969-5E3A-9753-EA2AD22A9A33}"

	queryInterface = 0
	release        = 2

	managerNotifierWithID = 7
	factoryCreate         = 6
	notifierShow          = 6
	notifierHide          = 7
	notifierSetting       = 8
	toastAddActivated     = 11
	toastRemoveActivated  = 12
	toastAddFailed        = 13
	toastRemoveFailed     = 14
	documentElements      = 16
	docIOLoad             = 6
	listItem              = 7
	nodePutText           = 8

	errorNotFound = hresult(0x80070490) // HRESULT_FROM_WIN32(ERROR_NOT_FOUND)

	// The first build that knows scenario="urgent", see the documentation of
	// AppNotificationBuilder.IsUrgentScenarioSupported.
	urgentBuild = 19041

	// Nothing from outside may ever be put into this text: the document gets the title
	// and the body afterwards, as text.
	toastUrgent = ` scenario="urgent"`
	toastLink   = ` activationType="protocol" launch="` + Scheme + `:open"`
	toastVisual = `<visual><binding template="ToastGeneric"><text/><text/></binding></visual></toast>`

	// With these a document stays below 5 KB, also if every character is a '&', which
	// takes five bytes. That is the limit of Windows for the whole XML, see the
	// documentation of Notifications Visualizer.
	maxToastTitle = 128
	maxToastBody  = 512

	keptToasts = 20 // as many as the notification list holds for one program
)

var (
	combase = windows.NewLazySystemDLL("combase.dll")

	pCoIncrementMTAUsage         = combase.NewProc("CoIncrementMTAUsage")
	pRoInitialize                = combase.NewProc("RoInitialize")
	pRoUninitialize              = combase.NewProc("RoUninitialize")
	pRoActivateInstance          = combase.NewProc("RoActivateInstance")
	pRoGetActivationFactory      = combase.NewProc("RoGetActivationFactory")
	pWindowsCreateString         = combase.NewProc("WindowsCreateString")
	pWindowsDeleteString         = combase.NewProc("WindowsDeleteString")
	pSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
)

type hresult uint32

func (h hresult) Error() string { return fmt.Sprintf("kode 0x%08X", uint32(h)) }

func check(r uintptr) error {
	if int32(r) < 0 {
		return hresult(r)
	}
	return nil
}

// object is a COM object.
type object struct{ methods *[64]uintptr }

//go:uintptrescapes
func (o *object) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return check(r)
}

func (o *object) release() { o.call(release) }

// as returns another interface of o, which has to be released too.
func (o *object) as(id string) (*object, error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	var out *object
	err = o.call(queryInterface, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&out)))
	return got(out, err)
}

// got also makes an error of a success that gave no object.
func got(o *object, err error) (*object, error) {
	if err == nil && o == nil {
		err = hresult(windows.E_POINTER)
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// withString calls f with an HSTRING, which is only valid during the call.
func withString(units []uint16, f func(h uintptr) error) error {
	var h uintptr
	var first *uint16
	if len(units) > 0 {
		first = &units[0]
	}
	r, _, _ := pWindowsCreateString.Call(uintptr(unsafe.Pointer(first)), uintptr(len(units)), uintptr(unsafe.Pointer(&h)))
	if err := check(r); err != nil {
		return err
	}
	defer pWindowsDeleteString.Call(h) // an empty one is 0, which is allowed
	return f(h)
}

func units(s string) []uint16 {
	u := windows.StringToUTF16(s)
	return u[:len(u)-1]
}

func activationFactory(class, id string) (*object, error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	var out *object
	err = withString(units(class), func(h uintptr) error {
		r, _, _ := pRoGetActivationFactory.Call(h, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&out)))
		return check(r)
	})
	return got(out, err)
}

// handler is a COM object made here, for one event of one toast.
type handler struct {
	methods *[4]uintptr
	id      windows.GUID
	refs    atomic.Int32
	invoke  func()
}

var (
	// handlers keeps them from being freed while only Windows knows them.
	handlers sync.Map

	iidUnknown = windows.GUID{Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	// IAgileObject, from ObjIdl.h: any thread may call the handler directly.
	iidAgile = windows.GUID{Data1: 0x94EA2B94, Data2: 0xE9CC, Data3: 0x49E0,
		Data4: [8]byte{0xC0, 0xFF, 0xEE, 0x64, 0xCA, 0x8F, 0x5B, 0x90}}

	handlerMethods = [4]uintptr{
		// out is memory of Windows, where Go must not store what it takes for a pointer.
		windows.NewCallback(func(h *handler, id *windows.GUID, out *uintptr) uintptr {
			if out == nil {
				return uintptr(windows.E_POINTER)
			}
			if *id != iidUnknown && *id != iidAgile && *id != h.id {
				*out = 0
				return uintptr(windows.E_NOINTERFACE)
			}
			h.refs.Add(1)
			*out = uintptr(unsafe.Pointer(h))
			return 0
		}),
		windows.NewCallback(func(h *handler) uintptr { return uintptr(h.refs.Add(1)) }),
		windows.NewCallback(func(h *handler) uintptr { return h.release() }),
		// The sender and the arguments of the event are not needed.
		windows.NewCallback(func(h *handler) uintptr { h.invoke(); return 0 }),
	}
)

func (h *handler) release() uintptr {
	n := h.refs.Add(-1)
	if n == 0 {
		handlers.Delete(h)
	}
	return uintptr(n)
}

// on adds a handler to an event of o, which then holds the only reference to it.
func (o *object) on(method int, id string, invoke func()) (token int64, err error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return 0, err
	}
	h := &handler{methods: &handlerMethods, id: guid, invoke: invoke}
	h.refs.Store(1)
	handlers.Store(h, nil)
	defer h.release()
	err = o.call(method, uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&token)))
	return token, err
}

// keepApartment lets the multithreaded apartment outlive the threads that enter it:
// toasts and their handlers belong to it. Nothing here needs a message loop.
var keepApartment = sync.OnceValue(func() error {
	var cookie uintptr
	r, _, _ := pCoIncrementMTAUsage.Call(uintptr(unsafe.Pointer(&cookie)))
	return check(r)
})

// enterApartment prepares the thread, which must be locked until leave.
func enterApartment() (leave func(), err error) {
	const multithreaded = 1
	// Call panics for a function that is not there, on a Windows that is too old.
	if err := errors.Join(pCoIncrementMTAUsage.Find(), pRoInitialize.Find()); err != nil {
		return nil, err
	}
	if err := keepApartment(); err != nil {
		return nil, err
	}
	r, _, _ := pRoInitialize.Call(multithreaded)
	if err := check(r); err != nil {
		return nil, err
	}
	return func() { pRoUninitialize.Call() }, nil
}

// registered tells whether a shortcut in the Start Menu has this AppUserModelID.
func registered(id string) error {
	name, err := windows.UTF16PtrFromString(`shell:AppsFolder\` + id)
	if err != nil {
		return err
	}
	guid, err := windows.GUIDFromString(iidShellItem)
	if err != nil {
		return err
	}
	var item *object
	r, _, _ := pSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&item)))
	if item, err = got(item, check(r)); err != nil {
		return fmt.Errorf("AppUserModelID tidak terdaftar: %w", err)
	}
	item.release()
	return nil
}

// errSwitchedOff means that the user wants no notifications of this program, or none at all.
var errSwitchedOff = errors.New("notifikasi dimatikan pengguna")

// allowed interprets the answer of a notifier about its setting. Windows has none
// before the first toast of a program, and says the same about an unknown program.
// So this alone would either refuse the first toast for ever, or trust an id that
// nobody registered: registered has to be asked as well.
func allowed(setting int32, err error) error {
	switch {
	case errors.Is(err, errorNotFound):
		return nil
	case err != nil:
		return err
	case setting == 1, setting == 2: // DisabledForApplication, DisabledForUser
		return errSwitchedOff
	case setting != 0: // Enabled
		return fmt.Errorf("notifikasi dimatikan, alasan %d", setting)
	}
	return nil
}

// notifierFor fails if a toast of this program would not be shown.
func notifierFor(id string) (*object, error) {
	if err := registered(id); err != nil {
		return nil, err
	}
	manager, err := activationFactory("Windows.UI.Notifications.ToastNotificationManager", iidManager)
	if err != nil {
		return nil, err
	}
	defer manager.release()
	var notifier *object
	err = withString(units(id), func(h uintptr) error {
		return manager.call(managerNotifierWithID, h, uintptr(unsafe.Pointer(&notifier)))
	})
	if notifier, err = got(notifier, err); err != nil {
		return nil, err
	}
	var setting int32
	err = notifier.call(notifierSetting, uintptr(unsafe.Pointer(&setting)))
	if err := allowed(setting, err); err != nil {
		notifier.release()
		return nil, err
	}
	return notifier, nil
}

// toastText returns s as a toast can show it. XML has no way to write most control
// characters. Bytes that are no characters become U+FFFD.
func toastText(s string, limit int) []uint16 {
	return shorten(strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7F && r < 0xA0 || r == 0xFFFE || r == 0xFFFF {
			return ' '
		}
		return r
	}, s), limit)
}

// toastDocument returns an IXmlDocument. For link see Tray.Link.
func toastDocument(m notify.Message, link bool) (*object, error) {
	var made *object
	err := withString(units("Windows.Data.Xml.Dom.XmlDocument"), func(h uintptr) error {
		r, _, _ := pRoActivateInstance.Call(h, uintptr(unsafe.Pointer(&made)))
		return check(r)
	})
	if made, err = got(made, err); err != nil {
		return nil, err
	}
	defer made.release()
	io, err := made.as(iidDocIO)
	if err != nil {
		return nil, err
	}
	defer io.release()
	text := "<toast"
	if m.Critical {
		text += toastUrgent
	}
	if link {
		text += toastLink
	}
	text += ">" + toastVisual
	if err := withString(units(text), func(h uintptr) error { return io.call(docIOLoad, h) }); err != nil {
		return nil, err
	}
	doc, err := made.as(iidDocument)
	if err != nil {
		return nil, err
	}
	if err := fill(doc, toastText(m.Title, maxToastTitle), toastText(m.Body, maxToastBody)); err != nil {
		doc.release()
		return nil, err
	}
	return doc, nil
}

// fill gives the text elements of doc their content, which Windows never parses.
func fill(doc *object, texts ...[]uint16) error {
	var list *object
	err := withString(units("text"), func(h uintptr) error {
		return doc.call(documentElements, h, uintptr(unsafe.Pointer(&list)))
	})
	if list, err = got(list, err); err != nil {
		return err
	}
	defer list.release()
	for i, text := range texts {
		if err := setText(list, i, text); err != nil {
			return err
		}
	}
	return nil
}

func setText(list *object, i int, text []uint16) error {
	var node *object
	err := list.call(listItem, uintptr(i), uintptr(unsafe.Pointer(&node)))
	if node, err = got(node, err); err != nil {
		return err
	}
	defer node.release()
	content, err := node.as(iidNodeText)
	if err != nil {
		return err
	}
	defer content.release()
	return withString(text, func(h uintptr) error { return content.call(nodePutText, h) })
}

// windowsToast is an IToastNotification with its handlers, which Windows calls on
// threads of its own.
type windowsToast struct {
	*object
	activated, failed int64 // what removes the handlers
}

// drop has to remove the handlers: with one, a toast holds references to itself.
func (t *windowsToast) drop() {
	if t.activated != 0 {
		t.call(toastRemoveActivated, uintptr(t.activated))
	}
	if t.failed != 0 {
		t.call(toastRemoveFailed, uintptr(t.failed))
	}
	t.release()
}

// newToast does not use clicked if there is a link: Windows reports the click as well,
// and the window would be opened twice.
func newToast(m notify.Message, link bool, clicked, failed func()) (*windowsToast, error) {
	doc, err := toastDocument(m, link)
	if err != nil {
		return nil, err
	}
	defer doc.release()
	factory, err := activationFactory("Windows.UI.Notifications.ToastNotification", iidFactory)
	if err != nil {
		return nil, err
	}
	defer factory.release()
	var made *object
	err = factory.call(factoryCreate, uintptr(unsafe.Pointer(doc)), uintptr(unsafe.Pointer(&made)))
	if made, err = got(made, err); err != nil {
		return nil, err
	}
	toast := &windowsToast{object: made}
	if !link {
		toast.activated, err = toast.on(toastAddActivated, iidActivated, clicked)
	}
	if err == nil {
		toast.failed, err = toast.on(toastAddFailed, iidFailed, failed)
	}
	if err != nil {
		toast.drop()
		return nil, err
	}
	return toast, nil
}

// kept are the toasts that were shown last, because a click in the notification list
// may come much later. Only one goroutine at a time uses it, see Tray.toast.
var kept []*windowsToast

func keep(toast *windowsToast) {
	kept = append(kept, toast)
	if len(kept) > keptToasts {
		kept[0].drop()
		kept = append([]*windowsToast(nil), kept[1:]...)
	}
}

// prepareWindowsToast does everything that comes before showing a toast. The caller has
// locked the thread and stays on it until close.
func prepareWindowsToast(m notify.Message, link bool, clicked, failed func()) (*preparedToast, error) {
	if build := windows.RtlGetVersion().BuildNumber; m.Critical && build < urgentBuild {
		return nil, fmt.Errorf("Windows build %d belum mengenal notifikasi penting", build)
	}
	leave, err := enterApartment()
	if err != nil {
		return nil, err
	}
	notifier, err := notifierFor(AppID)
	if err != nil {
		leave()
		return nil, err
	}
	toast, err := newToast(m, link, clicked, failed)
	if err != nil {
		notifier.release()
		leave()
		return nil, err
	}
	shown := false
	return &preparedToast{
		show: func() error {
			err := notifier.call(notifierShow, uintptr(unsafe.Pointer(toast.object)))
			shown = err == nil
			return err
		},
		hide: func() { notifier.call(notifierHide, uintptr(unsafe.Pointer(toast.object))) },
		close: func() {
			if shown {
				keep(toast)
			} else {
				toast.drop()
			}
			notifier.release()
			leave()
		},
	}, nil
}
