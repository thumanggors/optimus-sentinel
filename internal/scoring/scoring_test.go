package scoring

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/model"
)

var now = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func nvme(m model.Metrics) Input {
	return Input{Device: model.Device{Protocol: "NVMe", Kind: "SSD"}, Now: now,
		History: []model.Snapshot{{TakenAt: now, Status: "ok", Metrics: m}}}
}

func ata(m model.Metrics) Input {
	in := nvme(m)
	in.Device = model.Device{Protocol: "ATA", Kind: "HDD"}
	return in
}

func healthy() model.Metrics {
	p := model.Ptr[int]
	return model.Metrics{PercentageUsed: p(3), AvailableSparePct: p(100), SpareThreshold: p(10),
		MediaErrors: model.Ptr(uint64(0)), CriticalWarning: model.Ptr(uint8(0)), SmartPassed: model.Ptr(true)}
}

func healthyATA() model.Metrics {
	z := model.Ptr[uint64]
	return model.Metrics{ReallocatedSectors: z(0), PendingSectors: z(0), OfflineUncorrectable: z(0),
		ReportedUncorrect: z(0), SmartPassed: model.Ptr(true), PrefailBelowThreshold: model.Ptr(false)}
}

func ruleIDs(a Assessment) []string {
	var ids []string
	for _, r := range a.Reasons {
		ids = append(ids, r.RuleID)
	}
	return ids
}

func score(t *testing.T, a Assessment) int {
	t.Helper()
	if a.Score == nil {
		t.Fatal("score is nil")
	}
	return *a.Score
}

func TestAssessRules(t *testing.T) {
	cases := []struct {
		name string
		edit func(*model.Metrics)
		want int
	}{
		{"healthy", func(m *model.Metrics) {}, 100},
		{"smart failed", func(m *model.Metrics) { m.SmartPassed = model.Ptr(false) }, 10},
		{"reliability", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x04)) }, 15},
		{"read only", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x08)) }, 15},
		{"backup failed", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x10)) }, 40},
		{"spare bit", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x01)) }, 25},
		{"temperature bit", func(m *model.Metrics) { m.CriticalWarning = model.Ptr(uint8(0x02)) }, 80},
		{"used 79", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(79) }, 100},
		{"used 80", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(80) }, 100},
		{"used 90", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(90) }, 87},
		{"used 99", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(99) }, 75},
		{"used 100", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(100) }, 65},
		{"used 255", func(m *model.Metrics) { m.PercentageUsed = model.Ptr(255) }, 65},
		{"spare margin 11", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(21) }, 100},
		{"spare low", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(20) }, 80},
		{"spare at threshold", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(10) }, 80},
		{"spare below", func(m *model.Metrics) { m.AvailableSparePct = model.Ptr(9) }, 25},
		{"spare without threshold", func(m *model.Metrics) {
			m.AvailableSparePct, m.SpareThreshold = model.Ptr(1), nil
		}, 100},
		{"media errors", func(m *model.Metrics) { m.MediaErrors = model.Ptr(uint64(2)) }, 90},
		{"lowest cap wins", func(m *model.Metrics) {
			m.SmartPassed, m.CriticalWarning = model.Ptr(false), model.Ptr(uint8(0x18))
		}, 10},
		{"penalties below cap", func(m *model.Metrics) {
			m.CriticalWarning, m.PercentageUsed = model.Ptr(uint8(0x10)), model.Ptr(100)
			m.AvailableSparePct, m.MediaErrors = model.Ptr(20), model.Ptr(uint64(1))
		}, 35},
	}
	for _, c := range cases {
		m := healthy()
		c.edit(&m)
		got := Assess(nvme(m))
		if got.Score == nil || *got.Score != c.want {
			t.Errorf("%s: score = %v, want %d (%v)", c.name, got.Score, c.want, ruleIDs(got))
		}
	}
}

func TestATARules(t *testing.T) {
	n := model.Ptr[uint64]
	cases := []struct {
		rule  string
		edit  func(*model.Metrics)
		want  int
		value uint64
	}{
		{"ata_prefail", func(m *model.Metrics) { m.PrefailBelowThreshold = model.Ptr(true) }, 20, 0},
		{"realloc", func(m *model.Metrics) { m.ReallocatedSectors = n(7) }, 90, 7},
		{"pending", func(m *model.Metrics) { m.PendingSectors = n(8) }, 80, 8},
		{"offline_uncorrectable", func(m *model.Metrics) { m.OfflineUncorrectable = n(3) }, 80, 3},
		{"reported_uncorrect", func(m *model.Metrics) { m.ReportedUncorrect = n(4) }, 90, 4},
	}
	for _, c := range cases {
		m := healthyATA()
		c.edit(&m)
		got := Assess(ata(m))
		eq(t, score(t, got), c.want)
		if !slices.Equal(ruleIDs(got), []string{c.rule}) {
			t.Errorf("rules = %v, want %s", ruleIDs(got), c.rule)
			continue
		}
		r := got.Reasons[0]
		eq(t, r.Value, c.value)
		if c.value != 0 && !strings.Contains(r.Message, strconv.FormatUint(c.value, 10)) {
			t.Errorf("%s: message %q lacks %d", c.rule, r.Message, c.value)
		}
	}
}

func TestScoreNeverBelowZero(t *testing.T) {
	n := model.Ptr(uint64(1))
	got := Assess(ata(model.Metrics{ReallocatedSectors: n, PendingSectors: n, OfflineUncorrectable: n,
		ReportedUncorrect: n, MediaErrors: n, PercentageUsed: model.Ptr(100),
		AvailableSparePct: model.Ptr(20), SpareThreshold: model.Ptr(10)}))
	eq(t, score(t, got), 0)
	eq(t, got.Status, Status("critical"))
}

func TestStatusBands(t *testing.T) {
	for s, want := range map[int]Status{100: "no_issues", 85: "no_issues", 84: "attention", 65: "attention",
		64: "elevated_risk", 40: "elevated_risk", 39: "critical", 0: "critical"} {
		eq(t, statusFor(&s), want)
	}
	eq(t, statusFor(nil), Status("unknown"))
}

func TestTemperatureWarningText(t *testing.T) {
	m := healthy()
	m.CriticalWarning = model.Ptr(uint8(0x02))
	got := Assess(nvme(m))
	if len(got.Reasons) != 1 || !strings.HasPrefix(got.Reasons[0].Message, "Drive melaporkan peringatan suhu (kode NVMe 0x02)") {
		t.Errorf("%+v", got.Reasons)
	}
	m.CriticalWarning = model.Ptr(uint8(0x1D)) // every other bit
	for _, r := range Assess(nvme(m)).Reasons {
		if strings.Contains(r.Message, "suhu") {
			t.Errorf("%s: %s", r.RuleID, r.Message)
		}
	}
}

func TestReasonDetails(t *testing.T) {
	m := healthy()
	m.SmartPassed = model.Ptr(false)
	m.CriticalWarning = model.Ptr(uint8(0x1D))
	m.PercentageUsed = model.Ptr(99)
	m.AvailableSparePct = model.Ptr(9)
	m.MediaErrors = model.Ptr(uint64(12))
	got := Assess(nvme(m))

	want := []string{"smart_failed", "nvme_reliability", "spare_below_threshold", "nvme_backup_failed",
		"wear_used", "spare_low", "media_errors"}
	if !slices.Equal(ruleIDs(got), want) {
		t.Fatalf("rules = %v", ruleIDs(got))
	}
	caps := []int{10, 15, 25, 40}
	for i, r := range got.Reasons {
		if i < len(caps) {
			if r.Cap == nil || *r.Cap != caps[i] || r.Penalty != 0 {
				t.Errorf("%s: cap = %v, penalty = %d", r.RuleID, r.Cap, r.Penalty)
			}
		} else if r.Cap != nil || r.Penalty == 0 {
			t.Errorf("%s: cap = %v, penalty = %d", r.RuleID, r.Cap, r.Penalty)
		}
		if strings.Contains(r.Message, "aman") || strings.ContainsRune(r.Message, '\u2014') || r.Message == "" {
			t.Errorf("%s: bad message %q", r.RuleID, r.Message)
		}
	}
	for i, value := range map[int]uint64{4: 99, 5: 9, 6: 12} {
		r := got.Reasons[i]
		eq(t, r.Value, value)
		if !strings.Contains(r.Message, strconv.FormatUint(value, 10)) {
			t.Errorf("%s: message %q lacks %d", r.RuleID, r.Message, value)
		}
	}
	// The spare cap carries the spare used up, its message what remains.
	eq(t, got.Reasons[2].Value, uint64(91))
	if msg := got.Reasons[2].Message; !strings.Contains(msg, "9%") {
		t.Errorf("message %q lacks the remaining spare", msg)
	}
	eq(t, got.RulesetVersion, RulesetVersion)
}

func TestSpareValueIsConsumed(t *testing.T) {
	for _, c := range []struct {
		spare *int
		want  uint64
	}{{model.Ptr(5), 95}, {model.Ptr(0), 100}, {nil, 0}} {
		m := healthy()
		m.CriticalWarning = model.Ptr(uint8(0x01))
		m.AvailableSparePct = c.spare
		got := Assess(nvme(m))
		i := slices.IndexFunc(got.Reasons, func(r Reason) bool { return r.RuleID == "spare_below_threshold" })
		if i < 0 {
			t.Fatalf("rules = %v", ruleIDs(got))
		}
		eq(t, got.Reasons[i].Value, c.want)
	}
}

func TestNoKeyMetricsMeansUnknown(t *testing.T) {
	got := Assess(nvme(model.Metrics{SmartPassed: model.Ptr(true)}))
	if got.Score != nil || got.Status != "unknown" {
		t.Fatalf("got %v %s", got.Score, got.Status)
	}
	got = Assess(ata(model.Metrics{ReportedUncorrect: model.Ptr(uint64(5))}))
	if got.Score != nil || got.Status != "unknown" {
		t.Fatalf("ATA: got %v %s", got.Score, got.Status)
	}
}

func TestOneKeyMetricIsEnough(t *testing.T) {
	eq(t, score(t, Assess(nvme(model.Metrics{MediaErrors: model.Ptr(uint64(0))}))), 100)
	eq(t, score(t, Assess(ata(model.Metrics{PendingSectors: model.Ptr(uint64(0))}))), 100)
}

func TestCapAppliesWithoutKeyMetrics(t *testing.T) {
	got := Assess(nvme(model.Metrics{SmartPassed: model.Ptr(false)}))
	eq(t, score(t, got), 10)
	eq(t, got.Status, Status("critical"))
}

func TestOtherProtocol(t *testing.T) {
	for _, p := range []model.Protocol{"SCSI", ""} {
		in := nvme(healthy())
		in.Device.Protocol = p
		got := Assess(in)
		if got.Score != nil || got.Status != "unknown" {
			t.Errorf("%q: got %v %s", p, got.Score, got.Status)
		}
		in.History[0].Metrics.SmartPassed = model.Ptr(false)
		eq(t, score(t, Assess(in)), 10)
	}
}

func TestEmptyHistoryIsUnknown(t *testing.T) {
	got := Assess(Input{Now: now})
	if got.Score != nil || got.Status != "unknown" {
		t.Fatalf("got %v %s", got.Score, got.Status)
	}
	eq(t, got.Confidence, Confidence("low"))
	eq(t, got.RulesetVersion, RulesetVersion)
}

func TestOnlyLatestOKSnapshotCounts(t *testing.T) {
	bad := healthy()
	bad.SmartPassed = model.Ptr(false)
	in := nvme(healthy())
	in.History = []model.Snapshot{
		{Status: "ok", Metrics: bad},
		{Status: "ok", Metrics: healthy()},
		{Status: "standby"},
		{Status: "failed", Metrics: bad},
	}
	eq(t, score(t, Assess(in)), 100)

	in.History = in.History[2:]
	eq(t, Assess(in).Status, Status("unknown"))
}

// On NVMe the SMART status fails as soon as any warning bit is set. Heat and a
// failed backup power supply have rules of their own.
func TestSmartFailedExplainedByWarningBits(t *testing.T) {
	for _, c := range []struct {
		protocol model.Protocol
		warning  *uint8
		want     int
	}{
		{"NVMe", model.Ptr[uint8](0x02), 80},
		{"NVMe", model.Ptr[uint8](0x10), 40},
		{"NVMe", model.Ptr[uint8](0x12), 40},
		{"NVMe", model.Ptr[uint8](0x00), 10},
		{"NVMe", nil, 10},
		{"NVMe", model.Ptr[uint8](0x06), 10},
		{"NVMe", model.Ptr[uint8](0x03), 10},
		{"NVMe", model.Ptr[uint8](0x20), 10},
		{"NVMe", model.Ptr[uint8](0x22), 10},
		{"SCSI", model.Ptr[uint8](0x02), 10},
	} {
		m := healthy()
		m.SmartPassed, m.CriticalWarning = model.Ptr(false), c.warning
		in := nvme(m)
		in.Device.Protocol = c.protocol
		if got := score(t, Assess(in)); got != c.want {
			t.Errorf("%s, warning %v: score %d, want %d", c.protocol, c.warning, got, c.want)
		}
	}
}

func TestLostThresholdsKeepTheirLastValue(t *testing.T) {
	low := healthy()
	low.AvailableSparePct, low.TempWarnC, low.TemperatureC = model.Ptr(9), model.Ptr(60), model.Ptr(65)
	bare := low
	bare.SpareThreshold, bare.TempWarnC = nil, nil
	got := Assess(series(pt{0, low}, pt{0, low}, pt{0, bare}))
	eq(t, score(t, got), 25)
	if !slices.Contains(ruleIDs(got), "temp_warning") {
		t.Errorf("rules = %v", ruleIDs(got))
	}
}

func TestReasonFromAnOlderSampleSaysSo(t *testing.T) {
	bad := healthy()
	bad.MediaErrors = model.Ptr(uint64(3))
	got := Assess(series(pt{1, bad}, pt{0, noMedia()}))
	eq(t, score(t, got), 90)
	if len(got.Reasons) != 1 || !strings.Contains(got.Reasons[0].Message, "tidak dilaporkan pada pembacaan terbaru") {
		t.Errorf("reasons = %+v", got.Reasons)
	}
}

// The drive's own warning counts even when the temperature is not above a limit.
func TestTemperatureBitCountsBelowTheLimits(t *testing.T) {
	for _, c := range []int{40, 70} { // normal, and exactly at the default limit
		m := temp(c)
		m.SmartPassed, m.CriticalWarning = model.Ptr(false), model.Ptr(uint8(0x02))
		got := Assess(series(pt{0, m}, pt{0, m}, pt{0, m}, pt{0, m}))
		eq(t, score(t, got), 80)
		eq(t, got.Status, Status("attention"))
		if !slices.Equal(ruleIDs(got), []string{"nvme_temperature"}) {
			t.Errorf("%d degrees: rules = %v", c, ruleIDs(got))
			continue
		}
		if msg := got.Reasons[0].Message; !strings.Contains(msg, "suhu") || strings.ContainsRune(msg, '\u2014') {
			t.Errorf("bad message %q", msg)
		}
	}
}

// prefail is a disk with these prefail attributes, of which some are failing.
func prefail(ids, failing []int) model.Metrics {
	m := healthyATA()
	m.PrefailBelowThreshold = model.Ptr(len(failing) > 0)
	m.PrefailIDs, m.PrefailFailingIDs = ids, failing
	return m
}

func TestFailingPrefailAttributeMustBeSeenHealthy(t *testing.T) {
	none := []int{}
	old := func(failing bool) model.Metrics { // stored before the IDs were
		m := healthyATA()
		m.PrefailBelowThreshold = &failing
		return m
	}
	noTable := healthyATA()
	noTable.PrefailBelowThreshold = nil
	failed := prefail([]int{1, 5}, []int{5})

	const clear, firing, silent = "clear", "firing", "silent" // silent: fires, but the newest sample does not tell
	for name, c := range map[string]struct {
		history []model.Metrics
		want    string
	}{
		"failing":                   {[]model.Metrics{failed}, firing},
		"row missing":               {[]model.Metrics{failed, prefail([]int{1}, none)}, silent},
		"row missing for long":      {[]model.Metrics{failed, prefail([]int{1}, none), prefail([]int{1}, none)}, silent},
		"another row fails":         {[]model.Metrics{failed, prefail([]int{1}, []int{1})}, firing},
		"both failed, one back":     {[]model.Metrics{failed, prefail([]int{1}, []int{1}), prefail([]int{1}, none)}, silent},
		"seen healthy in turns":     {[]model.Metrics{prefail([]int{1, 5}, []int{1, 5}), prefail([]int{1}, none), prefail([]int{5}, none)}, silent},
		"seen healthy together":     {[]model.Metrics{prefail([]int{1, 5}, []int{1, 5}), prefail([]int{1}, none), prefail([]int{1, 5}, none)}, clear},
		"row healthy":               {[]model.Metrics{failed, prefail([]int{1}, none), prefail([]int{1, 5}, none)}, clear},
		"missing after a clean one": {[]model.Metrics{failed, prefail([]int{1, 5}, none), prefail([]int{1}, none)}, clear},
		"table missing":             {[]model.Metrics{failed, noTable}, silent},
		"table missing, then row":   {[]model.Metrics{failed, noTable, prefail([]int{1}, none)}, silent},
		"never failed":              {[]model.Metrics{prefail([]int{1, 5}, none), prefail([]int{1}, none)}, clear},
		"old samples":               {[]model.Metrics{old(true), old(false)}, clear},
		"old sample, then missing":  {[]model.Metrics{old(true), noTable}, silent},
		"old sample, then new":      {[]model.Metrics{old(true), prefail([]int{1}, none)}, clear},
		"IDs, then none":            {[]model.Metrics{failed, old(false)}, silent},
	} {
		t.Run(name, func(t *testing.T) {
			var pts []pt
			for _, m := range c.history {
				pts = append(pts, pt{0, m})
			}
			in := series(pts...)
			in.Device = model.Device{Protocol: "ATA", Kind: "HDD"}
			got := Assess(in)

			isClear, listed := got.Clear["ata_prefail"]
			eq(t, listed, c.want != silent)
			eq(t, isClear, c.want == clear)
			eq(t, got.Clear["score_critical"], c.want == clear)
			if c.want == clear {
				eq(t, score(t, got), 100)
				return
			}
			eq(t, score(t, got), 20)
			if len(got.Reasons) != 1 || got.Reasons[0].RuleID != "ata_prefail" {
				t.Fatalf("reasons = %+v", got.Reasons)
			}
			eq(t, strings.Contains(got.Reasons[0].Message, "tidak dilaporkan pada pembacaan terbaru"), c.want == silent)
		})
	}
}
