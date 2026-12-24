// Package alert holds the alert types and their lifecycle.
package alert

import (
	"fmt"
	"slices"
	"time"

	"optimus-sentinel/internal/scoring"
)

type Severity int

const (
	Info Severity = iota + 1
	Warning
	Critical
)

type State string // "open", "acknowledged", "resolved"

type Alert struct {
	ID                         int64
	DeviceID, RuleID           string
	Severity                   Severity
	State                      State
	Message                    string
	Value                      uint64 // highest seen since the alert opened
	OKStreak                   int
	OpenedAt                   time.Time
	ResolvedAt, LastNotifiedAt time.Time // zero = not yet
}

const (
	resolveAfter    = 3 // evaluations without the condition
	unreadableAfter = 3 // consecutive failed reads
	remindEvery     = 24 * time.Hour
	unreadableRule  = "unreadable"
)

// EvalInput is what one evaluation of a drive knows.
type EvalInput struct {
	DeviceID                   string
	Assessment                 scoring.Assessment
	FailedReads                int // consecutive failures, standby not counted
	NewDevice, FirmwareChanged bool
	Now                        time.Time
}

// supersededBy names the rule that hides a milder one while it fires.
var supersededBy = map[string]string{"score_low": "score_critical", "temp_warning": "temp_critical"}

// condition is something wrong with the drive in one evaluation.
type condition struct {
	rule     string
	severity Severity
	value    uint64
	message  string
}

// Evaluate moves the active alerts of a drive forward by one evaluation.
// changed holds every active alert from the input, updated, followed by the new
// ones. notify holds copies of those to send now; new alerts have no ID in
// either until they are saved. The input is not modified.
func Evaluate(active []Alert, in EvalInput) (changed []Alert, notify []Alert) {
	present := conditions(in)
	firing := map[string]bool{}
	for _, c := range present {
		firing[c.rule] = true
	}
	emit := func(a Alert, send bool) {
		if send {
			a.LastNotifiedAt = in.Now
			notify = append(notify, a)
		}
		changed = append(changed, a)
	}

	// Without a fresh, complete reading a missing condition proves nothing.
	trusted := in.Assessment.Score != nil && !in.Assessment.Stale && in.FailedReads == 0

	for _, a := range active {
		if a.State == "resolved" {
			continue
		}
		send := false
		i := slices.IndexFunc(present, func(c condition) bool { return c.rule == a.RuleID })
		if i >= 0 {
			c := present[i]
			present = slices.Delete(present, i, i+1)
			worse := c.severity > a.Severity || c.value > a.Value
			if worse {
				a.State = "open"
			}
			a.Severity = max(a.Severity, c.severity)
			a.Value = max(a.Value, c.value)
			a.Message = c.message
			a.OKStreak = 0
			send = worse
		} else {
			ok := trusted
			// Being unreadable is disproved by a successful read alone.
			if a.RuleID == unreadableRule {
				ok = in.FailedReads == 0
			}
			// The rule is only hidden: the drive is no better.
			if firing[supersededBy[a.RuleID]] {
				ok = false
			}
			if ok {
				a.OKStreak++
			}
			if a.OKStreak >= resolveAfter {
				a.State, a.ResolvedAt = "resolved", in.Now
			}
		}
		// No reminder while the drive looks better. A frozen streak says nothing,
		// so silence does not stop the reminders.
		if a.State == "open" && a.Severity == Critical && (a.OKStreak == 0 || !trusted) &&
			in.Now.Sub(a.LastNotifiedAt) >= remindEvery {
			send = true
		}
		emit(a, send)
	}

	for _, c := range present {
		a := Alert{DeviceID: in.DeviceID, RuleID: c.rule, Severity: c.severity, State: "open",
			Message: c.message, Value: c.value, OpenedAt: in.Now}
		// Info alerts report an event, so there is nothing left to resolve.
		if a.Severity == Info {
			a.State, a.ResolvedAt = "resolved", in.Now
		}
		emit(a, true)
	}
	return changed, notify
}

// conditions lists what is wrong now, at most once per rule.
func conditions(in EvalInput) []condition {
	var out []condition
	add := func(rule string, severity Severity, value uint64, message string) {
		if !slices.ContainsFunc(out, func(c condition) bool { return c.rule == rule }) {
			out = append(out, condition{rule, severity, value, message})
		}
	}

	// A score has no value: a changing number must not renotify.
	if score := in.Assessment.Score; score != nil {
		switch {
		case *score < 40:
			add("score_critical", Critical, 0, fmt.Sprintf("Skor kesehatan %d, di bawah 40", *score))
		case *score < 65:
			add("score_low", Warning, 0, fmt.Sprintf("Skor kesehatan %d, di bawah 65", *score))
		}
	}
	for _, r := range in.Assessment.Reasons {
		severity := severityOf(r)
		if severity == 0 {
			continue
		}
		value := r.Value
		switch r.RuleID {
		case "temp_warning", "temp_critical":
			value = 0 // a gauge: every warmer degree would renotify
		case "spare_below_threshold":
			// Count the spare used up, so a drop is what grows. 0 is unknown.
			if value > 0 && value <= 100 {
				value = 100 - value
			}
		}
		add(r.RuleID, severity, value, r.Message)
	}
	// No value here either, or every further failure would renotify.
	if in.FailedReads >= unreadableAfter {
		add(unreadableRule, Warning, 0, fmt.Sprintf("Drive gagal dibaca %d kali berturut-turut", in.FailedReads))
	}
	if in.NewDevice {
		add("device_new", Info, 0, "Drive baru terdeteksi")
	}
	if in.FirmwareChanged {
		add("firmware_changed", Info, 0, "Firmware drive berubah")
	}
	return out
}

// severityOf is zero for a reason that raises no alert of its own.
func severityOf(r scoring.Reason) Severity {
	if r.Cap != nil {
		return Critical
	}
	switch r.RuleID {
	case "temp_critical":
		return Critical
	case "temp_warning", "pending", "offline_uncorrectable", "media_errors_rising", "realloc_rising",
		"pending_rising", "reported_uncorrect_rising", "crc_rising":
		return Warning
	}
	return 0
}
