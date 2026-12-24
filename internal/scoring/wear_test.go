package scoring

import (
	"math"
	"strings"
	"testing"

	"optimus-sentinel/internal/model"
)

func used(p int) model.Metrics       { m := healthy(); m.PercentageUsed = &p; return m }
func written(b uint64) model.Metrics { m := healthy(); m.BytesWritten = &b; return m }

func rated(tbw uint64, pts ...pt) Input {
	in := series(pts...)
	in.Device.RatingTBWBytes = &tbw
	return in
}

// unavailable asserts that no estimate is given and that Reason contains want.
func unavailable(t *testing.T, in Input, want string) {
	t.Helper()
	w := Assess(in).Wear
	if w.Available || w.MinDays != 0 || w.MaxDays != 0 || w.Method != "" || w.OverFiveYears {
		t.Errorf("expected no estimate, got %+v", w)
	}
	if w.Reason == "" || !strings.Contains(w.Reason, want) {
		t.Errorf("reason %q does not contain %q", w.Reason, want)
	}
}

func TestWearFromPercentageUsed(t *testing.T) {
	in := series(pt{40, used(10)}, pt{20, used(11)}, pt{0, used(12)})
	w := Assess(in).Wear
	eq(t, w.Available, true)
	eq(t, w.Method, "percentage_used")
	eq(t, w.MinDays, 1408)
	eq(t, w.MaxDays, 2346)
	eq(t, w.OverFiveYears, false)
}

// Step points at days 0, 10, 40 with values 11, 12, 13 give pairwise slopes
// 1/30, 1/20 and 1/10. The median is 0.05. The lower quartile is within 25
// percent of it and is widened to 0.0375; the upper quartile 0.075 is kept.
func TestWearUsesQuartiles(t *testing.T) {
	w := Assess(series(pt{50, used(10)}, pt{40, used(11)}, pt{30, used(12)}, pt{0, used(13)})).Wear
	eq(t, w.MinDays, 1160)
	eq(t, w.MaxDays, 2320)
}

func TestWearIgnoresRepeatsAndGaps(t *testing.T) {
	none := healthy()
	none.PercentageUsed = nil
	in := series(pt{60, none}, pt{40, used(10)}, pt{20, used(11)}, pt{10, used(11)},
		pt{0, used(12)}, pt{0, none})
	w := Assess(in).Wear
	eq(t, w.MinDays, 1408)
	eq(t, w.MaxDays, 2346)
}

func TestWearFromTBW(t *testing.T) {
	in := series(pt{30, written(297e12)}, pt{0, written(300e12)})
	in.Device.RatingTBWBytes = model.Ptr(uint64(600e12))
	w := Assess(in).Wear
	eq(t, w.Method, "tbw")
	eq(t, w.MinDays, 2400)
	eq(t, w.MaxDays, 4000)
	eq(t, w.OverFiveYears, true)
}

func TestWearIsCapped(t *testing.T) {
	w := Assess(rated(math.MaxUint64, pt{30, written(0)}, pt{0, written(1)})).Wear
	eq(t, w.Available, true)
	eq(t, w.MinDays, 36500)
	eq(t, w.MaxDays, 36500)
}

func TestWearUnavailable(t *testing.T) {
	short := Assess(series(pt{5, used(10)}, pt{0, used(12)})).Wear
	eq(t, short.Available, false)
	eq(t, short.Reason != "", true)
	hdd := series(pt{40, used(10)}, pt{20, used(11)}, pt{0, used(12)})
	hdd.Device.Kind = "HDD"
	eq(t, Assess(hdd).Wear.Available, false)
}

func TestWearUnavailableReasons(t *testing.T) {
	steps := []pt{{40, used(10)}, {20, used(11)}, {0, used(12)}}
	hdd := series(steps...)
	hdd.Device.Kind = "HDD"
	unknown := series(steps...)
	unknown.Device.Kind = "unknown"
	failed := series(steps...)
	for i := range failed.History {
		failed.History[i].Status = "failed"
	}
	none := healthy()
	none.PercentageUsed = nil

	for name, c := range map[string]struct {
		in   Input
		want string
	}{
		"hdd":          {hdd, "HDD"},
		"unknown kind": {unknown, "tidak diketahui"},
		"no history":   {failed, "riwayat"},
		"no metric":    {series(pt{40, none}, pt{0, none}), "tidak tersedia"},
		"short span":   {series(pt{29, used(10)}, pt{20, used(11)}, pt{0, used(12)}), "30 hari"},
		"small rise":   {series(pt{40, used(10)}, pt{0, used(11)}), "2 poin"},
		"one step":     {series(pt{40, used(10)}, pt{0, used(12)}), "perubahan"},
		"used up": {rated(600e12, pt{40, used(98)}, pt{20, used(99)},
			pt{0, used(100)}), "100%"},
		"rating reached": {rated(300e12, pt{30, written(297e12)}, pt{0, written(300e12)}), "TBW"},
		"no writes":      {rated(600e12, pt{30, written(300e12)}, pt{0, written(300e12)}), "tidak bertambah"},
		"short tbw span": {rated(600e12, pt{29, written(297e12)}, pt{0, written(300e12)}), "30 hari"},
	} {
		t.Run(name, func(t *testing.T) { unavailable(t, c.in, c.want) })
	}
}

func noUsed() model.Metrics { m := healthy(); m.PercentageUsed = nil; return m }

// A newest sample without percentage_used must not hide that the last known
// value already reached 100.
func TestWearUsedUpBeforeTrailingNil(t *testing.T) {
	pts := []pt{{60, used(104)}, {40, used(105)}, {20, used(110)}, {0, noUsed()}}
	unavailable(t, series(pts...), "100%")

	for i := range pts {
		pts[i].m.BytesWritten = model.Ptr(uint64(297e12 + float64(i)*1e12))
	}
	unavailable(t, rated(600e12, pts...), "100%")
}

func TestWearWhenPercentageUsedDrops(t *testing.T) {
	pts := []pt{{60, used(10)}, {40, used(11)}, {20, used(20)}, {0, used(13)}}
	unavailable(t, series(pts...), "turun")
	unavailable(t, series(append(pts, pt{0, noUsed()})...), "turun")

	pts[0].m.BytesWritten = model.Ptr(uint64(297e12))
	pts[3].m.BytesWritten = model.Ptr(uint64(300e12))
	w := Assess(rated(600e12, pts...)).Wear
	eq(t, w.Method, "tbw")
	eq(t, w.MinDays, 4800)
	eq(t, w.MaxDays, 8000)
}

func TestWholeDaysNeverNegative(t *testing.T) {
	eq(t, wholeDays(-32.5), 0)
}

func TestWearIgnoresWrongClock(t *testing.T) {
	for _, wrong := range []int{-5 * 365, 20 * 365} {
		w := Assess(series(pt{40, used(10)}, pt{20, used(11)}, pt{wrong, used(12)}, pt{0, used(12)})).Wear
		eq(t, w.MinDays, 1408)
		eq(t, w.MaxDays, 2346)
		at := func(b uint64) model.Metrics { m := written(b); m.PercentageUsed = nil; return m }
		w = Assess(rated(600e12, pt{wrong, at(296e12)}, pt{30, at(297e12)}, pt{0, at(300e12)})).Wear
		if wrong < 0 {
			eq(t, w.MinDays, 2400)
			eq(t, w.MaxDays, 4000)
		}
	}
}
