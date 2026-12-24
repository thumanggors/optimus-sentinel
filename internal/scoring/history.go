package scoring

import (
	"fmt"
	"time"

	"optimus-sentinel/internal/model"
)

const day = 24 * time.Hour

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

// trendReasons applies the rules that compare the latest sample with older ones.
// base is the result of baseline.
func trendReasons(base []model.Snapshot, now time.Time) []Reason {
	if len(base) == 0 {
		return nil
	}
	latest := base[len(base)-1].Metrics

	var out []Reason
	rising := func(rule string, days, points int, field func(model.Metrics) *uint64, label, hint string) {
		n := field(latest)
		if n == nil {
			return
		}
		ref := reference(base, now.Add(-time.Duration(days)*day))
		for _, s := range base[ref:] {
			old := field(s.Metrics)
			if old == nil {
				continue
			}
			if *n > *old {
				out = append(out, penalty(rule, points, *n, fmt.Sprintf("%s naik dari %d menjadi %d sejak %s%s",
					label, *old, *n, s.TakenAt.Format("2006-01-02"), hint)))
			}
			return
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

// reference is the index of the last sample taken at or before t, or of the
// oldest sample when there is none.
func reference(base []model.Snapshot, t time.Time) int {
	ref := 0
	for i, s := range base {
		if !s.TakenAt.After(t) {
			ref = i
		}
	}
	return ref
}

// temperatureReasons fires when the last three samples are all above a
// threshold. The critical rule replaces the warning rule.
func temperatureReasons(kind model.Kind, base []model.Snapshot) []Reason {
	const samples = 3
	if len(base) < samples {
		return nil
	}
	recent := base[len(base)-samples:]
	latest := recent[samples-1].Metrics

	warn, crit := 70, 80
	if kind == "HDD" {
		warn, crit = 50, 60
	}
	levels := []struct {
		rule, label   string
		drive         *int
		limit, points int
	}{
		{"temp_critical", "kritis", latest.TempCritC, crit, 25},
		{"temp_warning", "peringatan", latest.TempWarnC, warn, 10},
	}
	for _, l := range levels {
		source := "ambang default"
		if l.drive != nil {
			l.limit, source = *l.drive, "ambang drive"
		}
		if !allAbove(recent, l.limit) {
			continue
		}
		t := *latest.TemperatureC
		return []Reason{penalty(l.rule, l.points, uint64(max(0, t)),
			fmt.Sprintf("Suhu %d°C di atas batas %s (%s %d°C) pada %d pembacaan terakhir",
				t, l.label, source, l.limit, samples))}
	}
	return nil
}

func allAbove(samples []model.Snapshot, limit int) bool {
	for _, s := range samples {
		if t := s.Metrics.TemperatureC; t == nil || *t <= limit {
			return false
		}
	}
	return true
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
	switch span := latest.TakenAt.Sub(base[0].TakenAt); {
	case span >= 30*day:
		return "high"
	case span >= 7*day:
		return "medium"
	}
	return "low"
}
