// Package window shows the dashboard in a window of its own, with WebView2.
//
// Any program can take the port of the service while that is stopped, so what is on
// the page is not trusted. The program alone decides which address is opened, always
// one that package client returned after the service has proven itself, and it opens
// it only from a page of its own and with an emptied profile, so that neither the
// page before nor something that page has stored gets hold of the code in it.
package window

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"optimus-sentinel/internal/client"
)

const (
	codeLimit = 9 * time.Second // the page gives up after 10
	maxAsking = 4               // a page asks for one code at a time, or two
)

// browser is what view needs of WebView2. Nothing in it waits for the result.
type browser interface {
	navigate(address string)
	show(html string)
	clear(done func(error)) // cookies, caches, service workers and all other data
	post(json string)       // to the page that is shown
}

// view decides what the window shows. Its methods run on the thread of the window.
type view struct {
	browser browser
	url     func(context.Context) (string, error)
	ctx     context.Context
	run     func(func()) // on the thread of the window, from any goroutine
	now     func() time.Time

	// The navigation that the program has asked for: the address until it starts,
	// then its ID. local is for a page of the program itself.
	local   bool
	address string
	waiting bool
	id      uint64

	loaded     bool   // the local page is there
	opening    bool   // a dashboard is on its way
	retried    bool   // because of the button
	origin     string // of the dashboard that is shown, "" for a local page
	generation int    // counts the pages
	asking     int    // calls of sentinelCode that have no answer yet
}

// open shows the dashboard.
func (v *view) open() {
	if v.opening {
		return
	}
	v.opening = true
	if v.local && v.loaded {
		v.connect()
		return
	}
	v.show(connecting) // connect follows when it is there
}

func (v *view) show(p page) {
	v.expect(true, "", "")
	v.browser.show(p.html())
}

func (v *view) expect(local bool, address, origin string) {
	v.local, v.address, v.origin = local, address, origin
	v.waiting, v.id, v.loaded = true, 0, false
	v.generation++
}

func (v *view) connect() {
	v.browser.clear(func(err error) {
		if err != nil {
			v.fail(errors.New("data browser yang lama tidak bisa dihapus"))
			return
		}
		go func() {
			address, err := v.url(v.ctx)
			v.run(func() {
				if err == nil && origin(address) == "" {
					err = errors.New("alamat dashboard tidak valid")
				}
				if err != nil {
					v.fail(err)
					return
				}
				v.expect(false, address, origin(address))
				v.browser.navigate(address)
			})
		}()
	})
}

func (v *view) fail(err error) {
	p := failurePage(err)
	if v.retried {
		p.status = failedAgain(v.now())
	}
	v.opening, v.retried = false, false
	v.show(p)
}

// starting reports whether a navigation of the window may go on. Links within the
// dashboard change only the fragment and do not come here. The page stays when it may
// not, but WebView2 can already have sent the request: it does not wait for this.
func (v *view) starting(id uint64, address string) bool {
	if v.waiting {
		mine := sameAddress(v.address, address)
		if v.local {
			mine = strings.HasPrefix(address, "data:text/html") || address == "about:blank"
		}
		if mine {
			v.waiting, v.id = false, id
		}
		return mine
	}
	// F5. The service has to prove itself for that too.
	if id != v.id && !v.opening && v.origin != "" && origin(address) == v.origin {
		v.run(v.open)
	}
	return false // also when id is the one that was asked for: that is a redirect
}

func (v *view) completed(id uint64, ok bool) {
	if v.waiting || id != v.id {
		return // one that was not allowed, or has been replaced
	}
	switch {
	case v.local:
		v.loaded = ok
		if ok && v.opening {
			v.connect()
		}
	case !ok:
		v.fail(client.ErrUnreachable)
	default:
		v.opening, v.retried = false, false
	}
}

// stopped is called when the process of the page has ended. It returns false if not
// even a page of the program itself can be shown.
func (v *view) stopped() bool {
	if v.local {
		return false
	}
	v.fail(errStopped)
	return true
}

// message handles what a page at source has sent. "code N" is a call of
// window.sentinelCode, and N comes back with the answer.
func (v *view) message(source, text string) {
	if v.local {
		if text == "retry" && source == "about:blank" && v.loaded && !v.opening {
			v.retried = true
			v.open()
		}
		return
	}
	number, isCall := strings.CutPrefix(text, "code ")
	call, err := strconv.ParseUint(number, 10, 32)
	if !isCall || err != nil || v.waiting || origin(source) != v.origin {
		return
	}
	if v.asking >= maxAsking {
		v.answer(call, "", client.ErrUnreachable)
		return
	}
	v.asking++
	generation := v.generation
	go func() {
		ctx, cancel := context.WithTimeout(v.ctx, codeLimit)
		defer cancel()
		address, err := v.url(ctx) // proves the service, each time
		v.run(func() {
			v.asking--
			if v.generation == generation { // else it is another page now
				v.answer(call, codeIn(address), err)
			}
		})
	}()
}

// answer tells the page nothing about the error but what it needs to know.
func (v *view) answer(call uint64, code string, err error) {
	a := struct {
		Call   uint64  `json:"call"`
		Code   *string `json:"code"` // null without a token
		Failed bool    `json:"failed"`
	}{Call: call}
	switch {
	case errors.Is(err, client.ErrNoToken):
	case err != nil || code == "":
		a.Failed = true
	default:
		a.Code = &code
	}
	data, _ := json.Marshal(a) // cannot fail
	v.browser.post(string(data))
}

// bindScript runs in every document before its own scripts. It gives the dashboard
// window.sentinelCode, see web/src/session.ts. Who may have a code is decided in
// message, not here.
const bindScript = `(() => {
  if (window !== window.top || location.protocol !== "http:") return;
  const host = window.chrome.webview, calls = new Map();
  let last = 0;
  host.addEventListener("message", ({ data }) => {
    const call = calls.get(data.call);
    if (!call) return;
    calls.delete(data.call);
    if (data.failed) call.reject(new Error("service tidak terbukti"));
    else call.resolve(data.code);
  });
  Object.defineProperty(window, "sentinelCode", { value: () => new Promise((resolve, reject) => {
    calls.set(++last, { resolve, reject });
    host.postMessage("code " + last);
  }) });
})()`
