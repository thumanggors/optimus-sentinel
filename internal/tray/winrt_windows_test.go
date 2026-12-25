package tray

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"

	"optimus-sentinel/internal/notify"
)

// These tests call Windows, but nothing that shows or registers anything.

func apartment(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	leave, err := enterApartment()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(leave)
}

func documentText(t *testing.T, m notify.Message, link bool) string {
	t.Helper()
	doc, err := toastDocument(m, link)
	if err != nil {
		t.Fatalf("%v: %v", m, err)
	}
	defer doc.release()
	node, err := doc.as(iidNodeText)
	if err != nil {
		t.Fatal(err)
	}
	defer node.release()
	var h uintptr
	const getXML = 6
	if err := node.call(getXML, uintptr(unsafe.Pointer(&h))); err != nil {
		t.Fatal(err)
	}
	defer pWindowsDeleteString.Call(h)
	var n uint32
	p, _, _ := combase.NewProc("WindowsGetStringRawBuffer").Call(h, uintptr(unsafe.Pointer(&n)))
	return string(utf16.Decode(unsafe.Slice(*(**uint16)(unsafe.Pointer(&p)), n)))
}

func TestTextNeverBecomesXML(t *testing.T) {
	apartment(t)
	long := strings.Repeat("&", 5000)
	for _, tc := range []struct{ in, want string }{
		{"WD Blue 1TB", "WD Blue 1TB"},
		{`a<b>&c;"'>`, `a<b>&c;"'>`},
		{`</text></binding></visual><actions><action content="x" arguments="y"/></actions>`,
			`</text></binding></visual><actions><action content="x" arguments="y"/></actions>`},
		{"]]>&lt;&#0;<!--", "]]>&lt;&#0;<!--"},
		{"a\x00b\x01c\x1bd\ne\x7ff\uFFFEg", "a b c d e f g"},
		{"a\xffb\xed\xa0\x80c", "a\uFFFDb\uFFFD\uFFFD\uFFFDc"}, // the last three are half a surrogate pair
		{"😀 é", "😀 é"},
		{long, long},
	} {
		got := documentText(t, notify.Message{Title: tc.in, Body: tc.in, Critical: true}, true)
		var doc struct {
			XMLName  xml.Name `xml:"toast"`
			Scenario string   `xml:"scenario,attr"`
			Children []struct {
				XMLName xml.Name
				Binding []struct {
					Template string `xml:"template,attr"`
					Children []struct {
						XMLName  xml.Name
						Text     string     `xml:",chardata"`
						Children []struct{} `xml:",any"`
					} `xml:",any"`
				} `xml:",any"`
			} `xml:",any"`
		}
		if err := xml.Unmarshal([]byte(got), &doc); err != nil {
			t.Fatalf("%q: %v in %s", tc.in, err, got)
		}
		if doc.Scenario != "urgent" || len(doc.Children) != 1 || doc.Children[0].XMLName.Local != "visual" ||
			len(doc.Children[0].Binding) != 1 || doc.Children[0].Binding[0].Template != "ToastGeneric" ||
			len(doc.Children[0].Binding[0].Children) != 2 {
			t.Fatalf("%q changed the toast: %s", tc.in, got)
		}
		for i, limit := range []int{maxToastTitle, maxToastBody} {
			element := doc.Children[0].Binding[0].Children[i]
			want := tc.want
			if len(want) > limit {
				want = want[:limit-1] + "…"
			}
			if element.XMLName.Local != "text" || len(element.Children) != 0 || element.Text != want {
				t.Errorf("%q: element %d: %+v", tc.in, i, element)
			}
		}
		if len(got) > 5000 {
			t.Errorf("%d bytes", len(got))
		}
	}
}

// Without the link a click may only go to this process, never to the installed program.
func TestLinkOfAToast(t *testing.T) {
	apartment(t)
	urgent := []xml.Attr{{Name: xml.Name{Local: "scenario"}, Value: "urgent"}}
	protocol := []xml.Attr{{Name: xml.Name{Local: "activationType"}, Value: "protocol"},
		{Name: xml.Name{Local: "launch"}, Value: "optimus-sentinel:open"}}
	for _, tc := range []struct {
		m    notify.Message
		link bool
		want []xml.Attr
	}{
		{critical, false, urgent},
		{critical, true, slices.Concat(urgent, protocol)},
		{warning, false, nil}, // with the scenario it would get past Do Not Disturb
		{warning, true, protocol},
	} {
		var toast struct {
			Attrs []xml.Attr `xml:",any,attr"`
		}
		if err := xml.Unmarshal([]byte(documentText(t, tc.m, tc.link)), &toast); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(toast.Attrs, tc.want) {
			t.Errorf("%s link %v: %v", tc.m.Title, tc.link, toast.Attrs)
		}
	}
}

func TestToastText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"abcdefgh", "abcdefgh"}, {"abcdefghi", "abcdefg…"}, {"abcdef😀x", "abcdef…"}, {"", ""},
	} {
		got := string(utf16.Decode(toastText(tc.in, 8)))
		if got != tc.want || !utf8.ValidString(got) {
			t.Errorf("%q: %q", tc.in, got)
		}
	}
}

// A toast is made with its handlers, and dropped without ever being shown.
func TestHandlersLiveAsLongAsTheToast(t *testing.T) {
	apartment(t)
	count := func() (n int) {
		handlers.Range(func(any, any) bool { n++; return true })
		return n
	}
	before := count()
	// With a link Windows starts the program itself. A handler for the click would start
	// it a second time.
	for link, want := range map[bool]int{false: 2, true: 1} {
		toast, err := newToast(critical, link, func() {}, func() {})
		if err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		if got := count() - before; got != want || (toast.activated == 0) != link || toast.failed == 0 {
			t.Errorf("link %v: %d handlers for one toast", link, got)
		}
		toast.drop()
		if got := count(); got != before {
			t.Errorf("link %v: %d handlers left", link, got-before)
		}
	}
}

// Windows calls handlers on its own threads, not on those of Go.
func TestHandlerOnAnotherThread(t *testing.T) {
	calls := make(chan struct{}, 1)
	h := &handler{methods: &handlerMethods, invoke: func() { calls <- struct{}{} }}
	h.refs.Store(1)
	handlers.Store(h, nil)
	defer h.release()
	thread, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateThread").Call(
		0, 0, handlerMethods[3], uintptr(unsafe.Pointer(h)), 0, 0)
	if thread == 0 {
		t.Fatal(err)
	}
	defer windows.CloseHandle(windows.Handle(thread))
	select {
	case <-calls:
	case <-time.After(10 * time.Second):
		t.Fatal("not called")
	}
}

func TestInterfacesOfAHandler(t *testing.T) {
	h := &handler{methods: &handlerMethods, id: guid(t, iidActivated)}
	h.refs.Store(1)
	handlers.Store(h, nil)
	o := (*object)(unsafe.Pointer(h))
	for _, id := range []string{"{00000000-0000-0000-C000-000000000046}", "{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}", iidActivated} {
		got, err := o.as(id)
		if err != nil || got != o {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := o.as(iidFailed); err != hresult(windows.E_NOINTERFACE) {
		t.Errorf("another interface: %v", err)
	}
	if n := h.refs.Load(); n != 4 {
		t.Errorf("%d references", n)
	}
	for range 4 {
		o.release()
	}
	if _, kept := handlers.Load(h); kept {
		t.Error("kept for ever")
	}
}

func guid(t *testing.T, s string) windows.GUID {
	t.Helper()
	id, err := windows.GUIDFromString(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The id of a generic interface is a UUID of version 5 of its signature, see "Guid
// generation for parameterized types" in the documentation of the WinRT type system.
func TestIDsOfTheEvents(t *testing.T) {
	const toast = "rc(Windows.UI.Notifications.ToastNotification;{997e2675-059e-4e60-8b06-1760917c8b80})"
	for want, argument := range map[string]string{
		iidActivated: "cinterface(IInspectable)",
		iidFailed:    "rc(Windows.UI.Notifications.ToastFailedEventArgs;{35176862-cfd4-44f8-ad64-f500fd896c3b})",
	} {
		namespace := []byte{0x11, 0xF4, 0x7A, 0xD5, 0x7B, 0x73, 0x42, 0xC0, 0xAB, 0xAE, 0x87, 0x8B, 0x1E, 0x16, 0xAD, 0xEE}
		sum := sha1.Sum(append(namespace, "pinterface({9de1c534-6ae1-11e0-84e1-18a905bcc53f};"+toast+";"+argument+")"...))
		sum[6], sum[8] = sum[6]&0x0F|0x50, sum[8]&0x3F|0x80
		got := fmt.Sprintf("{%08X-%04X-%04X-%X-%X}", binary.BigEndian.Uint32(sum[:]), sum[4:6], sum[6:8], sum[8:10], sum[10:16])
		if got != want {
			t.Errorf("%s: %s, want %s", argument, got, want)
		}
	}
}

func TestUnregisteredProgramGetsNoToast(t *testing.T) {
	apartment(t)
	if notifier, err := notifierFor("OptimusSentinel.TidakTerdaftar"); err == nil {
		notifier.release()
		t.Error("accepted")
	}
}

func TestSettingOfTheSender(t *testing.T) {
	for _, tc := range []struct {
		setting int32
		err     error
		ok      bool
	}{
		{0, nil, true},
		{1, nil, false}, // for the program
		{2, nil, false}, // for the user
		{3, nil, false},
		{4, nil, false},
		{0, errorNotFound, true}, // registered, but there was no toast yet
		{0, hresult(windows.E_ACCESSDENIED), false},
	} {
		err := allowed(tc.setting, tc.err)
		if (err == nil) != tc.ok {
			t.Errorf("%d, %v: %v", tc.setting, tc.err, err)
		}
		if byUser := tc.setting == 1 || tc.setting == 2; errors.Is(err, errSwitchedOff) != byUser {
			t.Errorf("%d, %v: by the user: %v", tc.setting, tc.err, !byUser)
		}
	}
}

func TestKeptToasts(t *testing.T) {
	apartment(t)
	replace(t, &kept, nil)
	count := func() (n int) {
		handlers.Range(func(any, any) bool { n++; return true })
		return n
	}
	before := count()
	var last *windowsToast
	for range keptToasts + 3 {
		toast, err := newToast(critical, false, func() {}, func() {})
		if err != nil {
			t.Fatal(err)
		}
		keep(toast)
		last = toast
	}
	if len(kept) != keptToasts || !slices.Contains(kept, last) || count() != before+2*keptToasts {
		t.Errorf("%d toasts, %d handlers", len(kept), count()-before)
	}
	for _, toast := range kept {
		toast.drop()
	}
	if n := count() - before; n != 0 {
		t.Errorf("%d handlers left", n)
	}
}
