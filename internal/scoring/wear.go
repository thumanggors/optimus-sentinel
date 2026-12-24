package scoring

import (
	"math"
	"slices"
	"time"

	"optimus-sentinel/internal/model"
)

const (
	wearMinSpan = 30 * day
	wearMinRise = 2
	// wearSpread is the least relative uncertainty of a wear rate.
	wearSpread        = 0.25
	wearMaxDays       = 36500
	wearFiveYearsDays = 1826
)

// WearEstimate is the estimated remaining SSD wear life in days. When Available
// is false, Reason says why and the other fields are zero.
type WearEstimate struct {
	Available, OverFiveYears bool
	MinDays, MaxDays         int
	Method, Reason           string // Method: "percentage_used" or "tbw"
}

// estimateWear projects the vendor wear counter, or else the bytes written
// against the TBW rating. h is the result of baseline.
func estimateWear(d model.Device, h []model.Snapshot) WearEstimate {
	switch {
	case d.Kind == "HDD":
		return noWear("Perkiraan keausan tidak berlaku untuk HDD")
	case d.Kind != "SSD":
		return noWear("Jenis drive tidak diketahui")
	case len(h) == 0:
		return noWear("Belum ada riwayat pembacaan yang berhasil")
	}
	if p := lastPercentageUsed(h); p != nil && *p >= WornOutPct {
		return noWear("Perkiraan keausan dari vendor sudah mencapai 100%")
	}
	h = plausiblyTimed(h)
	byUsed := wearFromPercentageUsed(h)
	if byUsed.Available {
		return byUsed
	}
	if byTBW, ok := wearFromTBW(d.RatingTBWBytes, h); ok {
		return byTBW
	}
	return byUsed
}

// lastPercentageUsed is the newest known value, or nil when no sample has one.
func lastPercentageUsed(h []model.Snapshot) *int {
	for _, s := range slices.Backward(h) {
		if p := s.Metrics.PercentageUsed; p != nil {
			return p
		}
	}
	return nil
}

// wearPoint is the first observation of a percentage_used value.
type wearPoint struct {
	at   time.Time
	used int
}

// wearFromPercentageUsed takes the Theil-Sen slope between the moments the
// counter first reached each higher value. The first sample is not such a
// moment: the drive may have held that value for a long time already.
func wearFromPercentageUsed(h []model.Snapshot) WearEstimate {
	var first, last wearPoint
	var steps []wearPoint
	highest, seen := 0, false
	for _, s := range h {
		p := s.Metrics.PercentageUsed
		if p == nil {
			continue
		}
		last = wearPoint{s.TakenAt, *p}
		switch {
		case !seen:
			first, highest, seen = last, *p, true
		case *p > highest:
			highest = *p
			steps = append(steps, last)
		}
	}
	switch {
	case !seen:
		return noWear("Data keausan dari vendor tidak tersedia")
	case last.used < highest:
		return noWear("Nilai keausan dari vendor turun dari nilai sebelumnya, laju tidak dapat dihitung")
	case last.at.Sub(first.at) < wearMinSpan:
		return noWear("Riwayat keausan belum mencakup 30 hari")
	case last.used-first.used < wearMinRise:
		return noWear("Keausan belum naik minimal 2 poin")
	}

	var slopes []float64 // points of percentage_used per day
	for i, a := range steps {
		for _, b := range steps[i+1:] {
			if days := daysBetween(a.at, b.at); days > 0 {
				slopes = append(slopes, float64(b.used-a.used)/days)
			}
		}
	}
	if len(slopes) == 0 {
		return noWear("Belum cukup perubahan nilai keausan untuk menghitung laju")
	}
	slices.Sort(slopes)
	median := quantile(slopes, 0.5)
	// The vendor value is a whole number, so the quartiles can be too narrow.
	slowest := min(quantile(slopes, 0.25), median*(1-wearSpread))
	fastest := max(quantile(slopes, 0.75), median*(1+wearSpread))
	return wearRange("percentage_used", float64(100-last.used), slowest, fastest)
}

// wearFromTBW projects the average write rate over the history. ok is false
// when there is no rating or no written byte count, so nothing can be said.
func wearFromTBW(rating *uint64, h []model.Snapshot) (w WearEstimate, ok bool) {
	var first, last model.Snapshot
	for _, s := range h {
		if s.Metrics.BytesWritten == nil {
			continue
		}
		if first.Metrics.BytesWritten == nil {
			first = s
		}
		last = s
	}
	if rating == nil || *rating == 0 || first.Metrics.BytesWritten == nil {
		return WearEstimate{}, false
	}
	from, to := *first.Metrics.BytesWritten, *last.Metrics.BytesWritten
	switch {
	case to >= *rating:
		return noWear("Data yang ditulis sudah mencapai rating TBW"), true
	case last.TakenAt.Sub(first.TakenAt) < wearMinSpan:
		return noWear("Riwayat penulisan belum mencakup 30 hari"), true
	case to <= from:
		return noWear("Jumlah data yang ditulis tidak bertambah, laju tidak dapat dihitung"), true
	}
	rate := float64(to-from) / daysBetween(first.TakenAt, last.TakenAt)
	return wearRange("tbw", float64(*rating-to), rate*(1-wearSpread), rate*(1+wearSpread)), true
}

func noWear(reason string) WearEstimate { return WearEstimate{Reason: reason} }

// wearRange is the time to use up remaining at rates between slowest and
// fastest per day.
func wearRange(method string, remaining, slowest, fastest float64) WearEstimate {
	w := WearEstimate{Available: true, Method: method,
		MinDays: wholeDays(remaining / fastest), MaxDays: wholeDays(remaining / slowest)}
	w.OverFiveYears = w.MinDays > wearFiveYearsDays
	return w
}

// wholeDays rounds down and keeps the result between 0 and wearMaxDays; a tiny
// rate would otherwise push it past the range of int.
func wholeDays(days float64) int {
	if !(days < wearMaxDays) { // also catches infinity and NaN
		return wearMaxDays
	}
	// The margin keeps rounding error from losing a whole day.
	return max(0, int(math.Floor(days+1e-6)))
}

func daysBetween(from, to time.Time) float64 {
	return to.Sub(from).Hours() / 24
}

// quantile interpolates linearly in a sorted, non-empty slice.
func quantile(sorted []float64, q float64) float64 {
	pos := q * float64(len(sorted)-1)
	i := int(pos)
	if i == len(sorted)-1 {
		return sorted[i]
	}
	return sorted[i] + (pos-float64(i))*(sorted[i+1]-sorted[i])
}
