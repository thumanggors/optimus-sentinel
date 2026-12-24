package scoring

import (
	"slices"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/model"
)

// pt is one sample: its age in days and its metrics.
type pt struct {
	daysAgo int
	m       model.Metrics
}

// series builds an Input with one "ok" snapshot per pt, oldest first.
func series(pts ...pt) Input {
	in := nvme(model.Metrics{})
	in.History = nil
	for _, p := range pts {
		in.History = append(in.History, model.Snapshot{
			TakenAt: now.Add(-time.Duration(p.daysAgo) * 24 * time.Hour), Status: "ok", Metrics: p.m})
	}
	return in
}

func media(n uint64) model.Metrics { m := healthy(); m.MediaErrors = &n; return m }
func temp(c int) model.Metrics     { m := healthy(); m.TemperatureC = &c; return m }

func noMedia() model.Metrics { m := healthy(); m.MediaErrors = nil; return m }

func TestRisingAcrossPowerOffGap(t *testing.T) {
	got := Assess(series(pt{10, media(0)}, pt{0, media(1)}))
	eq(t, score(t, got), 60) // 10 + 30
}

func TestCounterDropResetsBaseline(t *testing.T) {
	got := Assess(series(pt{40, media(5)}, pt{1, media(0)}, pt{0, media(0)}))
	eq(t, score(t, got), 100)
	eq(t, got.Confidence, Confidence("low"))
}

func TestEveryMonotonicCounterCutsBaseline(t *testing.T) {
	counters := map[string]func(*model.Metrics) **uint64{
		"power on hours":     func(m *model.Metrics) **uint64 { return &m.PowerOnHours },
		"power cycles":       func(m *model.Metrics) **uint64 { return &m.PowerCycles },
		"bytes written":      func(m *model.Metrics) **uint64 { return &m.BytesWritten },
		"bytes read":         func(m *model.Metrics) **uint64 { return &m.BytesRead },
		"media errors":       func(m *model.Metrics) **uint64 { return &m.MediaErrors },
		"error log entries":  func(m *model.Metrics) **uint64 { return &m.ErrorLogEntries },
		"reallocated":        func(m *model.Metrics) **uint64 { return &m.ReallocatedSectors },
		"reported uncorrect": func(m *model.Metrics) **uint64 { return &m.ReportedUncorrect },
		"crc":                func(m *model.Metrics) **uint64 { return &m.CRCErrors },
	}
	for name, field := range counters {
		var high, gap, low model.Metrics
		*field(&high), *field(&low) = model.Ptr(uint64(9)), model.Ptr(uint64(2))
		// The nil reading in between must neither cut nor hide the drop.
		got := baseline(series(pt{3, high}, pt{2, gap}, pt{1, low}, pt{0, low}).History)
		if len(got) != 2 {
			t.Errorf("%s: baseline has %d samples, want 2", name, len(got))
		}
		got = baseline(series(pt{2, low}, pt{1, gap}, pt{0, high}).History)
		if len(got) != 3 {
			t.Errorf("%s rising: baseline has %d samples, want 3", name, len(got))
		}
	}
}

func TestPendingDropDoesNotReset(t *testing.T) {
	m := func(n uint64) model.Metrics {
		m := healthyATA()
		m.PendingSectors, m.OfflineUncorrectable = &n, &n
		return m
	}
	eq(t, len(baseline(series(pt{2, m(8)}, pt{1, m(0)}, pt{0, m(0)}).History)), 3)
}

func TestFirmwareChangeCutsBaseline(t *testing.T) {
	in := series(pt{40, media(0)}, pt{3, media(0)}, pt{2, media(0)}, pt{0, media(1)})
	for i, fw := range []string{"A", "", "A", "A"} {
		in.History[i].Firmware = fw
	}
	eq(t, len(baseline(in.History)), 4) // an empty firmware is not a change
	in.History[3].Firmware = "B"
	eq(t, len(baseline(in.History)), 1)
	in.History[1].Firmware, in.History[2].Firmware, in.History[3].Firmware = "", "B", "B"
	eq(t, len(baseline(in.History)), 2) // the change shows across the empty one
}

func TestBaselineKeepsOnlyOK(t *testing.T) {
	in := series(pt{2, media(0)}, pt{1, media(0)}, pt{0, media(0)})
	in.History[1].Status = "failed"
	eq(t, len(baseline(in.History)), 2)
}

func TestRisingRules(t *testing.T) {
	cases := []struct {
		rule   string
		window int
		field  func(*model.Metrics) **uint64
		points int
	}{
		{"media_errors_rising", 7, func(m *model.Metrics) **uint64 { return &m.MediaErrors }, 30},
		{"realloc_rising", 30, func(m *model.Metrics) **uint64 { return &m.ReallocatedSectors }, 20},
		{"pending_rising", 7, func(m *model.Metrics) **uint64 { return &m.PendingSectors }, 15},
		{"reported_uncorrect_rising", 30, func(m *model.Metrics) **uint64 { return &m.ReportedUncorrect }, 15},
		{"crc_rising", 7, func(m *model.Metrics) **uint64 { return &m.CRCErrors }, 5},
	}
	for _, c := range cases {
		at := func(n uint64) model.Metrics {
			m := healthy()
			*c.field(&m) = &n
			return m
		}
		find := func(in Input) *Reason {
			for _, r := range Assess(in).Reasons {
				if r.RuleID == c.rule {
					return &r
				}
			}
			return nil
		}
		r := find(series(pt{c.window, at(3)}, pt{0, at(12)}))
		if r == nil {
			t.Errorf("%s: did not fire", c.rule)
			continue
		}
		eq(t, r.Penalty, c.points)
		eq(t, r.Value, uint64(12))
		if !strings.Contains(r.Message, "dari 3 menjadi 12") ||
			strings.Contains(r.Message, "aman") || strings.ContainsRune(r.Message, '\u2014') {
			t.Errorf("%s: bad message %q", c.rule, r.Message)
		}
		if c.rule == "crc_rising" && !strings.Contains(r.Message, "kabel") {
			t.Errorf("%s: message %q lacks the cable hint", c.rule, r.Message)
		}
		// The rise happened before the reference sample.
		if find(series(pt{c.window + 5, at(3)}, pt{c.window, at(12)}, pt{0, at(12)})) != nil {
			t.Errorf("%s: fired for a rise outside the window", c.rule)
		}
		// One day inside the window: the older sample is the reference.
		if find(series(pt{c.window + 5, at(3)}, pt{c.window - 1, at(12)}, pt{0, at(12)})) == nil {
			t.Errorf("%s: missed a rise inside the window", c.rule)
		}
	}
}

func TestReferenceWithoutMetricUsesNextSample(t *testing.T) {
	got := Assess(series(pt{10, noMedia()}, pt{3, media(0)}, pt{0, media(1)}))
	eq(t, score(t, got), 60)
	got = Assess(series(pt{10, noMedia()}, pt{0, media(1)}))
	eq(t, score(t, got), 90)
}

func TestNilAtReferenceDoesNotHideRise(t *testing.T) {
	got := Assess(series(pt{10, media(0)}, pt{8, noMedia()}, pt{0, media(1)}))
	eq(t, score(t, got), 60)
	if !slices.Contains(ruleIDs(got), "media_errors_rising") {
		t.Errorf("rules = %v", ruleIDs(got))
	}
}

func TestStaleSeriesKeepsRisingPenalty(t *testing.T) {
	got := Assess(series(pt{70, media(0)}, pt{60, media(1)}))
	eq(t, score(t, got), 60)
	eq(t, got.Stale, true)
	eq(t, got.Confidence, Confidence("low"))
}

func TestNonPositiveDriveThresholdUsesDefault(t *testing.T) {
	for _, limit := range []int{0, -1} {
		m := temp(40)
		m.TempWarnC, m.TempCritC = &limit, &limit
		got := Assess(series(pt{0, m}, pt{0, m}, pt{0, m}))
		if len(got.Reasons) != 0 {
			t.Errorf("threshold %d at 40: rules = %v", limit, ruleIDs(got))
		}
		hot := temp(75)
		hot.TempWarnC, hot.TempCritC = &limit, &limit
		got = Assess(series(pt{0, hot}, pt{0, hot}, pt{0, hot}))
		if !slices.Equal(ruleIDs(got), []string{"temp_warning"}) ||
			!strings.Contains(got.Reasons[0].Message, "ambang default") {
			t.Errorf("threshold %d at 75: reasons = %v", limit, got.Reasons)
		}
	}
}

func TestTemperatureNeedsThreeSamples(t *testing.T) {
	eq(t, score(t, Assess(series(pt{0, temp(75)}, pt{0, temp(75)}))), 100)
	eq(t, score(t, Assess(series(pt{0, temp(75)}, pt{0, temp(75)}, pt{0, temp(75)}))), 90)
}

func TestTemperatureThresholds(t *testing.T) {
	drive := func(c int, warn, crit *int) model.Metrics {
		m := temp(c)
		m.TempWarnC, m.TempCritC = warn, crit
		return m
	}
	p := model.Ptr[int]
	cases := []struct {
		name      string
		kind      model.Kind
		m         model.Metrics
		rule      string
		isDefault bool
	}{
		{"ssd at warning", "SSD", temp(70), "", false},
		{"ssd at critical", "SSD", temp(80), "temp_warning", true},
		{"ssd critical", "SSD", temp(81), "temp_critical", true},
		{"hdd at warning", "HDD", temp(50), "", false},
		{"hdd warning", "HDD", temp(51), "temp_warning", true},
		{"hdd critical", "HDD", temp(61), "temp_critical", true},
		{"unknown kind", "unknown", temp(61), "", false},
		{"drive warning", "SSD", drive(66, p(65), nil), "temp_warning", false},
		{"drive critical", "SSD", drive(76, nil, p(75)), "temp_critical", false},
		{"drive above default", "SSD", drive(81, p(85), p(90)), "", false},
		{"default critical with drive warning", "SSD", drive(81, p(65), nil), "temp_critical", true},
	}
	for _, c := range cases {
		in := series(pt{0, c.m}, pt{0, c.m}, pt{0, c.m})
		in.Device.Kind = c.kind
		got := Assess(in)
		var want []string
		points := 0
		switch c.rule {
		case "temp_warning":
			want, points = []string{c.rule}, 10
		case "temp_critical":
			want, points = []string{c.rule}, 25
		}
		if !slices.Equal(ruleIDs(got), want) {
			t.Errorf("%s: rules = %v, want %v", c.name, ruleIDs(got), want)
			continue
		}
		if want == nil {
			continue
		}
		r := got.Reasons[0]
		eq(t, r.Penalty, points)
		eq(t, r.Value, uint64(*c.m.TemperatureC))
		if strings.Contains(r.Message, "ambang default") != c.isDefault {
			t.Errorf("%s: message %q", c.name, r.Message)
		}
	}
}

func TestTemperatureNeedsEveryReading(t *testing.T) {
	eq(t, score(t, Assess(series(pt{0, temp(75)}, pt{0, healthy()}, pt{0, temp(75)}))), 100)
	eq(t, score(t, Assess(series(pt{0, temp(75)}, pt{0, temp(70)}, pt{0, temp(75)}))), 100)
}

func TestConfidenceAndStale(t *testing.T) {
	eq(t, Assess(series(pt{30, healthy()}, pt{0, healthy()})).Confidence, Confidence("high"))
	eq(t, Assess(series(pt{29, healthy()}, pt{0, healthy()})).Confidence, Confidence("medium"))
	eq(t, Assess(series(pt{7, healthy()}, pt{0, healthy()})).Confidence, Confidence("medium"))
	eq(t, Assess(series(pt{6, healthy()}, pt{0, healthy()})).Confidence, Confidence("low"))
	old := Assess(series(pt{32, healthy()}, pt{2, healthy()}))
	eq(t, old.Stale, true)
	eq(t, old.Confidence, Confidence("low"))
	eq(t, Assess(series(pt{1, healthy()})).Stale, false) // exactly 24 hours
}

func TestMissingKeyMetricOrWeakIdentityLowersConfidence(t *testing.T) {
	in := series(pt{30, healthy()}, pt{0, noMedia()})
	eq(t, Assess(in).Confidence, Confidence("low"))

	in = series(pt{30, healthy()}, pt{0, healthy()})
	in.Device.WeakIdentity = true
	eq(t, Assess(in).Confidence, Confidence("low"))

	in = series(pt{30, healthyATA()}, pt{0, healthyATA()})
	in.Device.Protocol = "ATA"
	eq(t, Assess(in).Confidence, Confidence("high"))
}

// Samples come in the order they were stored. Those taken while the clock was
// wrong must neither hide a rise nor invent one.
func TestRisingWithAWrongClock(t *testing.T) {
	const future, past = -5 * 365, 20 * 365
	for name, c := range map[string]struct {
		in   Input
		want bool
	}{
		"future, rise in window":     {series(pt{20, media(0)}, pt{0, media(0)}, pt{future, media(1)}, pt{0, media(1)}), true},
		"future, rise before window": {series(pt{20, media(0)}, pt{19, media(0)}, pt{future, media(1)}, pt{9, media(1)}, pt{0, media(1)}), false},
		"past, rise in window":       {series(pt{20, media(0)}, pt{2, media(0)}, pt{past, media(1)}, pt{0, media(1)}), true},
		"past, rise before window":   {series(pt{20, media(0)}, pt{past, media(1)}, pt{9, media(1)}, pt{0, media(1)}), false},
		"latest in the past":         {series(pt{20, media(0)}, pt{2, media(1)}, pt{past, media(1)}), true},
	} {
		if got := slices.Contains(ruleIDs(Assess(c.in)), "media_errors_rising"); got != c.want {
			t.Errorf("%s: rising %v, want %v", name, got, c.want)
		}
	}
}

func TestSampleFromTheFutureIsNotFresh(t *testing.T) {
	eq(t, Assess(series(pt{-2, healthy()})).Stale, true)
	eq(t, Assess(series(pt{-1, healthy()})).Stale, false)
	eq(t, Assess(series(pt{-400, healthy()}, pt{8, healthy()}, pt{0, healthy()})).Confidence, Confidence("medium"))
}
