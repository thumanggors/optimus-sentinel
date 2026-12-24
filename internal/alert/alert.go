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
	// UnreadableRule fires when a drive repeatedly gives no health data.
	UnreadableRule  = "unreadable"
	resolveAfter    = 3 // evaluations in a row that show the condition is absent
	unreadableAfter = 3 // consecutive failed reads
	remindEvery     = 24 * time.Hour
)

// EvalInput is what one evaluation of a drive knows.
type EvalInput struct {
	DeviceID                   string
	Assessment                 scoring.Assessment
	FailedReads                int // consecutive failures, standby not counted
	NewDevice, FirmwareChanged bool
	// Partial means that the stored history or alerts could not be read. Then
	// only critical alerts are raised, and none moves toward resolved.
	Partial bool
	Now     time.Time
}

// supersededBy names the rule that hides a milder one while it fires.
var supersededBy = map[string]string{"score_low": "score_critical", "temp_warning": "temp_critical",
	"spare_low": "spare_below_threshold"}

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

	for _, a := range active {
		if a.State == "resolved" {
			continue
		}
		send, better := false, false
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
			// That a rule did not fire proves nothing: its metric may be missing.
			clear, known := in.Assessment.Clear[a.RuleID]
			if a.RuleID == UnreadableRule {
				clear = in.FailedReads == 0
				known = clear // one more failure is not yet a condition
			}
			switch {
			case in.Partial, !known, firing[supersededBy[a.RuleID]]:
			case !clear:
				a.OKStreak = 0
			default:
				better = true
				a.OKStreak++
			}
			if a.OKStreak >= resolveAfter {
				a.State, a.ResolvedAt = "resolved", in.Now
			}
		}
		// No reminder while the drive looks better. A frozen streak says nothing,
		// so silence does not stop the reminders.
		if !better && reminderDue(a, in.Now) {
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

// Remind returns copies of the alerts to send again for a drive that cannot be
// evaluated now, such as one in standby. The input is not modified.
func Remind(active []Alert, now time.Time) (due []Alert) {
	for _, a := range active {
		if reminderDue(a, now) {
			a.LastNotifiedAt = now
			due = append(due, a)
		}
	}
	return due
}

// reminderDue reports whether an unacknowledged critical alert was last sent
// remindEvery ago. A notification from the future was sent with a wrong clock.
func reminderDue(a Alert, now time.Time) bool {
	return a.State == "open" && a.Severity == Critical && now.Sub(a.LastNotifiedAt).Abs() >= remindEvery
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
		case "temp_warning", "temp_critical", "spare_low", "wear_used":
			value = 0 // a gauge: every step would renotify
		}
		add(r.RuleID, severity, value, r.Message)
	}
	// No value here either, or every further failure would renotify.
	if in.FailedReads >= unreadableAfter {
		add(UnreadableRule, Warning, 0,
			fmt.Sprintf("Drive tidak bisa dibaca atau tidak memberi data kesehatan, %d kali berturut-turut", in.FailedReads))
	}
	if in.NewDevice {
		add("device_new", Info, 0, "Drive baru terdeteksi")
	}
	if in.FirmwareChanged {
		add("firmware_changed", Info, 0, "Firmware drive berubah")
	}
	// Running low is no news when the spare is already below the threshold.
	belowThreshold := slices.ContainsFunc(out, func(c condition) bool { return c.rule == supersededBy["spare_low"] })
	return slices.DeleteFunc(out, func(c condition) bool {
		return in.Partial && c.severity != Critical || belowThreshold && c.rule == "spare_low"
	})
}

// severityOf is zero for a reason that raises no alert of its own.
func severityOf(r scoring.Reason) Severity {
	if r.Cap != nil {
		return Critical
	}
	switch r.RuleID {
	case "temp_critical":
		return Critical
	case "temp_warning", "nvme_temperature", "spare_low", "pending", "offline_uncorrectable", "media_errors_rising", "realloc_rising",
		"pending_rising", "reported_uncorrect_rising", "crc_rising":
		return Warning
	case "wear_used":
		if r.Value >= scoring.WornOutPct {
			return Warning
		}
	}
	return 0
}
