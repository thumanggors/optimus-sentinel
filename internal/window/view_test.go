package window

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"optimus-sentinel/internal/client"
)

const (
	home      = "http://127.0.0.1:47801"
	dashboard = home + "/#code=c1"
)

// fake records what the view asks of the browser.
type fake struct {
	log      []string // "navigate URL", "clear", "post JSON"
	html     string   // of the last page of the program
	clearErr error
	quitErr  error
}

func (f *fake) navigate(address string) { f.log = append(f.log, "navigate "+address) }
func (f *fake) show(html string)        { f.log, f.html = append(f.log, "show"), html }
func (f *fake) post(json string)        { f.log = append(f.log, "post "+json) }
func (f *fake) quit(err error)          { f.log, f.quitErr = append(f.log, "quit"), err }
func (f *fake) clear(done func(error)) {
	f.log = append(f.log, "clear")
	done(f.clearErr)
}

// setup runs test with a view that calls url. In the bubble of synctest the functions
// for the thread of the window run at once, since nothing else is running then.
func setup(t *testing.T, url func(context.Context) (string, error), test func(*view, *fake)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := &fake{}
		test(&view{browser: b, url: url, ctx: t.Context(), run: func(f func()) { f() }, now: time.Now}, b)
	})
}

func always(address string, err error) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return address, err }
}

// shown plays the browser for a page of the program.
func shown(t *testing.T, v *view, id uint64) {
	t.Helper()
	if !v.starting(id, "data:text/html;charset=utf-8;base64,PGh0bWw+") {
		t.Fatal("the page of the program was not allowed")
	}
	v.completed(id, true, false)
	synctest.Wait()
}

func opened(t *testing.T, v *view) {
	t.Helper()
	v.open()
	shown(t, v, 1)
	if !v.starting(2, dashboard) {
		t.Fatal("the dashboard was not allowed")
	}
	v.completed(2, true, false)
}

func expectLog(t *testing.T, b *fake, want ...string) {
	t.Helper()
	if got := strings.Join(b.log, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	b.log = nil
}

func TestOpenClearsBeforeItNavigates(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		v.open() // changes nothing
		expectLog(t, b, "show")
		shown(t, v, 1)
		expectLog(t, b, "clear", "navigate "+dashboard)
	})
}

func TestNothingIsOpenedWhenClearingFails(t *testing.T) {
	setup(t, func(context.Context) (string, error) { t.Error("asked for a code"); return "", nil }, func(v *view, b *fake) {
		b.clearErr = errors.New("x")
		v.open()
		shown(t, v, 1)
		expectLog(t, b, "show", "clear", "show")
		if !strings.Contains(b.html, "tidak bisa dihapus") {
			t.Error(b.html)
		}
	})
}

func TestStrangeAddressIsNotOpened(t *testing.T) {
	setup(t, always("https://example.com/#code=c", nil), func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		expectLog(t, b, "show", "clear", "show")
	})
}

func TestOtherNavigationsAreBlocked(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		opened(t, v)
		b.log = nil
		for i, address := range []string{"https://example.com/", "http://127.0.0.1:47802/", "http://localhost:47801/",
			"about:blank", "data:text/html,x", "file:///C:/", "mailto:a@example.com", ""} {
			if id := uint64(10 + i); v.starting(id, address) {
				t.Errorf("%q was allowed", address)
			} else {
				v.completed(id, false, false)
			}
		}
		expectLog(t, b) // the dashboard stays
	})
}

func TestOtherNavigationWhileWaitingIsBlocked(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, _ *fake) {
		v.open()
		if v.starting(7, home+"/") || v.starting(8, "https://example.com/") {
			t.Error("allowed")
		}
		v.completed(8, false, false)
		shown(t, v, 1)
		if v.starting(9, "data:text/html,x") || v.starting(10, home+"/#code=other") {
			t.Error("allowed")
		}
		if !v.starting(2, dashboard) {
			t.Error("what was asked for is no longer allowed")
		}
	})
}

func TestRedirectIsBlockedAndReported(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		v.starting(2, dashboard)
		if v.starting(2, "https://example.com/") || v.starting(2, home+"/x") {
			t.Error("allowed")
		}
		v.completed(2, false, true)
		if !strings.Contains(b.html, "Service pemantau tidak menjawab") {
			t.Error(b.html)
		}
	})
}

// The page that is shown may be of another program, so a reload leaves it first.
func TestReloadStartsFromTheBeginning(t *testing.T) {
	calls := 0
	setup(t, func(context.Context) (string, error) {
		calls++
		return fmt.Sprintf("%s/#code=c%d", home, calls), nil
	}, func(v *view, b *fake) {
		opened(t, v)
		b.log = nil
		if v.starting(3, home+"/#/alerts") {
			t.Error("reloaded without a proof")
		}
		expectLog(t, b, "show")
		v.completed(3, false, false)
		shown(t, v, 4)
		expectLog(t, b, "clear", "navigate "+home+"/#code=c2")
	})
}

func TestRetry(t *testing.T) {
	err := client.ErrUnreachable
	setup(t, func(context.Context) (string, error) { return dashboard, err }, func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		if strings.Contains(b.html, "Masih gagal") {
			t.Error("the first failure is no repeated one")
		}
		shown(t, v, 2)
		b.log = nil

		v.message(home+"/", "retry")
		v.message("about:blank", "code 1")
		expectLog(t, b)

		v.message("about:blank", "retry")
		v.message("about:blank", "retry") // a second one while it works
		synctest.Wait()
		expectLog(t, b, "clear", "show")
		if !strings.Contains(b.html, "Masih gagal, dicoba pukul") {
			t.Error(b.html)
		}
		shown(t, v, 3)
		b.log = nil

		err = nil
		v.message("about:blank", "retry")
		synctest.Wait()
		expectLog(t, b, "clear", "navigate "+dashboard)
	})
}

// The script of a page runs before the browser reports the page as complete.
func TestRetryBeforeThePageIsComplete(t *testing.T) {
	err := client.ErrUnreachable
	setup(t, func(context.Context) (string, error) { return dashboard, err }, func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		v.starting(2, "data:text/html;charset=utf-8;base64,PGh0bWw+")
		b.log, err = nil, nil
		v.message("about:blank", "retry")
		if expectLog(t, b, "show"); !strings.Contains(b.html, connecting.status) {
			t.Error(b.html)
		}
		v.completed(2, true, false) // the page with the button, too late
		synctest.Wait()
		expectLog(t, b)
		shown(t, v, 3)
		expectLog(t, b, "clear", "navigate "+dashboard)
		if !v.starting(4, dashboard) {
			t.Fatal("the dashboard was not allowed")
		}
		v.completed(4, true, false)
		if v.local || v.opening || v.retried {
			t.Errorf("%+v", v)
		}
	})
}

func TestServiceGoneBeforeThePageIsLoaded(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		v.starting(2, dashboard)
		v.completed(2, false, false)
		if !strings.Contains(b.html, "Service pemantau tidak menjawab") {
			t.Error(b.html)
		}
	})
}

func TestStoppedPage(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		opened(t, v)
		if !v.stopped() || !strings.Contains(b.html, "Dashboard berhenti bekerja") {
			t.Error(b.html)
		}
		if v.stopped() {
			t.Error("the page of the program is shown again and again")
		}
	})
}

func TestCode(t *testing.T) {
	calls := 0
	var err error
	setup(t, func(context.Context) (string, error) {
		calls++
		return fmt.Sprintf("%s/#code=c%d", home, calls), err
	}, func(v *view, b *fake) {
		opened(t, v)
		b.log = nil
		ask := func(source, text string) { v.message(source, text); synctest.Wait() }

		ask(home+"/#/alerts", "code 7")
		ask(home+"/", "code 8")
		expectLog(t, b, `post {"call":7,"code":"c2","failed":false}`, `post {"call":8,"code":"c3","failed":false}`)

		for _, e := range []error{client.ErrUnreachable, client.ErrImpostor, errors.New("rahasia")} {
			err = e
			ask(home+"/", "code 9")
			expectLog(t, b, `post {"call":9,"code":null,"failed":true}`)
		}
		err = fmt.Errorf("%w: x", client.ErrNoToken)
		ask(home+"/", "code 9")
		expectLog(t, b, `post {"call":9,"code":null,"failed":false}`)

		err, calls = nil, 0
		for _, source := range []string{"https://example.com/", "http://127.0.0.1:47802/", "about:blank", ""} {
			ask(source, "code 1")
		}
		for _, text := range []string{"code", "code x", "code -1", "code 1 2", "retry", "", `{"call":1}`} {
			ask(home+"/", text)
		}
		if expectLog(t, b); calls != 0 {
			t.Errorf("%d proofs for messages that get no answer", calls)
		}
	})
}

func TestCodeIsNotGivenToAnotherPage(t *testing.T) {
	release := make(chan struct{})
	slow := false
	setup(t, func(context.Context) (string, error) {
		if slow {
			<-release
		}
		return dashboard, nil
	}, func(v *view, b *fake) {
		release = make(chan struct{}) // of this bubble
		opened(t, v)
		slow = true
		v.message(home+"/", "code 1")
		v.starting(3, home+"/") // F5
		b.log = nil
		close(release)
		synctest.Wait()
		expectLog(t, b)
	})
}

func TestCallsAreLimitedInNumberAndTime(t *testing.T) {
	slow := false
	setup(t, func(ctx context.Context) (string, error) {
		if slow {
			<-ctx.Done()
			return "", client.ErrUnreachable
		}
		return dashboard, nil
	}, func(v *view, b *fake) {
		opened(t, v)
		slow = true
		b.log = nil
		for range maxAsking + 1 {
			v.message(home+"/", "code 1")
		}
		synctest.Wait()
		if len(b.log) != 1 {
			t.Errorf("%d calls refused, want 1", len(b.log))
		}
		time.Sleep(codeLimit)
		synctest.Wait()
		if len(b.log) != maxAsking+1 || v.asking != 0 {
			t.Errorf("%d answers, %d calls left", len(b.log), v.asking)
		}
	})
}

// aborted plays the browser for a page of the program that something else replaced.
func aborted(t *testing.T, v *view, id uint64) {
	t.Helper()
	if !v.starting(id, "data:text/html;charset=utf-8;base64,PGh0bWw+") {
		t.Fatal("the page of the program was not allowed")
	}
	v.completed(id, false, true)
	time.Sleep(showAgainAfter)
	synctest.Wait()
}

func TestSecondReloadAbortsTheLocalPage(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		opened(t, v)
		v.starting(3, home+"/") // F5
		b.log = nil
		if v.starting(5, home+"/") {
			t.Error("reloaded without a proof")
		}
		aborted(t, v, 4)
		expectLog(t, b, "show")
		shown(t, v, 6)
		expectLog(t, b, "clear", "navigate "+dashboard)
	})
}

func TestFailurePageThatDoesNotLoad(t *testing.T) {
	setup(t, always("", client.ErrUnreachable), func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		failure := b.html
		b.log = nil
		aborted(t, v, 2)
		if expectLog(t, b, "show"); b.html != failure {
			t.Error("another page")
		}
		shown(t, v, 3)
		v.message("about:blank", "retry")
		synctest.Wait()
		expectLog(t, b, "clear", "show")
	})
}

func TestLocalPageThatNeverLoads(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		id := uint64(1)
		for ; b.quitErr == nil && id < 100; id++ {
			aborted(t, v, id)
		}
		if b.quitErr == nil || int(id-1) != maxFailures+1 {
			t.Errorf("%v after %d pages", b.quitErr, id-1)
		}
	})
}

func TestNavigationThatNeverStarts(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		b.log = nil
		time.Sleep(startLimit + showAgainAfter)
		synctest.Wait()
		expectLog(t, b, "show")
		shown(t, v, 1)
		b.log = nil
		time.Sleep(startLimit + showAgainAfter)
		synctest.Wait()
		expectLog(t, b, "show") // from the beginning
		shown(t, v, 2)
		v.starting(3, dashboard)
		v.completed(3, true, false)
		b.log = nil
		time.Sleep(2 * startLimit)
		synctest.Wait()
		expectLog(t, b)
	})
}

func TestAbortedDashboardStartsAgain(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		v.open()
		shown(t, v, 1)
		b.log = nil
		v.starting(2, dashboard)
		v.starting(3, home+"/") // F5
		v.completed(2, false, true)
		if expectLog(t, b, "show"); strings.Contains(b.html, "tidak menjawab") {
			t.Error("blames the service")
		}
		shown(t, v, 4)
		expectLog(t, b, "clear", "navigate "+dashboard)

		// Again and again: it ends with a page that has a button.
		for id := uint64(10); strings.Contains(b.html, connecting.status) && id < 100; id += 2 {
			v.starting(id, dashboard)
			v.completed(id, false, true)
			shown(t, v, id+1)
		}
		if strings.Contains(b.html, "tidak menjawab") || !strings.Contains(b.html, "Coba lagi") || !v.loaded || v.opening {
			t.Errorf("loaded %v, opening %v: %s", v.loaded, v.opening, b.html)
		}
	})
}

func TestManyReloads(t *testing.T) {
	setup(t, always(dashboard, nil), func(v *view, b *fake) {
		opened(t, v)
		id := uint64(10)
		for range maxFailures { // each one aborts what the one before has begun, twice
			v.starting(id, home+"/")
			v.reload()
			aborted(t, v, id+1)
			shown(t, v, id+2)
			v.starting(id+3, dashboard)
			v.starting(id+4, home+"/")
			v.completed(id+3, false, true)
			shown(t, v, id+5)
			if !v.starting(id+6, dashboard) {
				t.Fatal("the dashboard was not allowed")
			}
			v.completed(id+6, true, false)
			id += 10
		}
		if b.quitErr != nil || v.opening || v.local || v.origin != home {
			t.Errorf("%+v", v)
		}
		b.log = nil
		v.message(home+"/", "code 1")
		synctest.Wait()
		expectLog(t, b, `post {"call":1,"code":"c1","failed":false}`)
	})
}
