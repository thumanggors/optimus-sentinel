package app

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/scoring"
)

// nvmeLog is an NVMe report with a health log.
func nvmeLog(temp, used, spare, media int, passed bool, warning int) string {
	return fmt.Sprintf(`{"device": {"protocol": "NVMe"}, "model_name": "N", "serial_number": "S1", "firmware_version": "F",
		"smart_status": {"passed": %v}, "temperature": {"current": %d},
		"nvme_smart_health_information_log": {"critical_warning": %d, "available_spare": %d,
			"available_spare_threshold": 10, "percentage_used": %d, "media_errors": %d, "power_on_hours": 100}}`,
		passed, temp, warning, spare, used, media)
}

const nvmeNoLog = `{"device": {"protocol": "NVMe"}, "model_name": "N", "serial_number": "S1", "firmware_version": "F"}`

func healthyNVMe() string { return nvmeLog(40, 1, 100, 0, true, 0) }

// ataRows is a disk with the given attributes as "id:count" and, unless it is 0,
// a temperature.
func ataRows(temp int, rows ...string) string {
	for i, r := range rows {
		id, count, _ := strings.Cut(r, ":")
		rows[i] = fmt.Sprintf(`{"id": %s, "raw": {"string": %q}}`, id, count)
	}
	t := ""
	if temp != 0 {
		t = fmt.Sprintf(`"temperature": {"current": %d},`, temp)
	}
	return fmt.Sprintf(`{"device": {"protocol": "ATA"}, "model_name": "M", "serial_number": "H", "rotation_rate": 5400, %s
		"ata_smart_attributes": {"table": [%s]}}`, t, strings.Join(rows, ","))
}

func scsi(temp int, passed bool) string {
	return fmt.Sprintf(`{"device": {"protocol": "SCSI"}, "model_name": "USB", "serial_number": "U",
		"smart_status": {"passed": %v}, "temperature": {"current": %d}}`, passed, temp)
}

func reasonIs(rule string) func(scoring.Reason) bool {
	return func(r scoring.Reason) bool { return r.RuleID == rule }
}

func (e *env) sentCount(rule string) int {
	n := 0
	for _, r := range e.notifier.rules() {
		if r == rule {
			n++
		}
	}
	return n
}

func (e *env) alert(id, rule string) (alert.Alert, bool) {
	e.t.Helper()
	for _, a := range e.active(id) {
		if a.RuleID == rule {
			return a, true
		}
	}
	return alert.Alert{}, false
}

func (e *env) exec(statements ...string) {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			e.t.Fatal(err)
		}
	}
}

// refuseWrites makes every write to the health tables fail; reads still work.
func (e *env) refuseWrites() {
	for _, table := range []string{"devices", "snapshots", "alerts", "assessments"} {
		for _, op := range []string{"INSERT", "UPDATE"} {
			e.exec(fmt.Sprintf(`CREATE TRIGGER t_%s_%s BEFORE %s ON %s BEGIN SELECT RAISE(ABORT, 'disk'); END`, table, op, op, table))
		}
	}
}

func TestDriveThatDiedWhilePoweredOffIsReported(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.col.set(hdd, drive("H", "1", 1), nil)
	e.cycle()
	e.now = e.now.Add(10 * 24 * time.Hour)
	e.col.drop(hdd)
	for range 3 {
		e.cycle()
	}
	if n := e.sentCount("unreadable"); n != 1 {
		t.Fatalf("unreadable sent %d times", n)
	}
	// Reported once; from here on the 7 days, long over, apply.
	for range 5 {
		if got := e.cycle(); len(got) != 1 {
			t.Fatalf("%d reports after the alert", len(got))
		}
	}
	if n := e.sentCount("unreadable"); n != 1 {
		t.Errorf("unreadable sent %d times", n)
	}
}

func TestStandbyCountsAsSeen(t *testing.T) {
	const day = 24 * time.Hour
	e := newEnv(t)
	e.col.set(hdd, drive("H", "1", 1), nil)
	e.cycle()
	e.now = t0.Add(5 * day)
	e.col.set(hdd, "", collector.ErrStandby)
	e.cycle()
	e.col.drop(hdd)
	for range 3 {
		e.cycle()
	}
	e.now = t0.Add(11 * day) // 6 days after the standby
	if got := e.cycle(); len(got) != 1 {
		t.Errorf("%d reports 6 days after a standby read", len(got))
	}
	e.now = t0.Add(13 * day)
	if got := e.cycle(); len(got) != 0 {
		t.Errorf("%d reports 8 days after a standby read", len(got))
	}
}

func TestLostAttributeIsNotRecovery(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, ataRows(0, "5:0", "197:8"), nil)
	r := e.cycle()[0]
	id, before := r.Device.ID, *r.Assessment.Score
	e.col.set(hdd, ataRows(0, "5:0"), nil)
	for range 5 {
		r = e.cycle()[0]
		if s := r.Assessment.Score; s != nil && *s > before {
			t.Fatalf("score rose from %d to %d", before, *s)
		}
	}
	if a, ok := e.alert(id, "pending"); !ok || a.OKStreak != 0 {
		t.Errorf("pending alert open %v, streak %d", ok, a.OKStreak)
	}
	e.col.set(hdd, ataRows(0, "5:0", "197:0"), nil)
	for range 3 {
		r = e.cycle()[0]
	}
	if _, ok := e.alert(id, "pending"); ok || *r.Assessment.Score != 100 {
		t.Errorf("a reported 0 did not resolve it: open %v, score %d", ok, *r.Assessment.Score)
	}
}

// The score rules have no metric of their own, so they must not resolve on a
// score that only rose because a metric went missing.
func TestLostTrendIsNotRecovery(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
	e.col.set(nvme, nvmeLog(40, 1, 100, 5, true, 0), nil) // rising: score 60
	id := e.cycle()[0].Device.ID
	e.col.set(nvme, strings.Replace(healthyNVMe(), `"media_errors"`, `"other"`, 1), nil)
	// Long enough for the rise to leave its window of 7 days.
	for range 10 {
		e.now = e.now.Add(24 * time.Hour)
		e.cycle()
	}
	for _, rule := range []string{"media_errors_rising", "score_low"} {
		if a, ok := e.alert(id, rule); !ok || a.OKStreak != 0 || e.sentCount(rule) != 1 {
			t.Errorf("%s: open %v, streak %d, sent %d", rule, ok, a.OKStreak, e.sentCount(rule))
		}
	}
}

func TestLostHealthLog(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, nvmeLog(40, 1, 100, 5, false, 4), nil)
	id := e.cycle()[0].Device.ID
	before := e.active(id)
	e.col.set(nvme, nvmeNoLog, nil)
	for i := 1; i <= 5; i++ {
		r := e.cycle()[0]
		if s := r.Assessment.Score; s != nil && *s > 10 {
			t.Fatalf("score %d without a health log", *s)
		}
		if _, ok := e.alert(id, "unreadable"); ok != (i >= 3) {
			t.Errorf("run %d without a log: unreadable %v", i, ok)
		}
	}
	for _, b := range before {
		if a, ok := e.alert(id, b.RuleID); !ok || a.OKStreak != 0 {
			t.Errorf("%s: open %v, streak %d", b.RuleID, ok, a.OKStreak)
		}
	}
	e.col.set(nvme, healthyNVMe(), nil)
	for range 3 {
		e.cycle()
	}
	if got := e.active(id); len(got) != 0 {
		t.Errorf("still open after 3 good reads: %+v", got)
	}
}

func TestHealthyDriveLosingItsLogIsReportedOnce(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
	e.col.set(nvme, nvmeNoLog, nil)
	for range 20 {
		e.cycle()
	}
	if n := e.sentCount("unreadable"); n != 1 {
		t.Errorf("unreadable sent %d times", n)
	}
	// A drive that never had key metrics is not failing.
	e = newEnv(t)
	e.col.set(hdd, scsi(35, true), nil)
	for range 5 {
		e.cycle()
	}
	if n := e.sentCount("unreadable"); n != 0 {
		t.Errorf("unreadable sent %d times for a drive without key metrics", n)
	}
}

func TestDriveWithoutScoreResolves(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, scsi(85, false), nil)
	for range 3 {
		e.cycle()
	}
	id := e.cycle()[0].Device.ID
	for _, rule := range []string{"temp_critical", "smart_failed", "score_critical"} {
		if _, ok := e.alert(id, rule); !ok {
			t.Fatalf("no %s alert", rule)
		}
	}
	e.col.set(hdd, scsi(35, true), nil)
	for range 3 {
		e.cycle()
	}
	if got := e.active(id); len(got) != 0 {
		t.Errorf("still open: %+v", got)
	}
}

func TestTemperatureNeedsATemperatureToResolve(t *testing.T) {
	e := newEnv(t)
	e.col.set(hdd, ataRows(55, "5:0", "197:0", "198:0"), nil)
	for range 3 {
		e.cycle()
	}
	e.col.set(hdd, ataRows(0, "5:0", "197:0", "198:0"), nil)
	var r DeviceReport
	for range 5 {
		r = e.cycle()[0]
	}
	id := r.Device.ID
	if a, ok := e.alert(id, "temp_warning"); !ok || a.OKStreak != 0 || *r.Assessment.Score != 90 {
		t.Errorf("without a temperature: open %v, streak %d, score %d", ok, a.OKStreak, *r.Assessment.Score)
	}
	e.col.set(hdd, ataRows(50, "5:0", "197:0", "198:0"), nil)
	for range 3 {
		e.cycle()
	}
	if _, ok := e.alert(id, "temp_warning"); ok {
		t.Error("open after 3 reads at the limit")
	}
}

func TestTemperatureDipsDoNotResend(t *testing.T) {
	for _, period := range []int{2, 3, 4, 6} {
		e := newEnv(t)
		var id string
		for i := range 96 {
			temp := 55
			if i > 3 && i%period == 0 {
				temp = 45
			}
			// 70 points before the heat, 60 with it.
			e.col.set(hdd, ataRows(temp, "5:1", "197:8", "198:0"), nil)
			id = e.cycle()[0].Device.ID
		}
		for _, rule := range []string{"temp_warning", "score_low"} {
			if _, ok := e.alert(id, rule); !ok || e.sentCount(rule) != 1 {
				t.Errorf("a dip every %d reads: %s open %v, sent %d", period, rule, ok, e.sentCount(rule))
			}
		}
	}
}

func TestSpareLowAndWornOutWarnOnce(t *testing.T) {
	for rule, c := range map[string]struct {
		readings []string
		healthy  string
	}{
		"spare_low": {[]string{nvmeLog(40, 1, 20, 0, true, 0), nvmeLog(40, 1, 15, 0, true, 0), nvmeLog(40, 1, 10, 0, true, 0)},
			nvmeLog(40, 1, 21, 0, true, 0)},
		"wear_used": {[]string{nvmeLog(40, 100, 100, 0, true, 0), nvmeLog(40, 101, 100, 0, true, 0), nvmeLog(40, 255, 100, 0, true, 0)},
			nvmeLog(40, 99, 100, 0, true, 0)},
	} {
		e := newEnv(t)
		var id string
		for _, r := range c.readings {
			e.col.set(nvme, r, nil)
			id = e.cycle()[0].Device.ID
		}
		if a, ok := e.alert(id, rule); !ok || a.Severity != alert.Warning || a.Value != 0 || e.sentCount(rule) != 1 {
			t.Errorf("%s: open %v, %+v, sent %d", rule, ok, a, e.sentCount(rule))
		}
		e.col.set(nvme, c.healthy, nil)
		for range 3 {
			e.cycle()
		}
		if _, ok := e.alert(id, rule); ok {
			t.Errorf("%s: open after 3 reads past the limit", rule)
		}
	}
}

func TestFailedWritesDoNotHideACriticalDrive(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	id := e.cycle()[0].Device.ID
	e.refuseWrites()
	e.notifier.sent = nil
	e.col.set(nvme, nvmeLog(40, 1, 100, 9, false, 8), nil)
	r := e.cycle()[0]
	if r.Err == nil || r.Assessment.Score == nil || *r.Assessment.Score != 10 {
		t.Errorf("report %+v", r)
	}
	// The history can still be read, so the rise shows too.
	if !slices.ContainsFunc(r.Assessment.Reasons, reasonIs("media_errors_rising")) {
		t.Errorf("reasons %+v", r.Assessment.Reasons)
	}
	for _, s := range e.notifier.sent {
		if s.alert.Severity != alert.Critical || s.device.Serial != "S1" || s.device.ID != id {
			t.Errorf("sent %+v", s)
		}
	}
	for _, rule := range []string{"smart_failed", "nvme_reliability", "score_critical"} {
		if e.sentCount(rule) != 1 {
			t.Errorf("%s sent %d times", rule, e.sentCount(rule))
		}
	}

	// A drive that is not stored yet cannot be stored now either.
	e.notifier.sent = nil
	e.col.set(hdd, strings.Replace(drive("NEW", "1", 1), "true", "false", 1), nil)
	if r := byPath(t, e.cycle(), hdd); r.Err == nil || r.Assessment.Score == nil || r.Device.Serial != "NEW" {
		t.Errorf("new drive: %+v", r)
	}
	if !slices.ContainsFunc(e.notifier.sent, func(s sent) bool { return s.device.Serial == "NEW" }) {
		t.Error("nothing sent for the new drive")
	}
}

func TestFailedWritesDoNotRepeatAnOpenAlert(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, nvmeLog(40, 1, 100, 0, false, 8), nil)
	e.cycle()
	e.refuseWrites()
	e.notifier.sent = nil
	for range 3 {
		if r := e.cycle()[0]; r.Assessment.Score == nil || *r.Assessment.Score != 10 {
			t.Errorf("report %+v", r)
		}
	}
	if len(e.notifier.sent) != 0 {
		t.Errorf("sent again: %v", e.notifier.rules())
	}
}

func TestUnreadableHistoryStillRaisesCritical(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, nvmeLog(40, 100, 100, 0, true, 0), nil)
	id := e.cycle()[0].Device.ID
	e.exec(`UPDATE snapshots SET taken_at = 'broken'`)
	e.notifier.sent = nil
	e.col.set(nvme, nvmeLog(40, 1, 100, 0, false, 8), nil)
	for range 5 {
		r := e.cycle()[0]
		if r.Err == nil || r.Assessment.Score == nil || *r.Assessment.Score != 10 {
			t.Errorf("report %+v", r)
		}
	}
	if got := e.notifier.rules(); len(got) != 3 || e.sentCount("smart_failed") != 1 {
		t.Errorf("sent %v", got)
	}
	// Good readings resolve nothing while the history cannot be read.
	e.col.set(nvme, healthyNVMe(), nil)
	for range 5 {
		e.cycle()
	}
	for _, rule := range []string{"wear_used", "smart_failed", "nvme_reliability", "score_critical"} {
		if a, ok := e.alert(id, rule); !ok || a.OKStreak != 0 {
			t.Errorf("%s: open %v, streak %d", rule, ok, a.OKStreak)
		}
	}
}

// checkAlone runs once without a usable database. The drives must still be
// assessed, and only critical alerts sent.
func checkAlone(t *testing.T, e *env, wantErr bool) {
	t.Helper()
	e.col.set(nvme, nvmeLog(40, 1, 100, 0, false, 8), nil)
	e.col.set(hdd, ataRows(0, "5:0", "197:8", "198:0"), nil)
	e.col.set("/dev/sdb", "", errRead)
	e.notifier.sent = nil
	var printed []DeviceReport
	e.app.OnReports = func(r []DeviceReport) { printed = r }
	reports, err := e.app.RunOnce(context.Background())
	if (err != nil) != wantErr {
		t.Errorf("err = %v", err)
	}
	if len(reports) != 3 || len(printed) != 3 {
		t.Fatalf("%d reports, %d printed", len(reports), len(printed))
	}
	if r := byPath(t, reports, nvme); r.Assessment.Score == nil || *r.Assessment.Score != 10 {
		t.Errorf("NVMe %+v", r)
	}
	if r := byPath(t, reports, hdd); r.Assessment.Score == nil || *r.Assessment.Score != 80 {
		t.Errorf("HDD %+v", r)
	}
	if r := byPath(t, reports, "/dev/sdb"); r.Status != "failed" || r.Err == nil {
		t.Errorf("unreadable drive %+v", r)
	}
	if got := e.notifier.rules(); len(got) != 3 || e.sentCount("smart_failed") != 1 {
		t.Errorf("sent %v", got)
	}
}

func TestRunWithoutStore(t *testing.T) {
	e := newEnv(t)
	e.app.Store = nil
	// Whoever leaves the store out knows it, so RunOnce does not report it.
	checkAlone(t, e, false)
}

func TestUnreadableDeviceTable(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
	e.exec(`UPDATE devices SET capacity_bytes = 'broken'`)
	checkAlone(t, e, true)
}

func TestFutureSampleDoesNotDisableFailureDetection(t *testing.T) {
	e := newEnv(t)
	e.col.set(nvme, healthyNVMe(), nil)
	e.cycle()
	right := e.now
	e.now = right.AddDate(5, 0, 0)
	e.cycle()
	e.now = right
	e.col.set(nvme, "", errRead)
	for range 3 {
		e.cycle()
	}
	if n := e.sentCount("unreadable"); n != 1 {
		t.Fatalf("unreadable sent %d times", n)
	}
	// Nor does it keep a drive that is gone in the reports for 5 years.
	e.col.drop(nvme)
	e.now = right.AddDate(0, 0, 8)
	if got := e.cycle(); len(got) != 0 {
		t.Errorf("%d reports 8 days after the last read", len(got))
	}
}

func TestReminderAfterNotificationFromTheFuture(t *testing.T) {
	e := newEnv(t)
	e.now = t0.AddDate(5, 0, 0)
	e.col.set(nvme, nvmeLog(40, 1, 100, 0, false, 8), nil)
	e.cycle()
	e.now = t0
	e.cycle()
	if n := e.sentCount("smart_failed"); n != 2 {
		t.Errorf("smart_failed sent %d times, want a reminder", n)
	}
	e.cycle()
	if n := e.sentCount("smart_failed"); n != 2 {
		t.Errorf("smart_failed sent %d times, want no second reminder", n)
	}
}

func TestTemperatureBitWarnsOnce(t *testing.T) {
	for _, temp := range []int{40, 70} { // normal, and exactly at the default limit
		e := newEnv(t)
		e.col.set(nvme, nvmeLog(temp, 1, 100, 0, false, 2), nil)
		var id string
		for range 100 { // more than a day
			id = e.cycle()[0].Device.ID
		}
		if a := e.active(id); len(a) != 1 || a[0].RuleID != "nvme_temperature" || a[0].Severity != alert.Warning || a[0].Value != 0 {
			t.Errorf("%d degrees: active %+v", temp, a)
		}
		if n := e.sentCount("nvme_temperature"); n != 1 {
			t.Errorf("%d degrees: sent %d times", temp, n)
		}
		// A missing health log is no recovery, a cleared bit is.
		e.col.set(nvme, nvmeNoLog, nil)
		for range 3 {
			e.cycle()
		}
		if a, ok := e.alert(id, "nvme_temperature"); !ok || a.OKStreak != 0 {
			t.Errorf("%d degrees, no log: open %v, streak %d", temp, ok, a.OKStreak)
		}
		e.col.set(nvme, nvmeLog(temp, 1, 100, 0, true, 0), nil)
		for range 3 {
			e.cycle()
		}
		if got := e.active(id); len(got) != 0 {
			t.Errorf("%d degrees: still open %+v", temp, got)
		}
	}
}

func TestLostPrefailAttributeIsNotRecovery(t *testing.T) {
	// The raw value cannot be parsed, so the row counts by its flags alone.
	row := func(id int, whenFailed string) string {
		return fmt.Sprintf(`{"id": %d, "when_failed": %q, "flags": {"prefailure": true}, "raw": {"string": "a/b"}}`, id, whenFailed)
	}
	disk := func(rows ...string) string {
		pending := `{"id": 197, "raw": {"string": "0"}}`
		return fmt.Sprintf(`{"device": {"protocol": "ATA"}, "model_name": "M", "serial_number": "H",
			"ata_smart_attributes": {"table": [%s]}}`, strings.Join(append(rows, pending), ","))
	}
	e := newEnv(t)
	e.col.set(hdd, disk(row(1, ""), row(5, "now")), nil)
	id := e.cycle()[0].Device.ID
	e.col.set(hdd, disk(row(1, "")), nil)
	for i := 2; i <= 5; i++ {
		r := e.cycle()[0]
		if s := r.Assessment.Score; s == nil || *s > 20 {
			t.Errorf("sample %d: score %v without the failing row", i, s)
		}
		for _, rule := range []string{"ata_prefail", "score_critical"} {
			if a, ok := e.alert(id, rule); !ok || a.OKStreak != 0 {
				t.Errorf("sample %d: %s open %v, streak %d", i, rule, ok, a.OKStreak)
			}
		}
	}
	e.col.set(hdd, disk(row(1, ""), row(5, "")), nil)
	for i := range 3 {
		if _, ok := e.alert(id, "ata_prefail"); !ok {
			t.Errorf("resolved after %d healthy samples", i)
		}
		e.cycle()
	}
	if got := e.active(id); len(got) != 0 {
		t.Errorf("still open after 3 healthy samples: %+v", got)
	}
	if n := e.sentCount("ata_prefail"); n != 1 {
		t.Errorf("ata_prefail sent %d times", n)
	}
}
