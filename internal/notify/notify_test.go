package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"optimus-sentinel/internal/client"
)

var (
	t0      = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	errShow = errors.New("show failed")
)

// fakeSource answers like the service, at most page entries at a time.
type fakeSource struct {
	list  []client.Notification
	id    string // of the database
	page  int
	err   error
	calls []int64
	raw   func(after int64) (client.NotificationPage, error) // instead of all that
}

func (s *fakeSource) Notifications(_ context.Context, after int64) (client.NotificationPage, error) {
	s.calls = append(s.calls, after)
	if s.raw != nil {
		return s.raw(after)
	}
	if s.err != nil {
		return client.NotificationPage{}, s.err
	}
	var out []client.Notification
	var latest int64
	for _, n := range s.list {
		latest = n.ID
		if n.ID > after && len(out) < s.page {
			out = append(out, n)
		}
	}
	return client.NotificationPage{Notifications: out, Latest: latest, DatabaseID: s.id}, nil
}

func page(id string, latest int64, list ...client.Notification) (client.NotificationPage, error) {
	return client.NotificationPage{Notifications: list, Latest: latest, DatabaseID: id}, nil
}

type env struct {
	*Poller
	t      *testing.T
	source *fakeSource
	now    time.Time
	shown  []Message
	fail   func(Message) error
}

func newEnv(t *testing.T) *env {
	e := &env{t: t, source: &fakeSource{page: 100}, now: t0}
	e.restart(filepath.Join(t.TempDir(), "OptimusSentinel", "notify.json"))
	return e
}

// restart makes a new poller, as a new process would.
func (e *env) restart(statePath string) {
	e.Poller = &Poller{Source: e.source, StatePath: statePath, Now: func() time.Time { return e.now },
		Show: func(m Message) error {
			if e.fail != nil {
				if err := e.fail(m); err != nil {
					return err
				}
			}
			e.shown = append(e.shown, m)
			return nil
		}}
}

func (e *env) step() {
	e.t.Helper()
	if err := e.Step(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

// add queues one notification for each severity, created at the current time.
func (e *env) add(severities ...string) {
	for _, s := range severities {
		id := int64(len(e.source.list) + 1)
		model := fmt.Sprintf("Drive %d", id)
		e.source.list = append(e.source.list, client.Notification{ID: id, DeviceModel: &model, Severity: s,
			State: "open", Message: fmt.Sprintf("Pesan %d", id), CreatedAt: e.now})
	}
}

// wantShown checks the titles shown since the last call.
func (e *env) wantShown(titles ...string) {
	e.t.Helper()
	var got []string
	for _, m := range e.shown {
		got = append(got, m.Title)
	}
	if !slices.Equal(got, titles) {
		e.t.Errorf("shown %q, want %q", got, titles)
	}
	e.shown = nil
}

func (e *env) wantSaved(want string) {
	e.t.Helper()
	data, err := os.ReadFile(e.StatePath)
	if err != nil || strings.TrimSpace(string(data)) != want {
		e.t.Errorf("state %q, %v, want %s", data, err, want)
	}
}

func TestShowsEachNotificationOnce(t *testing.T) {
	e := newEnv(t)
	e.add("critical", "warning")
	e.source.list[1].DeviceModel = nil
	e.step()
	want := []Message{{"Kritis: Drive 1", "Pesan 1", true}, {"Peringatan: Drive tanpa nama", "Pesan 2", false}}
	if !slices.Equal(e.shown, want) {
		t.Errorf("shown %+v", e.shown)
	}
	e.wantSaved(`{"last_id":2}`)
	e.shown = nil

	e.step()
	e.restart(e.StatePath)
	e.step()
	e.wantShown()
	e.add("warning")
	e.step()
	e.wantShown("Peringatan: Drive 3")
}

func TestMoreThanThreeBecomeOneMessage(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "critical", "warning")
	e.step()
	e.wantShown("Peringatan: Drive 1", "Kritis: Drive 2", "Peringatan: Drive 3")

	e.add("warning", "critical", "info", "critical", "warning")
	e.step()
	if want := []Message{{"Optimus Sentinel", "4 alert baru, 2 di antaranya kritis", true}}; !slices.Equal(e.shown, want) {
		t.Errorf("shown %+v", e.shown)
	}
	e.wantSaved(`{"last_id":8}`)
	e.shown = nil

	e.add("warning", "warning", "warning", "warning")
	e.fail = func(Message) error { return errShow }
	if err := e.Step(context.Background()); !errors.Is(err, errShow) {
		t.Errorf("error %v", err)
	}
	e.wantSaved(`{"last_id":8}`)
	e.fail = nil
	e.step()
	if want := []Message{{"Optimus Sentinel", "4 alert baru, 0 di antaranya kritis", false}}; !slices.Equal(e.shown, want) {
		t.Errorf("shown %+v", e.shown)
	}
}

// The service queues each reminder and each escalation of an alert.
func TestOneMessageForEachAlert(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "warning", "critical", "critical", "critical")
	for i, alertID := range []int64{7, 8, 7, 7, 7} {
		e.source.list[i].AlertID = alertID
	}
	e.step()
	e.wantShown("Peringatan: Drive 2", "Kritis: Drive 5")
	e.wantSaved(`{"last_id":5}`)

	e.add("warning", "critical", "critical", "warning", "warning", "warning", "info") // five alerts
	for i, alertID := range []int64{1, 2, 2, 3, 4, 5, 5} {
		e.source.list[5+i].AlertID = alertID
	}
	e.step()
	if len(e.shown) != 1 || e.shown[0].Body != "5 alert baru, 1 di antaranya kritis" {
		t.Errorf("shown %+v", e.shown)
	}
	e.wantSaved(`{"last_id":12}`)
	e.shown = nil

	e.add("warning", "info") // the last entry is not shown, but does not hide the other
	e.source.list[12].AlertID, e.source.list[13].AlertID = 9, 9
	e.step()
	e.wantShown("Peringatan: Drive 13")
}

func TestFailureAmongEntriesOfOneAlert(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "critical", "warning")
	e.source.list[0].AlertID, e.source.list[2].AlertID = 7, 7
	e.fail = func(Message) error { return errShow }
	if err := e.Step(context.Background()); !errors.Is(err, errShow) {
		t.Errorf("error %v", err)
	}
	e.wantSaved(`{"last_id":1}`)
	e.fail = nil
	e.step()
	e.wantShown("Kritis: Drive 2", "Peringatan: Drive 3")
	e.wantSaved(`{"last_id":3}`)
}

func TestOldOnesSayWhenTheyWereRecorded(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("WIB", 7*60*60)
	defer func() { time.Local = local }()
	e := newEnv(t)
	e.add("critical", "warning", "warning")
	e.source.list[0].CreatedAt = time.Date(2026, 12, 19, 20, 5, 0, 0, time.UTC)
	e.source.list[1].CreatedAt = t0.Add(-time.Hour)
	e.source.list[2].CreatedAt = t0.Add(-time.Hour - time.Second)
	e.step()
	want := []Message{{"Kritis: Drive 1", "Tercatat 20 Des 2026, 03.05: Pesan 1", true},
		{"Peringatan: Drive 2", "Pesan 2", false},
		{"Peringatan: Drive 3", "Tercatat 25 Des 2026, 13.59: Pesan 3", false}}
	if !slices.Equal(e.shown, want) {
		t.Errorf("shown %+v", e.shown)
	}
}

func TestSkippedOnesDoNotCountAndAreSaved(t *testing.T) {
	e := newEnv(t)
	e.add("critical", "critical", "info", "warning", "warning", "warning", "info")
	e.source.list[0].CreatedAt = t0.Add(-maxAge - time.Second)
	e.source.list[1].CreatedAt = t0.Add(-maxAge - time.Hour)
	e.source.list[3].CreatedAt = t0.Add(-maxAge)             // just young enough
	e.source.list[4].CreatedAt = t0.Add(30 * 24 * time.Hour) // the clock was wrong
	e.step()
	e.wantShown("Peringatan: Drive 4", "Peringatan: Drive 5", "Peringatan: Drive 6")
	e.wantSaved(`{"last_id":7}`)

	e.add("info")
	e.step()
	e.wantShown()
	e.wantSaved(`{"last_id":8}`)
}

func TestFailedShowIsTriedAgainWithoutRepeating(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "info", "critical", "warning")
	e.fail = func(m Message) error {
		if m.Critical {
			return errShow
		}
		return nil
	}
	if err := e.Step(context.Background()); !errors.Is(err, errShow) {
		t.Errorf("error %v", err)
	}
	e.wantShown("Peringatan: Drive 1")
	e.wantSaved(`{"last_id":2}`)
	if !e.Connected() {
		t.Error("a failed Show counts as a lost connection")
	}

	e.fail = nil
	e.restart(e.StatePath)
	e.step()
	e.wantShown("Kritis: Drive 3", "Peringatan: Drive 4")
}

func TestEachShownOneIsSavedBeforeTheNext(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "warning")
	e.fail = func(m Message) error {
		if m.Title == "Peringatan: Drive 2" {
			e.wantSaved(`{"last_id":1}`)
		}
		return nil
	}
	e.step()
	e.wantShown("Peringatan: Drive 1", "Peringatan: Drive 2")
}

func TestReplacedDatabaseStartsOver(t *testing.T) {
	e := newEnv(t)
	e.add(slices.Repeat([]string{"warning"}, 9)...)
	e.step()
	e.shown = nil

	e.source.list = nil
	e.add("critical", "warning")
	e.source.list[0].CreatedAt = t0.Add(-maxAge - time.Hour)
	e.source.calls = nil
	e.step()
	e.wantShown("Peringatan: Drive 2")
	e.wantSaved(`{"last_id":2}`)
	if !slices.Equal(e.source.calls, []int64{9, 0}) {
		t.Errorf("asked after %v", e.source.calls)
	}

	e.source.list = nil // replaced by an empty one
	e.step()
	e.wantSaved(`{"last_id":0}`)
	e.add("warning")
	e.step()
	e.wantShown("Peringatan: Drive 1")
}

func TestReplacedDatabaseBetweenPages(t *testing.T) {
	e := newEnv(t)
	e.add(slices.Repeat([]string{"warning"}, 8)...)
	old := e.source.list
	e.source.list = nil
	e.add("critical")
	e.source.raw = func(after int64) (client.NotificationPage, error) {
		if len(e.source.calls) == 1 {
			return page("", 8, old[:4]...)
		}
		return page("", 1, e.source.list[min(after, 1):]...)
	}
	e.step()
	e.wantShown("Kritis: Drive 1")
	e.wantSaved(`{"last_id":1}`)
}

// The ids of the new database have caught up with those of the old one.
func TestOtherDatabaseWithTheSameIDs(t *testing.T) {
	e := newEnv(t)
	e.source.id = "old"
	e.add("warning", "warning")
	e.step()
	e.wantSaved(`{"last_id":2,"database_id":"old"}`)
	e.shown = nil

	e.source.list, e.source.id = nil, "new"
	e.add("critical", "info", "warning")
	e.source.list[2].CreatedAt = t0.Add(-maxAge - time.Hour)
	e.source.calls = nil
	e.step()
	e.wantShown("Kritis: Drive 1")
	e.wantSaved(`{"last_id":3,"database_id":"new"}`)
	if !slices.Equal(e.source.calls, []int64{2, 0}) {
		t.Errorf("asked after %v", e.source.calls)
	}
	e.step()
	e.restart(e.StatePath)
	e.step()
	e.wantShown()

	// A restored backup has the same id.
	e.source.list = e.source.list[:1]
	e.step()
	e.wantShown("Kritis: Drive 1")
	e.wantSaved(`{"last_id":1,"database_id":"new"}`)
}

func TestStateAndAnswerWithoutADatabaseID(t *testing.T) {
	e := newEnv(t)
	e.add("warning")
	e.step() // an older service
	e.wantSaved(`{"last_id":1}`)
	e.wantShown("Peringatan: Drive 1")

	e.source.id = "a"
	e.restart(e.StatePath)
	e.step()
	e.wantShown("Peringatan: Drive 1")
	e.wantSaved(`{"last_id":1,"database_id":"a"}`)

	e.source.id = "" // the older service again
	e.add("warning")
	e.step()
	e.wantShown("Peringatan: Drive 2")
	e.wantSaved(`{"last_id":2,"database_id":"a"}`)
}

func TestFirstAnswerIsNotAskedForTwice(t *testing.T) {
	e := newEnv(t)
	e.source.id = "a"
	e.step()
	e.wantSaved(`{"last_id":0,"database_id":"a"}`)
	if len(e.source.calls) != 1 {
		t.Errorf("asked after %v", e.source.calls)
	}
}

func TestOtherDatabaseBetweenPages(t *testing.T) {
	e := newEnv(t)
	e.add(slices.Repeat([]string{"warning"}, 8)...)
	old := e.source.list
	e.source.list = nil
	e.add("critical", "warning", "info", "info", "info", "info", "info", "info")
	e.source.raw = func(after int64) (client.NotificationPage, error) {
		if len(e.source.calls) == 1 {
			return page("old", 8, old[:4]...)
		}
		return page("new", 8, e.source.list[after:]...)
	}
	e.step()
	e.wantShown("Kritis: Drive 1", "Peringatan: Drive 2")
	e.wantSaved(`{"last_id":8,"database_id":"new"}`)
	if !slices.Equal(e.source.calls, []int64{0, 4, 0}) {
		t.Errorf("asked after %v", e.source.calls)
	}
}

// Every answer comes from another database than the one before.
func TestOneResetPerStep(t *testing.T) {
	e := newEnv(t)
	e.add("critical", "critical", "critical")
	e.source.raw = func(after int64) (client.NotificationPage, error) {
		return page(fmt.Sprint("db", len(e.source.calls)), 3, e.source.list[after:min(after+1, 3)]...)
	}
	e.step()
	if !slices.Equal(e.source.calls, []int64{0, 1, 0, 1}) {
		t.Errorf("asked after %v", e.source.calls)
	}
	// What is saved belongs together: the id of the third answer and its only entry.
	e.wantShown("Kritis: Drive 1")
	e.wantSaved(`{"last_id":1,"database_id":"db3"}`)
}

func TestResetCountsOnlyWhenTheListWasRead(t *testing.T) {
	e := newEnv(t)
	e.source.id = "a"
	e.add("warning", "warning")
	e.step()
	e.shown = nil
	healthy := e.source.raw
	e.source.raw = func(after int64) (client.NotificationPage, error) {
		if after == 0 {
			return client.NotificationPage{}, client.ErrUnreachable
		}
		return page("b", 2)
	}
	if err := e.Step(context.Background()); !errors.Is(err, client.ErrUnreachable) {
		t.Errorf("error %v", err)
	}
	e.wantSaved(`{"last_id":2,"database_id":"a"}`)
	e.source.raw = healthy
	e.step() // it was the old database after all
	e.wantShown()
}

func TestRestartAfterResetWithAFailedShow(t *testing.T) {
	e := newEnv(t)
	e.source.id = "a"
	e.add("warning", "warning")
	e.step()
	e.shown = nil
	e.source.id = "b"
	e.fail = func(Message) error { return errShow }
	if err := e.Step(context.Background()); !errors.Is(err, errShow) {
		t.Errorf("error %v", err)
	}
	e.wantSaved(`{"last_id":0,"database_id":"b"}`)
	e.fail = nil
	e.restart(e.StatePath)
	e.step()
	e.wantShown("Peringatan: Drive 1", "Peringatan: Drive 2")
}

func TestBacklogIsReadInPages(t *testing.T) {
	e := newEnv(t)
	e.add(slices.Repeat([]string{"warning", "critical"}, 125)...)
	e.step()
	if len(e.shown) != 1 || e.shown[0].Body != "250 alert baru, 125 di antaranya kritis" {
		t.Errorf("shown %+v", e.shown)
	}
	e.wantSaved(`{"last_id":250}`)
	if !slices.Equal(e.source.calls, []int64{0, 100, 200}) {
		t.Errorf("asked after %v", e.source.calls)
	}
}

func TestLostConnectionBetweenPagesShowsNothingYet(t *testing.T) {
	e := newEnv(t)
	e.source.page = 1
	e.add("warning", "warning")
	e.source.raw = func(after int64) (client.NotificationPage, error) {
		if after == 0 {
			return page("", 2, e.source.list[:1]...)
		}
		return client.NotificationPage{}, client.ErrUnreachable
	}
	if err := e.Step(context.Background()); !errors.Is(err, client.ErrUnreachable) || e.Connected() {
		t.Errorf("error %v, connected %v", err, e.Connected())
	}
	e.wantShown()
	e.source.raw = nil
	e.step()
	e.wantShown("Peringatan: Drive 1", "Peringatan: Drive 2")
}

func TestServerWithoutProgressEndsTheStep(t *testing.T) {
	one := []client.Notification{{ID: 1, Severity: "warning", Message: "x", CreatedAt: t0}}
	for name, tc := range map[string]struct {
		raw   func(after int64) (client.NotificationPage, error)
		shown int
	}{
		"same page again":   {func(int64) (client.NotificationPage, error) { return page("", 50, one...) }, 1},
		"nothing but newer": {func(int64) (client.NotificationPage, error) { return page("", 50) }, 0},
		"latest below all":  {func(int64) (client.NotificationPage, error) { return page("", -1) }, 0},
	} {
		e := newEnv(t)
		e.source.raw = tc.raw
		e.step()
		e.step()
		if len(e.shown) != tc.shown || len(e.source.calls) > 5 {
			t.Errorf("%s: shown %+v, %d calls", name, e.shown, len(e.source.calls))
		}
	}
}

func TestDamagedStateCountsAsZeroAndIsReplaced(t *testing.T) {
	for _, content := range []string{"", "{", "null", "[]", `{"last_id":"3"}`, `{"last_id":-3}`, `{}`, `{"last_id":null}`, `{"last_id":3,"database_id":4}`, "\x00\x00"} {
		e := newEnv(t)
		if err := os.MkdirAll(filepath.Dir(e.StatePath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.StatePath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		e.step() // also when there is nothing to show
		e.wantSaved(`{"last_id":0}`)
		if e.source.calls[0] != 0 {
			t.Errorf("%q: asked after %d", content, e.source.calls[0])
		}
	}
}

func TestUnwritableStateDoesNotRepeat(t *testing.T) {
	e := newEnv(t)
	blocked := filepath.Dir(e.StatePath)
	if err := os.WriteFile(blocked, nil, 0o600); err != nil { // a file where the folder belongs
		t.Fatal(err)
	}
	e.add("warning", "critical")
	for range 3 {
		if err := e.Step(context.Background()); err == nil || errors.Is(err, client.ErrUnreachable) {
			t.Errorf("error %v", err)
		}
		if !e.Connected() {
			t.Error("counts as a lost connection")
		}
	}
	e.wantShown("Peringatan: Drive 1", "Kritis: Drive 2")

	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	e.source.err = client.ErrUnreachable // saving does not need the service
	if err := e.Step(context.Background()); !errors.Is(err, client.ErrUnreachable) {
		t.Errorf("error %v", err)
	}
	e.wantSaved(`{"last_id":2}`)
	entries, err := os.ReadDir(blocked)
	if err != nil || len(entries) != 1 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

const lost = "Pemantauan drive tidak terhubung"

func TestLostConnectionIsToldOnce(t *testing.T) {
	for _, cause := range []error{client.ErrUnreachable, client.ErrImpostor, client.ErrNoToken} {
		e := newEnv(t)
		fails := func(after time.Duration) {
			t.Helper()
			e.now = e.now.Add(after)
			if err := e.Step(context.Background()); !errors.Is(err, cause) || e.Connected() {
				t.Errorf("error %v, connected %v", err, e.Connected())
			}
		}
		e.source.err = cause
		fails(0) // never connected: counts from the start
		fails(5 * time.Minute)
		e.wantShown()
		fails(time.Second)
		e.wantShown(lost)
		fails(time.Hour)
		e.wantShown()

		e.source.err = nil
		e.step()
		if !e.Connected() {
			t.Error("not connected")
		}
		e.source.err = cause
		fails(8 * time.Hour) // the computer slept: the first failure starts the count
		fails(5 * time.Minute)
		e.wantShown()
		e.fail = func(Message) error { return errShow }
		e.now = e.now.Add(time.Second)
		if err := e.Step(context.Background()); !errors.Is(err, errShow) || !errors.Is(err, cause) {
			t.Errorf("error %v", err)
		}
		e.fail = nil
		fails(30 * time.Second)
		e.wantShown(lost)
		fails(30 * time.Second)
		e.wantShown()
	}
}

func TestShortInterruptionsDoNotAddUp(t *testing.T) {
	e := newEnv(t)
	for range 5 {
		e.source.err = client.ErrUnreachable
		for range 2 {
			e.Step(context.Background())
			e.now = e.now.Add(4 * time.Minute)
		}
		e.source.err = nil
		e.step()
	}
	e.wantShown()
}

func TestStoppingIsNoLostConnection(t *testing.T) {
	e := newEnv(t)
	e.step()
	ctx, cancel := context.WithCancel(context.Background())
	e.source.raw = func(int64) (client.NotificationPage, error) {
		cancel()
		return client.NotificationPage{}, fmt.Errorf("%w: %w", client.ErrUnreachable, context.Canceled)
	}
	if err := e.Step(ctx); !errors.Is(err, context.Canceled) || !e.Connected() {
		t.Errorf("error %v, connected %v", err, e.Connected())
	}
}

func TestStoppingBetweenMessages(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "warning")
	ctx, cancel := context.WithCancel(context.Background())
	e.fail = func(Message) error { cancel(); return nil }
	if err := e.Step(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	e.wantShown("Peringatan: Drive 1")
	e.wantSaved(`{"last_id":1}`)
}

func TestTextOfTheDriveIsCleaned(t *testing.T) {
	e := newEnv(t)
	e.add("warning", "warning")
	model, blank := "A\x00\x1b[31m\u202eB\n\xff", " \n"
	e.source.list[0].DeviceModel, e.source.list[1].DeviceModel = &model, &blank
	e.step()
	e.wantShown("Peringatan: A  [31m B \ufffd", "Peringatan: Drive tanpa nama")
}

func TestBodyIsNeverEmpty(t *testing.T) {
	e := newEnv(t)
	e.add("critical")
	e.source.list[0].Message = "\n"
	e.step()
	if len(e.shown) != 1 || e.shown[0].Body != "Rincian tidak tersedia" {
		t.Errorf("shown %+v", e.shown)
	}
}

// The clock in the bubble is a fake one, so nothing waits here.
func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		var steps []error
		e.OnStep = func(err error) {
			steps = append(steps, err)
			if e.Connected() != (err == nil) {
				t.Errorf("connected %v after %v", e.Connected(), err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { e.Run(ctx, 30*time.Second); close(done) }()

		synctest.Wait()
		if len(steps) != 1 {
			t.Errorf("%d steps at the start", len(steps))
		}
		e.source.err = client.ErrUnreachable
		time.Sleep(61 * time.Second)
		if len(steps) != 3 || steps[0] != nil || !errors.Is(steps[2], client.ErrUnreachable) {
			t.Errorf("steps %v", steps)
		}
		before := time.Now()
		cancel()
		<-done
		if waited := time.Since(before); waited != 0 {
			t.Errorf("stopped after %v", waited)
		}
	})
}

func TestRunWithAnEndedContextDoesNothing(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.Run(ctx, time.Hour)
	if len(e.source.calls) != 0 {
		t.Errorf("%d calls", len(e.source.calls))
	}
}

func TestStatePath(t *testing.T) {
	abs := t.TempDir()
	for name, tc := range map[string]struct {
		goos string
		env  map[string]string
		want string
	}{
		"windows":             {"windows", map[string]string{"LOCALAPPDATA": abs, "HOME": "x"}, filepath.Join(abs, "OptimusSentinel", "notify.json")},
		"windows, not set":    {"windows", nil, ""},
		"linux":               {"linux", map[string]string{"XDG_STATE_HOME": abs, "HOME": "x"}, filepath.Join(abs, "optimus-sentinel", "notify.json")},
		"linux, only home":    {"linux", map[string]string{"HOME": abs}, filepath.Join(abs, ".local", "state", "optimus-sentinel", "notify.json")},
		"linux, relative XDG": {"linux", map[string]string{"XDG_STATE_HOME": "x", "HOME": abs}, filepath.Join(abs, ".local", "state", "optimus-sentinel", "notify.json")},
		"linux, not set":      {"linux", nil, ""},
	} {
		got, err := statePath(tc.goos, func(key string) string { return tc.env[key] })
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}
