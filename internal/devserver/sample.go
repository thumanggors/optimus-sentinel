package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

const (
	step = 15 * time.Minute // between two samples
	day  = 24 * time.Hour
	gap  = 9 * time.Hour // once, as if the computer had been off
	// A bit more than 30 days, which the wear estimate and high confidence need.
	length   = 30*day + time.Hour
	gapAfter = 18 * day
)

// moment is the time of a sample since the first one, and until the last one.
type moment struct{ since, left time.Duration }

func (m moment) days() int { return int(m.since / day) }

// swing goes from -1 to 1 and back once a day, and is 1 at the last sample.
func (m moment) swing() float64 { return math.Cos(2 * math.Pi * m.left.Hours() / 24) }

// between grows evenly from a at the first sample to b at the last one.
func (m moment) between(a, b float64) float64 {
	return a + (b-a)*float64(m.since)/float64(length)
}

func (m moment) count(a, b float64) *uint64 { return model.Ptr(uint64(m.between(a, b))) }

type sample struct {
	device model.Device
	read   func(moment) (model.ReadStatus, model.Metrics)
	// What the last sample raises is opened this long ago, by rule; 0 = now.
	opened map[string]time.Duration
	seen   []string // rules whose alert is acknowledged
	past   []pastAlert
}

type pastAlert struct {
	rule          string
	severity      alert.Severity
	message       string
	opened, ended time.Duration // since the first sample
}

var samples = []sample{
	{
		device: model.Device{Model: "Contoh NVMe 1TB", Serial: "CONTOH-0001", Firmware: "CTH1.0", WWN: "eui.contoh0001",
			Path: "/dev/sda", Protocol: "NVMe", Kind: "SSD",
			CapacityBytes: model.Ptr[uint64](1_000_204_886_016), RatingTBWBytes: model.Ptr[uint64](600e12)},
		read: func(m moment) (model.ReadStatus, model.Metrics) {
			temperature := 40 + 5*m.swing()
			if m.since >= 20*day && m.since < 20*day+3*time.Hour {
				temperature = 87
			}
			return "ok", model.Metrics{
				TemperatureC: model.Ptr(int(temperature)), TempWarnC: model.Ptr(80), TempCritC: model.Ptr(85),
				PercentageUsed: model.Ptr(int(m.between(4, 5.5))), AvailableSparePct: model.Ptr(100), SpareThreshold: model.Ptr(10),
				PowerOnHours: m.count(8200, 8911), PowerCycles: m.count(412, 431),
				BytesWritten: written(m, 21.4e12, 40e9), BytesRead: written(m, 33.8e12, 65e9),
				MediaErrors: model.Ptr[uint64](0), ErrorLogEntries: model.Ptr[uint64](3), UnsafeShutdowns: model.Ptr[uint64](17),
				CriticalWarning: model.Ptr[uint8](0), SmartPassed: model.Ptr(true),
			}
		},
		past: []pastAlert{{"temp_critical", alert.Critical,
			"Suhu 87°C di atas batas kritis (ambang drive 85°C) pada 3 pembacaan terakhir", 20*day + 2*step, 20*day + 4*time.Hour}},
	},
	{
		device: model.Device{Model: "Contoh NVMe 2TB", Serial: "CONTOH-0002", Firmware: "CTH2.3", WWN: "eui.contoh0002",
			Path: "/dev/sdb", Protocol: "NVMe", Kind: "SSD", CapacityBytes: model.Ptr[uint64](2_000_398_934_016)},
		read: func(m moment) (model.ReadStatus, model.Metrics) {
			if m.since == 5*day {
				return "failed", model.Metrics{}
			}
			spare, warning := int(m.between(14, 8)), uint8(0)
			if spare < 10 {
				warning = 0x01
			}
			return "ok", model.Metrics{
				TemperatureC: model.Ptr(int(m.between(56, 68) + 8*m.swing())), TempWarnC: model.Ptr(70), TempCritC: model.Ptr(80),
				PercentageUsed: model.Ptr(int(m.between(84, 91))), AvailableSparePct: &spare, SpareThreshold: model.Ptr(10),
				PowerOnHours: m.count(27400, 28111), PowerCycles: m.count(1890, 1932),
				BytesWritten: written(m, 1085e12, 2.9e12), BytesRead: written(m, 870e12, 1.6e12),
				MediaErrors: model.Ptr(uint64(max(0, m.between(-60, 37)))), ErrorLogEntries: m.count(121, 188),
				UnsafeShutdowns: m.count(203, 209), CriticalWarning: &warning, SmartPassed: model.Ptr(warning == 0),
			}
		},
		opened: map[string]time.Duration{"spare_below_threshold": 9 * day, "smart_failed": 9 * day, "score_critical": 9 * day,
			"media_errors_rising": 11 * day, "temp_warning": 2 * time.Hour},
		seen: []string{"spare_below_threshold", "media_errors_rising"},
	},
	{
		device: model.Device{Model: "Contoh SSD SATA 500GB", Serial: "CONTOH-0004", Firmware: "CTH4.1", WWN: "5 000000 000000004",
			Path: "/dev/sde", Protocol: "ATA", Kind: "SSD", CapacityBytes: model.Ptr[uint64](500_107_862_016)},
		read: func(m moment) (model.ReadStatus, model.Metrics) {
			return "ok", model.Metrics{
				TemperatureC: model.Ptr(int(34 + 3*m.swing())), TempWarnC: model.Ptr(60), TempCritC: model.Ptr(70),
				PowerOnHours: m.count(19800, 20511), PowerCycles: m.count(1204, 1229), BytesWritten: written(m, 148e12, 55e9),
				ReallocatedSectors: m.count(4, 24), ReportedUncorrect: model.Ptr[uint64](2), PendingSectors: model.Ptr[uint64](0),
				OfflineUncorrectable: model.Ptr[uint64](0), CRCErrors: model.Ptr[uint64](0),
				SmartPassed: model.Ptr(true), PrefailBelowThreshold: model.Ptr(false),
				PrefailIDs: []int{5}, PrefailFailingIDs: []int{},
			}
		},
		opened: map[string]time.Duration{"realloc_rising": 28 * day, "score_low": 28 * day},
	},
	{
		device: model.Device{Model: "Contoh HDD 4TB", Serial: "CONTOH-0003", Firmware: "CTH3", WWN: "5 000000 000000003",
			Path: "/dev/sdc", Protocol: "ATA", Kind: "HDD", CapacityBytes: model.Ptr[uint64](4_000_787_030_016)},
		read: func(m moment) (model.ReadStatus, model.Metrics) {
			if m.left < 3*day {
				return "standby", model.Metrics{}
			}
			pending := uint64(0)
			if m.since >= 10*day {
				pending = 2
			}
			return "ok", model.Metrics{ // this one reports neither limits nor written bytes
				TemperatureC: model.Ptr(int(37 + 4*m.swing())),
				PowerOnHours: m.count(31200, 31911), PowerCycles: m.count(640, 655),
				ReallocatedSectors: model.Ptr[uint64](8), ReportedUncorrect: model.Ptr[uint64](0), PendingSectors: &pending,
				OfflineUncorrectable: model.Ptr[uint64](0), CRCErrors: model.Ptr[uint64](12),
				SmartPassed: model.Ptr(true), PrefailBelowThreshold: model.Ptr(false),
				PrefailIDs: []int{1, 3, 5, 7, 10}, PrefailFailingIDs: []int{},
			}
		},
		opened: map[string]time.Duration{"pending": length - 10*day},
	},
	{
		device: model.Device{Model: "Contoh USB tanpa SMART", Path: "/dev/sdd", Kind: "unknown", WeakIdentity: true,
			CapacityBytes: model.Ptr[uint64](500_107_862_016)},
		read: func(m moment) (model.ReadStatus, model.Metrics) {
			if m.left < 3*step || m.since >= 7*day && m.since < 7*day+5*step {
				return "failed", model.Metrics{}
			}
			return "ok", model.Metrics{}
		},
		past: []pastAlert{{alert.UnreadableRule, alert.Warning,
			"Drive tidak bisa dibaca atau tidak memberi data kesehatan, 5 kali berturut-turut", 7*day + 2*step, 7*day + 7*step}},
	},
}

// written is a counter that grows by perDay on average, more on some days.
func written(m moment, start, perDay float64) *uint64 {
	rate := func(day int) float64 { return perDay * (0.4 + 0.3*float64(day*3%5)) }
	total := start
	for d := range m.days() {
		total += rate(d)
	}
	total += rate(m.days()) * float64(m.since%day) / float64(day)
	return model.Ptr(uint64(total))
}

// seed stores the samples of 30 days up to now, with what the service would have
// made of them. path is the file of db.
func seed(ctx context.Context, db *store.Store, path string, now time.Time) error {
	first := now.Add(-length)
	deviceIDs := make([]string, len(samples))
	histories := make([][]model.Snapshot, len(samples))
	for i, s := range samples {
		keys, _ := model.IdentityKeys([]model.Device{s.device})
		var err error
		if deviceIDs[i], _, err = db.UpsertDevice(keys[0], s.device); err != nil {
			return err
		}
		histories[i] = historyOf(deviceIDs[i], s, first)
	}
	if err := saveHistories(ctx, path, histories); err != nil {
		return err
	}

	var alerts []alert.Alert
	for i, s := range samples {
		// A sleeping drive is not assessed.
		history, assessed := histories[i], now
		if i := slices.IndexFunc(history, func(x model.Snapshot) bool { return x.Status == "standby" }); i >= 0 {
			history = history[:i]
			assessed = history[i-1].TakenAt
		}
		a := scoring.Assess(scoring.Input{Device: s.device, History: history, Now: assessed})
		if err := db.SaveAssessment(deviceIDs[i], assessed, a); err != nil {
			return err
		}
		alerts = append(alerts, alertsOf(deviceIDs[i], s, history, a, first, now)...)
	}
	slices.SortStableFunc(alerts, func(a, b alert.Alert) int { return a.OpenedAt.Compare(b.OpenedAt) })
	for _, a := range alerts {
		final := a
		if a.Severity != alert.Info { // was sent when it opened
			a.State, a.ResolvedAt = "open", time.Time{}
		}
		if err := db.SaveAlertAndQueue(&a, []string{"desktop"}, a.OpenedAt); err != nil {
			return err
		}
		final.ID = a.ID
		if err := db.SaveAlert(&final); err != nil {
			return err
		}
	}
	return nil
}

func historyOf(id string, s sample, first time.Time) []model.Snapshot {
	var history []model.Snapshot
	for since := time.Duration(0); since <= length; {
		status, metrics := s.read(moment{since, length - since})
		x := model.Snapshot{DeviceID: id, TakenAt: first.Add(since), Status: status, Metrics: metrics}
		if status == "ok" {
			x.Firmware = s.device.Firmware
		}
		history = append(history, x)
		if since == gapAfter {
			since += gap
		} else {
			since += step
		}
	}
	return history
}

// saveHistories writes to the database itself, in one transaction. The store waits
// for the disk after each snapshot, which takes seconds for this many.
func saveHistories(ctx context.Context, path string, histories [][]model.Snapshot) (err error) {
	db, err := sql.Open("sqlite", path) // the driver is registered by the store
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO snapshots (device_id, taken_at, status, firmware,
			temperature_c, temp_warn_c, temp_crit_c, percentage_used, available_spare_pct, spare_threshold,
			power_on_hours, power_cycles, bytes_written, bytes_read, media_errors, error_log_entries, unsafe_shutdowns,
			reallocated_sectors, reported_uncorrect, pending_sectors, offline_uncorrectable, crc_errors,
			critical_warning, smart_passed, prefail_below_threshold, prefail_ids, prefail_failing_ids)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, history := range histories {
		for _, x := range history {
			m := x.Metrics
			if _, err := insert.ExecContext(ctx, x.DeviceID, x.TakenAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), x.Status, x.Firmware,
				m.TemperatureC, m.TempWarnC, m.TempCritC, m.PercentageUsed, m.AvailableSparePct, m.SpareThreshold,
				m.PowerOnHours, m.PowerCycles, m.BytesWritten, m.BytesRead, m.MediaErrors, m.ErrorLogEntries, m.UnsafeShutdowns,
				m.ReallocatedSectors, m.ReportedUncorrect, m.PendingSectors, m.OfflineUncorrectable, m.CRCErrors,
				m.CriticalWarning, m.SmartPassed, m.PrefailBelowThreshold, ids(m.PrefailIDs), ids(m.PrefailFailingIDs)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ids is the stored form of a list, which is NULL when the list is not known.
func ids(list []int) any {
	if list == nil {
		return nil
	}
	text, _ := json.Marshal(list) // never fails
	return string(text)
}

func alertsOf(id string, s sample, history []model.Snapshot, a scoring.Assessment, first, now time.Time) []alert.Alert {
	out := []alert.Alert{{DeviceID: id, RuleID: "device_new", Severity: alert.Info, State: "resolved",
		Message: "Drive baru terdeteksi", OpenedAt: first, ResolvedAt: first, LastNotifiedAt: first}}
	for _, p := range s.past {
		out = append(out, alert.Alert{DeviceID: id, RuleID: p.rule, Severity: p.severity, State: "resolved", Message: p.message,
			OpenedAt: first.Add(p.opened), ResolvedAt: first.Add(p.ended), LastNotifiedAt: first.Add(p.opened)})
	}
	failed := 0
	for _, x := range slices.Backward(history) {
		if x.Status != "failed" {
			break
		}
		failed++
	}
	active, _ := alert.Evaluate(nil, alert.EvalInput{DeviceID: id, Assessment: a, FailedReads: failed, Now: now})
	for _, x := range active {
		x.OpenedAt = now.Add(-s.opened[x.RuleID])
		x.LastNotifiedAt = x.OpenedAt
		if slices.Contains(s.seen, x.RuleID) {
			x.State = "acknowledged"
		} else if x.Severity == alert.Critical { // reminded every day
			x.LastNotifiedAt = now.Add(-now.Sub(x.OpenedAt) % day)
		}
		out = append(out, x)
	}
	return out
}
