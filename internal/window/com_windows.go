//go:build amd64

package window

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// object is a COM object. The numbers of its methods are their places in the tables
// of WebView2.h (SDK 1.0.2903.40), and never change for a published interface.
type object struct{ methods *[128]uintptr }

const queryInterface = 0

type hresult uint32

func (h hresult) Error() string { return fmt.Sprintf("kode 0x%08X", uint32(h)) }

func check(r uintptr) error {
	if int32(r) < 0 {
		return hresult(r)
	}
	return nil
}

//go:uintptrescapes
func (o *object) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return check(r)
}

// get calls a method whose only argument receives another object.
func (o *object) get(method int) (*object, error) {
	var out *object
	err := o.call(method, uintptr(unsafe.Pointer(&out)))
	if err == nil && out == nil {
		err = hresult(windows.E_POINTER)
	}
	return out, err
}

// as returns o with a later interface. Older versions of the runtime do not have all.
func (o *object) as(id string) (*object, error) {
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	var out *object
	if err := o.call(queryInterface, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&out))); err != nil {
		return nil, fmt.Errorf("versi WebView2 Runtime terlalu lama: %w", err)
	}
	return out, nil
}

// text calls a method whose only argument receives a string.
func (o *object) text(method int) string {
	var p *uint16
	if o.call(method, uintptr(unsafe.Pointer(&p))) != nil || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

// callback is a COM object made here, for one event or one result.
type callback struct {
	methods *[4]uintptr
	invoke  func(a, b uintptr)
}

// callbacks keeps them from being freed while only WebView2 knows them. Each is made
// once, and lives as long as the process.
var callbacks []*callback

var (
	addRefMethod = windows.NewCallback(func(*callback) uintptr { return 1 })
	queryMethod  = windows.NewCallback(func(c *callback, id *windows.GUID, out **callback) uintptr {
		if out == nil {
			return uintptr(windows.E_POINTER)
		}
		if *id != (windows.GUID{Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}) { // IUnknown
			*out = nil
			return uintptr(windows.E_NOINTERFACE)
		}
		*out = c
		return 0
	})
	// Those with one argument leave b undefined, which this architecture allows.
	callbackMethods = [4]uintptr{queryMethod, addRefMethod, addRefMethod,
		windows.NewCallback(func(c *callback, a, b uintptr) uintptr { c.invoke(a, b); return 0 })}
)

func newCallback(invoke func(a, b uintptr)) uintptr {
	c := &callback{&callbackMethods, invoke}
	callbacks = append(callbacks, c)
	return uintptr(unsafe.Pointer(c))
}

// asObject turns an argument of a callback into the object that it points to.
func asObject(p uintptr) *object { return *(**object)(unsafe.Pointer(&p)) }

// onEvent adds a handler, which gets the arguments of the event.
func (o *object) onEvent(method int, handle func(args *object)) error {
	var token int64
	return o.call(method, newCallback(func(_, args uintptr) { handle(asObject(args)) }), uintptr(unsafe.Pointer(&token)))
}
