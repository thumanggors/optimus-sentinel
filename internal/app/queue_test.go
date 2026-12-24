package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/store"
)

func newQueueEnv(t *testing.T) *env {
	e := newEnv(t)
	e.app.Channels = []string{"webhook", "desktop"}
	return e
}

// queued counts the entries of a channel for a rule.
func (e *env) queued(channel, rule string) int {
	e.t.Helper()
	all, err := e.app.Store.After(channel, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	n := 0
	for _, q := range all {
		if q.Alert.RuleID == rule {
			n++
		}
	}
	return n
}

func failingNVMe() string { return nvmeLog(40, 1, 100, 0, false, 8) }

func TestChannelsQueueInsteadOfSending(t *testing.T) {
	e := newQueueEnv(t)
	e.col.set(nvme, failingNVMe(), nil)
	id := e.cycle()[0].Device.ID
	if len(e.notifier.sent) != 0 {
		t.Fatalf("sent %v", e.notifier.rules())
	}
	for _, channel := range e.app.Channels {
		due, err := e.app.Store.Due(channel, e.now, 100)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(due, func(q store.Queued) bool { return q.Alert.RuleID == "smart_failed" })
		if i < 0 || due[i].Alert.ID == 0 || due[i].DeviceID != id || !due[i].CreatedAt.Equal(t0) {
			t.Fatalf("%s: due = %+v", channel, due)
		}
		if n := e.queued(channel, "device_new"); n != 1 {
			t.Errorf("%s: device_new queued %d times", channel, n)
		}
	}
	// An open alert is not queued again.
	for range 5 {
		e.cycle()
	}
	if n := e.queued("webhook", "smart_failed"); n != 1 {
		t.Errorf("smart_failed queued %d times", n)
	}

	// The channels can change between runs, back to sending as well.
	e.app.Channels = []string{"desktop"}
	e.now = e.now.Add(24 * time.Hour)
	e.cycle()
	if w, d := e.queued("webhook", "smart_failed"), e.queued("desktop", "smart_failed"); w != 1 || d != 2 {
		t.Errorf("queued %d for webhook, %d for desktop", w, d)
	}
	e.app.Channels = nil
	e.now = e.now.Add(24 * time.Hour)
	e.cycle()
	if d := e.queued("desktop", "smart_failed"); d != 2 || e.sentCount("smart_failed") != 1 {
		t.Errorf("queued %d, sent %v", d, e.notifier.rules())
	}
}

func TestStandbyDriveIsReminded(t *testing.T) {
	e := newQueueEnv(t)
	e.col.set(nvme, failingNVMe(), nil)
	id := e.cycle()[0].Device.ID
	e.col.set(nvme, "", collector.ErrStandby)
	e.cycle()
	if n := e.queued("webhook", "smart_failed"); n != 1 {
		t.Fatalf("queued %d times within a day", n)
	}
	e.now = t0.Add(25 * time.Hour)
	for range 3 {
		if r := e.cycle()[0]; r.Status != "standby" || r.Err != nil {
			t.Fatalf("report %+v", r)
		}
		if n := e.queued("desktop", "smart_failed"); n != 2 {
			t.Fatalf("queued %d times, want one reminder", n)
		}
		// The first one is still waiting, so the webhook needs no second.
		if n := e.queued("webhook", "smart_failed"); n != 1 {
			t.Fatalf("%d webhook entries", n)
		}
	}
	if a, ok := e.alert(id, "smart_failed"); !ok || !a.LastNotifiedAt.Equal(t0.Add(25*time.Hour)) || !a.OpenedAt.Equal(t0) {
		t.Errorf("alert %+v", a)
	}
}

func TestStandbyWithoutChannelsSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, failingNVMe(), nil)
	e.cycle()
	e.notifier.sent = nil
	e.col.set(nvme, "", collector.ErrStandby)
	e.now = t0.Add(25 * time.Hour)
	e.cycle()
	if len(e.notifier.sent) != 0 {
		t.Errorf("sent %v", e.notifier.rules())
	}
}

// notifyFunc is safe to use from several goroutines if the function is.
type notifyFunc func(context.Context, alert.Alert) error

func (f notifyFunc) Send(ctx context.Context, a alert.Alert, _ model.Device) (int, error) {
	return 1, f(ctx, a)
}

func TestUnsavedCriticalIsSentDirectly(t *testing.T) {
	e := newQueueEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
	// Only the queue refuses writes: the alert must not be marked as notified.
	e.exec(`CREATE TRIGGER q BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'disk'); END`)
	e.col.set(nvme, nvmeLog(40, 1, 100, 9, false, 8), nil)
	got := make(chan alert.Alert, 100)
	e.app.Notifier = notifyFunc(func(ctx context.Context, a alert.Alert) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no deadline")
		}
		got <- a
		return errors.New("webhook down")
	})
	reports, err := e.app.RunOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "webhook down") {
		t.Errorf("err = %v", err)
	}
	if reports[0].Err == nil {
		t.Error("the failed queue is not in the report")
	}
	close(got)
	var rules []string
	for a := range got {
		rules = append(rules, a.RuleID)
		if a.Severity != alert.Critical {
			t.Errorf("sent %+v", a)
		}
	}
	slices.Sort(rules)
	if !slices.Equal(rules, []string{"nvme_reliability", "score_critical", "smart_failed"}) {
		t.Errorf("sent %v", rules)
	}

	// Once the queue works again, everything is queued, warnings too.
	e.exec(`DROP TRIGGER q`)
	e.cycle()
	for _, rule := range []string{"smart_failed", "media_errors_rising"} {
		if n := e.queued("webhook", rule); n != 1 {
			t.Errorf("%s queued %d times", rule, n)
		}
	}
}

func TestDirectSendDoesNotHoldUpTheRun(t *testing.T) {
	defer func(d time.Duration) { directTimeout = d }(directTimeout)
	if directTimeout != 10*time.Second {
		t.Errorf("limit is %v", directTimeout)
	}
	directTimeout = 100 * time.Millisecond
	e := newQueueEnv(t)
	e.app.Store = nil
	e.col.set(nvme, failingNVMe(), nil)
	release := make(chan struct{})
	defer close(release)
	// It ignores its context, and there are several alerts.
	e.app.Notifier = notifyFunc(func(context.Context, alert.Alert) error { <-release; return nil })
	start := time.Now()
	if _, err := e.app.RunOnce(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}

// The alerts were raised without a webhook, or by the once command.
func TestOpenAlertsThatNeverReachedTheWebhookAreQueuedOnce(t *testing.T) {
	for name, c := range map[string]struct {
		before func(e *env)
		want   int
	}{
		"desktop only":   {func(e *env) { e.app.Channels = []string{"desktop"} }, 1},
		"never sent":     {func(e *env) { e.app.Notifier = nil }, 1},
		"failed to send": {func(e *env) { e.notifier.fail = map[string]error{"smart_failed": errors.New("down")} }, 1},
		"sent":           {func(e *env) {}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c.before(e)
			e.col.set(nvme, failingNVMe(), nil)
			e.app.RunOnce(context.Background())
			e.app.Channels = []string{"desktop", "webhook"}
			for range 5 {
				e.cycle()
			}
			if n := e.queued("webhook", "smart_failed"); n != c.want {
				t.Errorf("queued %d times, want %d", n, c.want)
			}
			if n := e.queued("webhook", "device_new"); n != 0 {
				t.Errorf("an event that is over was queued %d times", n)
			}
		})
	}
}

// Nothing can be saved, so every run raises the same alerts again.
func TestUnsavedCriticalIsSentOnceADay(t *testing.T) {
	for name, prepare := range map[string]func(e *env){
		"no database":   func(e *env) { e.app.Store = nil },
		"unknown drive": func(e *env) { e.refuseWrites() },
		"known drive": func(e *env) {
			e.col.set(nvme, healthyNVMe(), nil)
			e.cycle()
			e.refuseWrites()
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newQueueEnv(t)
			prepare(e)
			var mu sync.Mutex
			sent, down := map[string]int{}, true
			e.app.Notifier = notifyFunc(func(_ context.Context, a alert.Alert) error {
				mu.Lock()
				defer mu.Unlock()
				if down {
					return errors.New("webhook down")
				}
				sent[a.RuleID]++
				return nil
			})
			start := e.now
			run := func(after time.Duration, json string, want map[string]int) {
				t.Helper()
				e.now = start.Add(after)
				e.col.set(nvme, json, nil)
				e.app.RunOnce(context.Background())
				if !maps.Equal(sent, want) {
					t.Fatalf("after %v: sent %v, want %v", after, sent, want)
				}
			}
			run(0, failingNVMe(), map[string]int{})
			down = false // what failed must not count as sent
			for i := range 30 {
				run(time.Duration(i+1)*time.Minute, failingNVMe(), map[string]int{"smart_failed": 1, "nvme_reliability": 1, "score_critical": 1})
			}
			run(23*time.Hour, failingNVMe(), map[string]int{"smart_failed": 1, "nvme_reliability": 1, "score_critical": 1})
			run(25*time.Hour, failingNVMe(), map[string]int{"smart_failed": 2, "nvme_reliability": 2, "score_critical": 2})
		})
	}
}

func TestDirectSendRepeatsWhatIsWorseOrOfAnotherDrive(t *testing.T) {
	now := t0
	n := &fakeNotifier{}
	var mu sync.Mutex
	a := &App{Now: func() time.Time { return now }, Notifier: notifyFunc(func(ctx context.Context, x alert.Alert) error {
		mu.Lock()
		defer mu.Unlock()
		_, err := n.Send(ctx, x, model.Device{})
		return err
	})}
	send := func(d model.Device, value uint64, want int) {
		t.Helper()
		x := alert.Alert{RuleID: "r", Severity: alert.Critical, Value: value}
		if err := a.sendDirect(context.Background(), []outgoing{{x, d}}); err != nil {
			t.Fatal(err)
		}
		if len(n.sent) != want {
			t.Fatalf("value %d: sent %d times, want %d", value, len(n.sent), want)
		}
	}
	one := model.Device{Path: "/dev/sda", Serial: "1"}
	send(one, 5, 1)
	send(one, 4, 1)
	send(one, 5, 1)
	send(one, 6, 2)
	send(one, 6, 2)
	send(model.Device{Path: "/dev/sda", Serial: "2"}, 6, 3) // swapped
	known := model.Device{ID: "id", Path: "/dev/sda", Serial: "1"}
	send(known, 6, 4)
	known.Path = "/dev/sdb"
	send(known, 6, 4)
	now = now.Add(-25 * time.Hour) // the clock was ahead
	send(known, 6, 5)
}

func TestCriticalThatCanNeitherBeSavedNorSentIsAnError(t *testing.T) {
	e := newQueueEnv(t)
	e.app.Store, e.app.Notifier = nil, nil
	e.col.set(nvme, failingNVMe(), nil)
	if _, err := e.app.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "smart_failed") {
		t.Errorf("err = %v", err)
	}
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
}
