package alert

import (
	"slices"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

var t0 = time.Date(2026, 3, 10, 8, 30, 0, 0, time.UTC)

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// merge overwrites the alerts in old with those of the same rule in changed.
func merge(old, changed []Alert) []Alert {
	out := slices.Clone(old)
	for _, c := range changed {
		i := slices.IndexFunc(out, func(a Alert) bool { return a.RuleID == c.RuleID })
		if i < 0 {
			out = append(out, c)
		} else {
			out[i] = c
		}
	}
	return out
}

func byRule(as []Alert, rule string) Alert {
	for _, a := range as {
		if a.RuleID == rule {
			return a
		}
	}
	return Alert{}
}

func rules(as []Alert) string {
	var out []string
	for _, a := range as {
		out = append(out, a.RuleID)
	}
	return strings.Join(out, " ")
}

// in is a fresh sample in which only the given reasons are not clear.
func in(at time.Time, rs ...scoring.Reason) EvalInput {
	score := 70
	clear := map[string]bool{}
	for _, rule := range []string{"score_low", "score_critical", "smart_failed", "pending", "temp_warning", "temp_critical"} {
		clear[rule] = true
	}
	for _, r := range rs {
		clear[r.RuleID] = false
	}
	return EvalInput{DeviceID: "d", Now: at, Assessment: scoring.Assessment{Score: &score, Reasons: rs, Clear: clear}}
}

func pending(v uint64) scoring.Reason {
	return scoring.Reason{RuleID: "pending", Value: v, Penalty: 20}
}

func smartFailed() scoring.Reason {
	limit := 10
	return scoring.Reason{RuleID: "smart_failed", Cap: &limit, Message: "Drive melaporkan status SMART gagal"}
}

func withScore(at time.Time, score int) EvalInput {
	x := in(at)
	x.Assessment.Score = &score
	x.Assessment.Clear["score_low"], x.Assessment.Clear["score_critical"] = score >= 65, score >= 40
	return x
}

func TestDedupAndEscalation(t *testing.T) {
	a, n := Evaluate(nil, in(t0, pending(8)))
	eq(t, len(n), 1)
	a, n = Evaluate(a, in(t0.Add(time.Hour), pending(8)))
	eq(t, len(n), 0)
	a[0].State = "acknowledged"
	a, n = Evaluate(a, in(t0.Add(2*time.Hour), pending(9)))
	eq(t, len(n), 1)
	eq(t, a[0].State, State("open"))
}

func TestOscillatingValueDoesNotRenotify(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, pending(9)))
	a, n := Evaluate(a, in(t0.Add(time.Hour), pending(3)))
	eq(t, len(n), 0)
	eq(t, a[0].Value, uint64(9))
	_, n = Evaluate(a, in(t0.Add(2*time.Hour), pending(9)))
	eq(t, len(n), 0)
}

func TestNewAlertFields(t *testing.T) {
	r := pending(8)
	r.Message = "Sektor pending: 8"
	a, n := Evaluate(nil, in(t0, r))
	want := Alert{DeviceID: "d", RuleID: "pending", Severity: Warning, State: "open",
		Message: "Sektor pending: 8", Value: 8, OpenedAt: t0, LastNotifiedAt: t0}
	eq(t, a[0], want)
	eq(t, n[0], want)
}

func TestSeverityByRule(t *testing.T) {
	for rule, want := range map[string]Severity{
		"temp_critical": Critical, "temp_warning": Warning, "nvme_temperature": Warning, "offline_uncorrectable": Warning,
		"media_errors_rising": Warning, "realloc_rising": Warning, "pending_rising": Warning,
		"reported_uncorrect_rising": Warning, "crc_rising": Warning,
		"wear_used": 0, "spare_low": Warning, "media_errors": 0, "realloc": 0, "reported_uncorrect": 0,
	} {
		a, _ := Evaluate(nil, in(t0, scoring.Reason{RuleID: rule, Penalty: 10, Value: 1}))
		if got := byRule(a, rule).Severity; got != want {
			t.Errorf("%s: severity %d, want %d", rule, got, want)
		}
	}
	a, _ := Evaluate(nil, in(t0, smartFailed()))
	eq(t, byRule(a, "smart_failed").Severity, Critical)
}

func TestScoreRules(t *testing.T) {
	for score, want := range map[int]string{65: "", 64: "score_low", 40: "score_low", 39: "score_critical"} {
		a, _ := Evaluate(nil, withScore(t0, score))
		if got := rules(a); got != want {
			t.Errorf("score %d: rules %q, want %q", score, got, want)
		}
	}
	a, _ := Evaluate(nil, withScore(t0, 39))
	eq(t, a[0].Severity, Critical)
	// A recovering score is not a growing value.
	a, _ = Evaluate(nil, withScore(t0, 45))
	_, n := Evaluate(a, withScore(t0.Add(time.Hour), 60))
	eq(t, len(n), 0)
}

func TestResolveNeedsThreeGoodSamples(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, pending(8)))
	for i := 1; i <= 2; i++ {
		a, _ = Evaluate(a, in(t0))
		eq(t, a[0].State, State("open"))
		eq(t, a[0].OKStreak, i)
	}
	a, n := Evaluate(a, in(t0.Add(time.Hour)))
	eq(t, a[0].State, State("resolved"))
	eq(t, a[0].ResolvedAt, t0.Add(time.Hour))
	eq(t, len(n), 0)
}

func TestReturningConditionResetsStreak(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, pending(8)))
	a, _ = Evaluate(a, in(t0))
	a, _ = Evaluate(a, in(t0))
	a, n := Evaluate(a, in(t0, pending(8)))
	eq(t, a[0].OKStreak, 0)
	eq(t, len(n), 0)
}

func TestUntrustedSamplesDoNotCount(t *testing.T) {
	for name, spoil := range map[string]func(*EvalInput){
		"failed read":     func(x *EvalInput) { x.Assessment.Clear, x.FailedReads = nil, 1 },
		"metric missing":  func(x *EvalInput) { delete(x.Assessment.Clear, "pending") },
		"partial history": func(x *EvalInput) { x.Partial = true },
	} {
		a, _ := Evaluate(nil, in(t0, pending(8)))
		a, _ = Evaluate(a, in(t0))
		for range 5 {
			x := in(t0)
			spoil(&x)
			a, _ = Evaluate(a, x)
		}
		if a[0].State != "open" || a[0].OKStreak != 1 {
			t.Errorf("%s: state %s, streak %d", name, a[0].State, a[0].OKStreak)
		}
	}
}

func TestUnreadableDoesNotResolve(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, pending(8)))
	for i := 0; i < 5; i++ {
		x := in(t0)
		x.Assessment.Stale, x.Assessment.Clear, x.FailedReads = true, nil, 3
		changed, _ := Evaluate(a, x)
		a = merge(a, changed)
	}
	eq(t, byRule(a, "pending").State, State("open"))
	eq(t, byRule(a, "unreadable").Severity, Warning)
}

func TestUnreadableLifecycle(t *testing.T) {
	failed := func(n int) EvalInput {
		x := in(t0)
		x.Assessment.Score, x.Assessment.Stale, x.FailedReads = nil, true, n
		return x
	}
	a, _ := Evaluate(nil, failed(2))
	eq(t, len(a), 0)
	a, n := Evaluate(a, failed(3))
	eq(t, len(n), 1)
	a, n = Evaluate(a, failed(4))
	eq(t, len(n), 0)

	a, _ = Evaluate(a, failed(0))
	a, _ = Evaluate(a, failed(1))
	eq(t, a[0].OKStreak, 1)
	a, _ = Evaluate(a, failed(0))
	a, _ = Evaluate(a, failed(0))
	eq(t, a[0].State, State("resolved"))
}

func TestCriticalReminderAfter24h(t *testing.T) {
	a, n := Evaluate(nil, in(t0, smartFailed()))
	eq(t, len(n), 1)
	a, n = Evaluate(a, in(t0.Add(23*time.Hour), smartFailed()))
	eq(t, len(n), 0)
	a, n = Evaluate(a, in(t0.Add(24*time.Hour), smartFailed()))
	eq(t, len(n), 1)
	eq(t, a[0].LastNotifiedAt, t0.Add(24*time.Hour))
	eq(t, n[0].LastNotifiedAt, t0.Add(24*time.Hour))

	a[0].State = "acknowledged"
	a, n = Evaluate(a, in(t0.Add(72*time.Hour), smartFailed()))
	eq(t, len(n), 0)
	eq(t, a[0].State, State("acknowledged"))
}

func TestNoReminderWhileRecoveringOrForWarning(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, smartFailed()))
	_, n := Evaluate(a, in(t0.Add(48*time.Hour)))
	eq(t, len(n), 0)
	a, _ = Evaluate(nil, in(t0, pending(8)))
	_, n = Evaluate(a, in(t0.Add(48*time.Hour), pending(8)))
	eq(t, len(n), 0)
}

func TestResolvedIsNotRevived(t *testing.T) {
	old := Alert{ID: 7, DeviceID: "d", RuleID: "pending", Severity: Warning, State: "resolved", Value: 8}
	a, n := Evaluate([]Alert{old}, in(t0, pending(8)))
	eq(t, len(a), 1)
	eq(t, a[0].ID, int64(0))
	eq(t, len(n), 1)
}

func TestInfoAlerts(t *testing.T) {
	x := in(t0)
	x.NewDevice, x.FirmwareChanged = true, true
	a, n := Evaluate(nil, x)
	eq(t, rules(a), "device_new firmware_changed")
	eq(t, rules(n), "device_new firmware_changed")
	for _, al := range a {
		eq(t, al.Severity, Info)
		eq(t, al.State, State("resolved"))
		eq(t, al.ResolvedAt, t0)
		eq(t, al.LastNotifiedAt, t0)
	}
}

func TestInputUntouchedAndOrderStable(t *testing.T) {
	active := []Alert{{ID: 1, DeviceID: "d", RuleID: "pending", Severity: Warning, State: "open", Value: 1}}
	before := slices.Clone(active)
	x := in(t0, smartFailed(), pending(5), scoring.Reason{RuleID: "temp_warning", Value: 55})
	x.Assessment.Score, x.FailedReads, x.NewDevice = new(int), 3, true
	for range 20 {
		a, n := Evaluate(active, x)
		eq(t, rules(a), "pending score_critical smart_failed temp_warning unreadable device_new")
		eq(t, rules(n), rules(a))
	}
	eq(t, active[0], before[0])
}

func TestMessages(t *testing.T) {
	x := withScore(t0, 10)
	x.FailedReads, x.NewDevice, x.FirmwareChanged = 3, true, true
	a, _ := Evaluate(nil, x)
	y := withScore(t0, 50)
	b, _ := Evaluate(nil, y)
	for _, al := range append(a, b...) {
		if al.Message == "" || strings.Contains(al.Message, "\u2014") || strings.Contains(strings.ToLower(al.Message), "aman") {
			t.Errorf("%s: bad message %q", al.RuleID, al.Message)
		}
	}
}

func TestCriticalReminderSurvivesSilenceAfterOneGoodSample(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, smartFailed()))
	a, _ = Evaluate(a, in(t0.Add(time.Hour)))
	eq(t, a[0].OKStreak, 1)
	x := in(t0.Add(25 * time.Hour))
	x.Assessment.Score, x.Assessment.Stale, x.Assessment.Clear, x.FailedReads = nil, true, nil, 1
	a, n := Evaluate(a, x)
	eq(t, len(n), 1)
	eq(t, n[0].RuleID, "smart_failed")
	eq(t, a[0].OKStreak, 1)
}

func TestSpareDropRenotifiesAndRecoveryDoesNot(t *testing.T) {
	// Goes through scoring, which decides what the Value of the reason means.
	spare := func(at time.Time, left int) EvalInput {
		return EvalInput{DeviceID: "d", Now: at, Assessment: scoring.Assess(scoring.Input{
			Device: model.Device{Protocol: "NVMe", Kind: "SSD"},
			History: []model.Snapshot{{TakenAt: at, Status: "ok", Metrics: model.Metrics{
				AvailableSparePct: model.Ptr(left), SpareThreshold: model.Ptr(10)}}},
			Now: at,
		})}
	}
	a, _ := Evaluate(nil, spare(t0, 5))
	eq(t, byRule(a, "spare_below_threshold").Value, uint64(95))
	a, n := Evaluate(a, spare(t0.Add(time.Hour), 0))
	eq(t, byRule(n, "spare_below_threshold").Value, uint64(100))
	_, n = Evaluate(a, spare(t0.Add(2*time.Hour), 9))
	eq(t, len(n), 0)
}

func TestTemperatureDoesNotRenotifyPerDegree(t *testing.T) {
	for _, rule := range []string{"temp_warning", "temp_critical"} {
		a, _ := Evaluate(nil, in(t0, scoring.Reason{RuleID: rule, Value: 71}))
		a, n := Evaluate(a, in(t0.Add(time.Hour), scoring.Reason{RuleID: rule, Value: 75}))
		if len(n) != 0 || a[0].Value != 0 {
			t.Errorf("%s: notified %d, value %d", rule, len(n), a[0].Value)
		}
	}
}

func TestMilderRuleHeldWhileCriticalPresent(t *testing.T) {
	temp := func(rule string) EvalInput { return in(t0, scoring.Reason{RuleID: rule}) }
	for name, c := range map[string]struct {
		mild, severe EvalInput
		rule         string
	}{
		"score": {withScore(t0, 50), withScore(t0, 30), "score_low"},
		"temp":  {temp("temp_warning"), temp("temp_critical"), "temp_warning"},
	} {
		a, _ := Evaluate(nil, c.mild)
		for range 5 {
			changed, _ := Evaluate(a, c.severe)
			a = merge(a, changed)
		}
		if got := byRule(a, c.rule); got.State != "open" || got.OKStreak != 0 {
			t.Errorf("%s: state %s, streak %d", name, got.State, got.OKStreak)
		}
	}
}

func TestConditionNotYetFiringResetsStreak(t *testing.T) {
	a, _ := Evaluate(nil, in(t0, scoring.Reason{RuleID: "temp_warning"}))
	a, _ = Evaluate(a, in(t0))
	x := in(t0) // hot again, but not for long enough to fire
	x.Assessment.Clear["temp_warning"] = false
	a, _ = Evaluate(a, x)
	eq(t, a[0].OKStreak, 0)
	eq(t, a[0].State, State("open"))
}

func TestPartialRaisesOnlyCritical(t *testing.T) {
	x := in(t0, smartFailed(), pending(8))
	x.NewDevice, x.Partial = true, true
	a, n := Evaluate(nil, x)
	eq(t, rules(a), "smart_failed")
	eq(t, rules(n), "smart_failed")
}

func TestSpareLowIsHiddenBelowThreshold(t *testing.T) {
	limit := 25
	low, below := scoring.Reason{RuleID: "spare_low"}, scoring.Reason{RuleID: "spare_below_threshold", Cap: &limit}
	a, _ := Evaluate(nil, in(t0, below, low))
	eq(t, rules(a), "spare_below_threshold")
	a, _ = Evaluate(nil, in(t0, low))
	for range 5 {
		changed, _ := Evaluate(a, in(t0, below, low))
		a = merge(a, changed)
	}
	eq(t, byRule(a, "spare_low").State, State("open"))
}

func TestWornOutThreshold(t *testing.T) {
	for used, want := range map[uint64]int{99: 0, 100: 1, 255: 1} {
		a, _ := Evaluate(nil, in(t0, scoring.Reason{RuleID: "wear_used", Penalty: 25, Value: used}))
		if len(a) != want {
			t.Errorf("%d%%: %d alerts, want %d", used, len(a), want)
		}
	}
}

func TestRemind(t *testing.T) {
	now := t0.Add(48 * time.Hour)
	open := func(rule string, severity Severity, state State, notified time.Time) Alert {
		return Alert{ID: 1, RuleID: rule, Severity: severity, State: state, LastNotifiedAt: notified, OKStreak: 1}
	}
	active := []Alert{
		open("day", Critical, "open", now.Add(-24*time.Hour)),
		open("early", Critical, "open", now.Add(-24*time.Hour+time.Second)),
		open("never", Critical, "open", time.Time{}),
		open("future", Critical, "open", now.Add(24*time.Hour)),
		open("warning", Warning, "open", t0),
		open("acknowledged", Critical, "acknowledged", t0),
		open("resolved", Critical, "resolved", t0),
	}
	before := slices.Clone(active)
	due := Remind(active, now)
	eq(t, rules(due), rules([]Alert{active[0], active[2], active[3]}))
	for _, a := range due {
		if !a.LastNotifiedAt.Equal(now) || a.ID != 1 || a.OKStreak != 1 {
			t.Errorf("due = %+v", a)
		}
	}
	if !slices.Equal(active, before) {
		t.Error("input was modified")
	}
	eq(t, len(Remind(due, now.Add(time.Hour))), 0)
}
