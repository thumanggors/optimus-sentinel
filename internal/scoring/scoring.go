// Package scoring turns a drive's history into a health assessment with
// deterministic rules. The weights are unvalidated heuristics. It does no I/O.
package scoring

import (
	"fmt"
	"slices"
	"time"

	"optimus-sentinel/internal/model"
)

// RulesetVersion names the set of rules and weights behind an Assessment.
const RulesetVersion = "2026.12-draft"

type Status string     // "no_issues", "attention", "elevated_risk", "critical", "unknown"
type Confidence string // "high", "medium", "low"

// Reason is one rule that fired. A rule either deducts Penalty points or limits
// the score to Cap. Value is the raw count or percentage behind it, when the rule
// has one; for spare_below_threshold it is the spare consumed.
type Reason struct {
	RuleID, Message string
	Penalty         int
	Cap             *int
	Value           uint64
}

type Input struct {
	Device  model.Device
	History []model.Snapshot // ascending by time
	Now     time.Time
}

type Assessment struct {
	Score          *int // nil when the drive cannot be assessed
	Status         Status
	Confidence     Confidence
	Stale          bool
	Reasons        []Reason
	Wear           WearEstimate
	RulesetVersion string
}

// Assess scores the drive from its latest successful snapshot and the history
// leading up to it.
func Assess(in Input) Assessment {
	a := Assessment{Status: "unknown", Confidence: "low", RulesetVersion: RulesetVersion}

	base := baseline(in.History)
	a.Wear = estimateWear(in.Device, base)
	if len(base) == 0 {
		return a
	}
	latest := base[len(base)-1]
	a.Stale = in.Now.Sub(latest.TakenAt) > day
	a.Confidence = confidenceFor(in.Device, base, a.Stale)
	a.Reasons = latestReasons(latest.Metrics)
	a.Reasons = append(a.Reasons, trendReasons(base)...)
	a.Reasons = append(a.Reasons, temperatureReasons(in.Device.Kind, base)...)
	hasKey, _ := keyMetrics(in.Device.Protocol, latest.Metrics)
	a.Score = scoreOf(a.Reasons, hasKey)
	a.Status = statusFor(a.Score)
	return a
}

// keyMetrics reports whether some and whether all key metrics of the protocol
// are available. Other protocols have none.
func keyMetrics(p model.Protocol, m model.Metrics) (some, all bool) {
	var have []bool
	switch p {
	case "NVMe":
		have = []bool{m.PercentageUsed != nil, m.AvailableSparePct != nil,
			m.MediaErrors != nil, m.CriticalWarning != nil}
	case "ATA":
		have = []bool{m.ReallocatedSectors != nil, m.PendingSectors != nil, m.OfflineUncorrectable != nil}
	default:
		return false, false
	}
	return slices.Contains(have, true), !slices.Contains(have, false)
}

// latestReasons applies the rules that need only one snapshot, caps first.
func latestReasons(m model.Metrics) []Reason {
	var out []Reason
	capAt := func(rule string, limit int, value uint64, msg string) {
		out = append(out, Reason{RuleID: rule, Cap: &limit, Value: value,
			Message: fmt.Sprintf("%s (skor maksimum %d)", msg, limit)})
	}
	penalize := func(rule string, points int, value uint64, msg string) {
		out = append(out, penalty(rule, points, value, msg))
	}

	var warning uint8
	if m.CriticalWarning != nil {
		warning = *m.CriticalWarning
	}
	spare, threshold := m.AvailableSparePct, m.SpareThreshold
	hasMargin := spare != nil && threshold != nil

	if m.SmartPassed != nil && !*m.SmartPassed {
		capAt("smart_failed", 10, 0, "Drive melaporkan status SMART gagal")
	}
	if warning&0x0C != 0 {
		capAt("nvme_reliability", 15, 0,
			fmt.Sprintf("Peringatan kritis NVMe 0x%02X: keandalan menurun atau hanya bisa dibaca", warning))
	}
	if m.PrefailBelowThreshold != nil && *m.PrefailBelowThreshold {
		capAt("ata_prefail", 20, 0, "Atribut prefail ATA berada di bawah ambang vendor")
	}
	// The spare cap's value is the spare consumed, so that a worse drive has a
	// larger one. 0 means the spare percentage is unknown.
	var consumed uint64
	if spare != nil {
		consumed = uint64(100 - *spare)
	}
	switch {
	case hasMargin && *spare < *threshold:
		capAt("spare_below_threshold", 25, consumed,
			fmt.Sprintf("Cadangan NVMe %d%% di bawah ambang %d%%", *spare, *threshold))
	case warning&0x01 != 0:
		msg := fmt.Sprintf("Peringatan kritis NVMe 0x%02X: cadangan di bawah ambang", warning)
		if spare != nil {
			msg += fmt.Sprintf(", tersisa %d%%", *spare)
		}
		capAt("spare_below_threshold", 25, consumed, msg)
	}
	if warning&0x10 != 0 {
		capAt("nvme_backup_failed", 40, 0,
			fmt.Sprintf("Peringatan kritis NVMe 0x%02X: cadangan daya memori volatil gagal", warning))
	}

	if p := m.PercentageUsed; p != nil {
		points := 0
		switch {
		case *p >= 100:
			points = 35
		case *p >= 80:
			points = (*p - 80) * 25 / 19
		}
		if points > 0 {
			penalize("wear_used", points, uint64(*p), fmt.Sprintf("Keausan SSD terpakai %d%%", *p))
		}
	}
	if hasMargin && *spare-*threshold <= 10 {
		penalize("spare_low", 20, uint64(*spare),
			fmt.Sprintf("Cadangan NVMe %d%%, dekat atau di bawah ambang %d%%", *spare, *threshold))
	}

	counter := func(rule string, points int, n *uint64, label string) {
		if n != nil && *n > 0 {
			penalize(rule, points, *n, fmt.Sprintf("%s: %d", label, *n))
		}
	}
	counter("media_errors", 10, m.MediaErrors, "Kesalahan media")
	counter("realloc", 10, m.ReallocatedSectors, "Sektor yang direalokasi")
	counter("pending", 20, m.PendingSectors, "Sektor pending")
	counter("offline_uncorrectable", 20, m.OfflineUncorrectable, "Sektor tak terkoreksi saat pemindaian offline")
	counter("reported_uncorrect", 10, m.ReportedUncorrect, "Kesalahan tak terkoreksi yang dilaporkan")
	return out
}

// penalty is a Reason that deducts points.
func penalty(rule string, points int, value uint64, msg string) Reason {
	return Reason{RuleID: rule, Penalty: points, Value: value,
		Message: fmt.Sprintf("%s (penalti %d)", msg, points)}
}

// scoreOf is 100 minus the penalties, limited by the lowest cap and never below
// zero. Without any key metric only a cap makes a score.
func scoreOf(reasons []Reason, hasKey bool) *int {
	score, limit, capped := 100, 100, false
	for _, r := range reasons {
		score -= r.Penalty
		if r.Cap != nil {
			limit, capped = min(limit, *r.Cap), true
		}
	}
	if !hasKey && !capped {
		return nil
	}
	return model.Ptr(max(0, min(score, limit)))
}

func statusFor(score *int) Status {
	switch {
	case score == nil:
		return "unknown"
	case *score >= 85:
		return "no_issues"
	case *score >= 65:
		return "attention"
	case *score >= 40:
		return "elevated_risk"
	}
	return "critical"
}
