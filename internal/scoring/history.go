package scoring

import (
	"fmt"
	"slices"
	"time"

	"optimus-sentinel/internal/model"
)

const (
	day = 24 * time.Hour
	// How many samples in a row must be too hot before it counts.
	temperatureSamples = 3
)

// monotonicCounters only grow on a working drive, so a drop means the history
// no longer describes the same drive state. PendingSectors and
// OfflineUncorrectable may fall legitimately and are not listed.
var monotonicCounters = []func(model.Metrics) *uint64{
	func(m model.Metrics) *uint64 { return m.PowerOnHours },
	func(m model.Metrics) *uint64 { return m.PowerCycles },
	func(m model.Metrics) *uint64 { return m.BytesWritten },
	func(m model.Metrics) *uint64 { return m.BytesRead },
	func(m model.Metrics) *uint64 { return m.MediaErrors },
	func(m model.Metrics) *uint64 { return m.ErrorLogEntries },
	func(m model.Metrics) *uint64 { return m.ReallocatedSectors },
	func(m model.Metrics) *uint64 { return m.ReportedUncorrect },
	func(m model.Metrics) *uint64 { return m.CRCErrors },
}

// okSamples returns the successful reads in h.
func okSamples(h []model.Snapshot) []model.Snapshot {
	var out []model.Snapshot
	for _, s := range h {
		if s.Status == "ok" {
			out = append(out, s)
		}
	}
	return out
}

// plausiblyTimed leaves out the samples whose time does not fit their place in
// h: later than the newest sample, or earlier than one before them. The clock
// was wrong when they were taken.
func plausiblyTimed(h []model.Snapshot) []model.Snapshot {
	var out []model.Snapshot
	for _, s := range h {
		if s.TakenAt.After(h[len(h)-1].TakenAt) || len(out) > 0 && s.TakenAt.Before(out[len(out)-1].TakenAt) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// baseline returns the "ok" snapshots that can be compared with the latest one:
// those since the last firmware change or counter drop.
func baseline(h []model.Snapshot) []model.Snapshot {
	var out []model.Snapshot
	var firmware string
	last := make([]*uint64, len(monotonicCounters))
	for _, s := range h {
		if s.Status != "ok" {
			continue
		}
		cut := s.Firmware != "" && firmware != "" && s.Firmware != firmware
		for i, counter := range monotonicCounters {
			if n := counter(s.Metrics); n != nil && last[i] != nil && *n < *last[i] {
				cut = true
			}
		}
		if cut {
			out = nil
			clear(last)
		}
		if s.Firmware != "" {
			firmware = s.Firmware
		}
		for i, counter := range monotonicCounters {
			if n := counter(s.Metrics); n != nil {
				last[i] = n
			}
		}
		out = append(out, s)
	}
	return out
}

// trendReasons applies the rules that compare the newest sample having a counter
// with older ones. Windows end at that sample, not at the present, so a drive
// that stops responding or reporting the counter keeps its penalties. base is the
// result of baseline for oks.
func trendReasons(oks, base []model.Snapshot) []Reason {
	var out []Reason
	rising := func(rule string, days, points int, field func(model.Metrics) *uint64, label, hint string) {
		end := len(oks) - 1
		for end >= 0 && field(oks[end].Metrics) == nil {
			end--
		}
		if end < 0 {
			return
		}
		comparable := base
		if end < len(oks)-1 {
			comparable = baseline(oks[:end+1])
		}
		n := field(oks[end].Metrics)
		ref := reference(comparable, time.Duration(days)*day, field)
		if old := field(ref.Metrics); *n > *old {
			out = append(out, penalty(rule, points, *n, fmt.Sprintf("%s naik dari %d menjadi %d sejak %s%s",
				label, *old, *n, ref.TakenAt.Format("2006-01-02"), hint)))
		}
	}
	rising("media_errors_rising", 7, 30,
		func(m model.Metrics) *uint64 { return m.MediaErrors }, "Kesalahan media", "")
	rising("realloc_rising", 30, 20,
		func(m model.Metrics) *uint64 { return m.ReallocatedSectors }, "Sektor yang direalokasi", "")
	rising("pending_rising", 7, 15,
		func(m model.Metrics) *uint64 { return m.PendingSectors }, "Sektor pending", "")
	rising("reported_uncorrect_rising", 30, 15,
		func(m model.Metrics) *uint64 { return m.ReportedUncorrect }, "Kesalahan tak terkoreksi yang dilaporkan", "")
	rising("crc_rising", 7, 5,
		func(m model.Metrics) *uint64 { return m.CRCErrors }, "Kesalahan CRC", ", periksa kabel atau koneksi")
	return out
}

// reference is the last sample that has the metric and was taken at least window
// before the newest one, or else the oldest sample that has it. At least one
// sample must have it. A sample later than the newest one or earlier than those
// before it had a wrong clock, and gets the time of its predecessor.
func reference(base []model.Snapshot, window time.Duration, field func(model.Metrics) *uint64) model.Snapshot {
	newest := base[len(base)-1].TakenAt
	var ref model.Snapshot
	var at time.Time // zero = not known yet
	found := false
	for _, s := range base {
		if s.TakenAt.After(at) && !s.TakenAt.After(newest) {
			at = s.TakenAt
		}
		old := !at.IsZero() && !at.After(newest.Add(-window))
		if field(s.Metrics) != nil && (!found || old) {
			ref, found = s, true
		}
	}
	return ref
}

// TemperatureLimit is the highest temperature that is still fine. It is a default
// when the drive reports none.
type TemperatureLimit struct {
	C       int
	Default bool
}

// TemperatureLimits returns the limits that the rules use. warn and crit are those
// that the drive reported last, or nil.
func TemperatureLimits(kind model.Kind, warn, crit *int) (warning, critical TemperatureLimit) {
	pick := func(drive *int, fallback int) TemperatureLimit {
		if drive != nil && *drive > 0 {
			return TemperatureLimit{C: *drive}
		}
		return TemperatureLimit{C: fallback, Default: true}
	}
	if kind == "HDD" {
		return pick(warn, 50), pick(crit, 60)
	}
	return pick(warn, 70), pick(crit, 80)
}

// temperatureReasons fires when the last n samples with a temperature are all
// above a limit. The critical rule replaces the warning rule.
func temperatureReasons(oks []model.Snapshot, warn, crit TemperatureLimit, n int) []Reason {
	var recent []int // newest first
	for _, s := range slices.Backward(oks) {
		if t := s.Metrics.TemperatureC; t != nil {
			recent = append(recent, *t)
		}
		if len(recent) == n {
			break
		}
	}
	if len(recent) < n {
		return nil
	}
	fire := func(rule, label string, points int, l TemperatureLimit) []Reason {
		source := "ambang drive"
		if l.Default {
			source = "ambang default"
		}
		return []Reason{penalty(rule, points, uint64(max(0, recent[0])),
			fmt.Sprintf("Suhu %d°C di atas batas %s (%s %d°C) pada %d pembacaan terakhir",
				recent[0], label, source, l.C, n))}
	}
	switch coolest := slices.Min(recent); {
	case coolest > crit.C:
		return fire("temp_critical", "kritis", 25, crit)
	case coolest > warn.C:
		return fire("temp_warning", "peringatan", 10, warn)
	}
	return nil
}

// confidenceFor grades how much the history supports the assessment.
func confidenceFor(d model.Device, base []model.Snapshot, stale bool) Confidence {
	if len(base) == 0 || stale || d.WeakIdentity {
		return "low"
	}
	latest := base[len(base)-1]
	if _, all := keyMetrics(d.Protocol, latest.Metrics); !all {
		return "low"
	}
	switch span := latest.TakenAt.Sub(plausiblyTimed(base)[0].TakenAt); {
	case span >= 30*day:
		return "high"
	case span >= 7*day:
		return "medium"
	}
	return "low"
}
