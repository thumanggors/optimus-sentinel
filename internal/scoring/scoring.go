// Package scoring turns a drive's history into a health assessment with
// deterministic rules. The weights are unvalidated heuristics. It does no I/O.
package scoring

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"optimus-sentinel/internal/model"
)

// RulesetVersion names the set of rules and weights behind an Assessment.
const RulesetVersion = "2026.12-draft.3"

const (
	// WornOutPct is the wear at which the vendor's endurance rating is used up.
	WornOutPct = 100
	// Scores below these mean elevated risk and critical.
	scoreLow      = 65
	scoreCritical = 40
)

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
	History []model.Snapshot // in the order the samples were taken
	Now     time.Time
}

type Assessment struct {
	Score      *int // nil when the drive cannot be assessed
	Status     Status
	Confidence Confidence
	Stale      bool
	Reasons    []Reason
	// Clear says for each rule, and for score_low and score_critical, whether the
	// newest sample shows that its condition is absent. A rule that this sample
	// tells nothing about is not listed, and none is when the read failed.
	Clear          map[string]bool
	Wear           WearEstimate
	RulesetVersion string
}

// Assess scores the drive from its latest successful snapshot and the history
// leading up to it. A metric that the drive used to report and that is missing
// now keeps its last known value in the rules: losing it is no recovery.
func Assess(in Input) Assessment {
	a := Assessment{Status: "unknown", Confidence: "low", RulesetVersion: RulesetVersion}

	oks := okSamples(in.History)
	base := baseline(oks)
	a.Wear = estimateWear(in.Device, base)
	if len(oks) == 0 {
		return a
	}
	latest := oks[len(oks)-1]
	// A sample from the future was taken with a wrong clock, so its age is unknown.
	a.Stale = in.Now.Sub(latest.TakenAt).Abs() > day
	a.Confidence = confidenceFor(in.Device, base, a.Stale)

	known := lastKnown(oks)
	unseen := prefailNotSeenHealthy(oks)
	if len(unseen) > 0 {
		known.PrefailBelowThreshold = model.Ptr(true)
	}
	reasons := latestReasons(known, smartFailed(in.Device.Protocol, oks))
	reasons = append(reasons, trendReasons(oks, base)...)
	warn, crit := TemperatureLimits(in.Device.Kind, known.TempWarnC, known.TempCritC)
	a.Reasons = append(slices.Clone(reasons), temperatureReasons(oks, warn, crit, temperatureSamples)...)

	reported := reportedRules(latest.Metrics, known)
	if p := latest.Metrics.PrefailBelowThreshold; p != nil && !*p && len(unseen) > 0 {
		// The other attributes are fine, which tells nothing about these.
		reported["ata_prefail"] = false
	}
	for i, r := range a.Reasons {
		if !reported[r.RuleID] {
			a.Reasons[i].Message += ", tidak dilaporkan pada pembacaan terbaru"
		}
	}
	hasKey, _ := keyMetrics(in.Device.Protocol, latest.Metrics)
	a.Score = scoreOf(a.Reasons, hasKey)
	a.Status = statusFor(a.Score)

	if in.History[len(in.History)-1].Status != "ok" || a.Stale {
		return a
	}
	a.Clear = map[string]bool{}
	for rule, ok := range reported {
		if ok {
			a.Clear[rule] = !slices.ContainsFunc(a.Reasons, func(r Reason) bool { return r.RuleID == rule })
		}
	}
	// These are not clear yet when the rule merely does not fire.
	m := latest.Metrics
	if m.SmartPassed != nil {
		a.Clear["smart_failed"] = *m.SmartPassed
	}
	if m.PercentageUsed != nil {
		a.Clear["wear_used"] = *m.PercentageUsed < WornOutPct
	}
	if m.TemperatureC != nil {
		a.Clear["temp_warning"] = *m.TemperatureC <= warn.C
		a.Clear["temp_critical"] = *m.TemperatureC <= crit.C
	}
	switch {
	case a.Score != nil:
		// Heat counts here from the first sample, or one cool sample in between
		// would raise the score for the next two.
		score := *scoreOf(append(reasons, temperatureReasons(oks, warn, crit, 1)...), hasKey)
		a.Clear["score_low"] = score >= scoreLow
		a.Clear["score_critical"] = score >= scoreCritical
	case !ReportsKeyMetrics(known) && (m.SmartPassed != nil || m.PrefailBelowThreshold != nil):
		// This drive only has a score while a cap applies, and none does.
		a.Clear["score_low"], a.Clear["score_critical"] = true, true
	}
	return a
}

// ReportsKeyMetrics reports whether m has a key metric of any protocol.
func ReportsKeyMetrics(m model.Metrics) bool {
	nvme, _ := keyMetrics("NVMe", m)
	ata, _ := keyMetrics("ATA", m)
	return nvme || ata
}

// lastKnown holds the newest known value of each metric that the rules for a
// single sample use.
func lastKnown(oks []model.Snapshot) model.Metrics {
	var k model.Metrics
	for _, s := range slices.Backward(oks) {
		m := s.Metrics
		k.TempWarnC = cmp.Or(k.TempWarnC, m.TempWarnC)
		k.TempCritC = cmp.Or(k.TempCritC, m.TempCritC)
		k.PercentageUsed = cmp.Or(k.PercentageUsed, m.PercentageUsed)
		k.AvailableSparePct = cmp.Or(k.AvailableSparePct, m.AvailableSparePct)
		k.SpareThreshold = cmp.Or(k.SpareThreshold, m.SpareThreshold)
		k.MediaErrors = cmp.Or(k.MediaErrors, m.MediaErrors)
		k.ReallocatedSectors = cmp.Or(k.ReallocatedSectors, m.ReallocatedSectors)
		k.ReportedUncorrect = cmp.Or(k.ReportedUncorrect, m.ReportedUncorrect)
		k.PendingSectors = cmp.Or(k.PendingSectors, m.PendingSectors)
		k.OfflineUncorrectable = cmp.Or(k.OfflineUncorrectable, m.OfflineUncorrectable)
		k.CriticalWarning = cmp.Or(k.CriticalWarning, m.CriticalWarning)
		k.PrefailBelowThreshold = cmp.Or(k.PrefailBelowThreshold, m.PrefailBelowThreshold)
	}
	return k
}

// prefailNotSeenHealthy returns the IDs of the ATA prefail attributes that failed
// since the last clean sample: one that has all of them and none failing. A sample
// without IDs, such as one stored before those were kept, changes nothing.
func prefailNotSeenHealthy(oks []model.Snapshot) []int {
	var failed []int
	for _, s := range oks {
		m := s.Metrics
		for _, id := range m.PrefailFailingIDs {
			if !slices.Contains(failed, id) {
				failed = append(failed, id)
			}
		}
		if !slices.ContainsFunc(failed, func(id int) bool {
			return !slices.Contains(m.PrefailIDs, id) || slices.Contains(m.PrefailFailingIDs, id)
		}) {
			failed = nil
		}
	}
	return failed
}

// smartFailed reports whether the last known SMART status is a failure. On NVMe
// any warning bit fails it, so heat (0x02) or a failed power backup (0x10) alone,
// which have their own rules, do not count.
func smartFailed(p model.Protocol, oks []model.Snapshot) bool {
	for _, s := range slices.Backward(oks) {
		passed, w := s.Metrics.SmartPassed, s.Metrics.CriticalWarning
		if passed == nil {
			continue
		}
		explained := p == "NVMe" && w != nil && *w != 0 && *w&^0x12 == 0
		return !*passed && !explained
	}
	return false
}

// reportedRules says for each rule whether m has the metric it judges.
// Thresholds may come from an earlier sample.
func reportedRules(m, known model.Metrics) map[string]bool {
	spare := m.AvailableSparePct != nil && known.SpareThreshold != nil
	return map[string]bool{
		"smart_failed":              m.SmartPassed != nil,
		"nvme_reliability":          m.CriticalWarning != nil,
		"nvme_backup_failed":        m.CriticalWarning != nil,
		"nvme_temperature":          m.CriticalWarning != nil,
		"ata_prefail":               m.PrefailBelowThreshold != nil,
		"spare_below_threshold":     spare || m.CriticalWarning != nil,
		"spare_low":                 spare,
		"wear_used":                 m.PercentageUsed != nil,
		"media_errors":              m.MediaErrors != nil,
		"media_errors_rising":       m.MediaErrors != nil,
		"realloc":                   m.ReallocatedSectors != nil,
		"realloc_rising":            m.ReallocatedSectors != nil,
		"pending":                   m.PendingSectors != nil,
		"pending_rising":            m.PendingSectors != nil,
		"offline_uncorrectable":     m.OfflineUncorrectable != nil,
		"reported_uncorrect":        m.ReportedUncorrect != nil,
		"reported_uncorrect_rising": m.ReportedUncorrect != nil,
		"crc_rising":                m.CRCErrors != nil,
		"temp_warning":              m.TemperatureC != nil,
		"temp_critical":             m.TemperatureC != nil,
	}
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

// latestReasons applies the rules that need only one value each, caps first.
func latestReasons(m model.Metrics, failed bool) []Reason {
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

	if failed {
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

	if warning&0x02 != 0 {
		penalize("nvme_temperature", 20, 0,
			fmt.Sprintf("Peringatan kritis NVMe 0x%02X: drive sendiri melaporkan peringatan suhu", warning))
	}
	if p := m.PercentageUsed; p != nil {
		points := 0
		switch {
		case *p >= WornOutPct:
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
	case *score >= scoreLow:
		return "attention"
	case *score >= scoreCritical:
		return "elevated_risk"
	}
	return "critical"
}
