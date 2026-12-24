// Package alert holds the alert types and their lifecycle.
package alert

import "time"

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
	Value                      uint64
	OKStreak                   int
	OpenedAt                   time.Time
	ResolvedAt, LastNotifiedAt time.Time // zero = not yet
}
