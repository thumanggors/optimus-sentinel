// Package app runs the monitoring pipeline: read, store, assess, alert.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/normalize"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

const (
	// How long a drive that vanished from the scan still counts as failing.
	absentWindow = 7 * 24 * time.Hour
	// Name under which deliveries are recorded.
	channel = "webhook"
)

var (
	errAbsent     = errors.New("drive tidak muncul saat pemindaian")
	errNoIdentity = errors.New("laporan smartctl tidak memuat model, serial, atau WWN")
)

// Notifier sends one alert and returns the number of attempts it made.
type Notifier interface {
	Send(ctx context.Context, a alert.Alert, d model.Device) (int, error)
}

type App struct {
	Collector collector.Collector
	Store     *store.Store
	Notifier  Notifier         // nil = alerts are only stored
	Now       func() time.Time // nil = time.Now
	// OnReports, if set, receives the reports before alerts are delivered,
	// because delivery can block for a long time.
	OnReports func([]DeviceReport)
}

// DeviceReport is the result for one drive. Device has no ID when the drive
// could not be read and nothing is stored for its path.
type DeviceReport struct {
	Device     model.Device
	Status     model.ReadStatus
	Assessment scoring.Assessment
	Err        error
}

// reading is one attempt to read a drive, and the device it belongs to.
type reading struct {
	path   string
	status model.ReadStatus
	err    error
	parsed normalize.Result // status "ok" only
	raw    []byte

	key    string       // status "ok" only
	stored model.Device // other statuses; no ID = unknown drive
}

type outgoing struct {
	alert  alert.Alert
	device model.Device
}

// RunOnce reads every drive once, stores and assesses the readings, and then
// delivers the alerts. A failure of one drive is in its report. The returned
// error covers the run itself and failed deliveries; in the latter case the
// reports are returned with it.
func (a *App) RunOnce(ctx context.Context) ([]DeviceReport, error) {
	refs, err := a.Collector.Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("pemindaian drive gagal: %w", err)
	}
	readings, err := a.readAll(ctx, refs)
	if err != nil {
		return nil, err
	}
	devices, err := a.Store.Devices()
	if err != nil {
		return nil, fmt.Errorf("daftar drive tidak bisa dibaca dari database: %w", err)
	}
	seen, err := a.identify(readings, devices)
	if err != nil {
		return nil, fmt.Errorf("identitas drive tidak bisa dibaca dari database: %w", err)
	}

	now := a.now()
	var reports []DeviceReport
	var queue []outgoing
	for _, r := range readings {
		report, send := a.process(r, now)
		reports = append(reports, report)
		queue = append(queue, send...)
	}
	for _, d := range devices {
		if seen[d.ID] {
			continue
		}
		recent, err := a.readWithin(d.ID, now.Add(-absentWindow))
		if err != nil {
			reports = append(reports, DeviceReport{Device: d.Device, Status: "failed", Err: err})
			continue
		}
		if recent {
			report, send := a.process(&reading{path: d.Path, status: "failed", err: errAbsent, stored: d.Device}, now)
			reports = append(reports, report)
			queue = append(queue, send...)
		}
	}

	if a.OnReports != nil {
		a.OnReports(reports)
	}
	return reports, a.deliver(ctx, queue)
}

func (a *App) now() time.Time {
	if a.Now == nil {
		return time.Now()
	}
	return a.Now()
}

// readAll reads the drives one by one. It fails only when ctx is cancelled:
// readings cut short by that say nothing about the drives.
func (a *App) readAll(ctx context.Context, refs []collector.DeviceRef) ([]*reading, error) {
	var out []*reading
	done := map[string]bool{}
	for _, ref := range refs {
		if done[ref.Name] {
			continue
		}
		done[ref.Name] = true

		r := &reading{path: ref.Name, status: "ok"}
		got, err := a.Collector.Read(ctx, ref)
		if ctx.Err() != nil {
			return nil, fmt.Errorf("dibatalkan sebelum semua drive terbaca: %w", ctx.Err())
		}
		if err == nil {
			r.raw = got.JSON
			r.parsed, err = normalize.Parse(got.JSON)
		}
		d := &r.parsed.Device
		d.Model, d.Serial, d.WWN = strings.TrimSpace(d.Model), strings.TrimSpace(d.Serial), strings.TrimSpace(d.WWN)
		d.Path = ref.Name
		if err == nil && d.Model == "" && d.Serial == "" && d.WWN == "" {
			err = errNoIdentity
		}
		switch {
		case errors.Is(err, collector.ErrStandby):
			r.status, r.err = "standby", err
		case err != nil:
			r.status, r.err = "failed", err
		}
		out = append(out, r)
	}
	return out, nil
}

// identify decides which stored device, or which key for a new one, each
// reading belongs to. It returns the IDs of the stored devices that were found.
//
// A drive that was read keeps the history of the device stored at its path, or
// of the one with its WWN; only then does the computed key decide.
func (a *App) identify(readings []*reading, devices []store.StoredDevice) (seen map[string]bool, err error) {
	seen = map[string]bool{}
	keyOf := map[string]string{} // by device ID
	for _, d := range devices {
		keyOf[d.ID] = d.Key
	}
	claim := func(r *reading, id string) {
		r.key, seen[id] = keyOf[id], true
	}

	atPath := map[string]model.Device{}
	for _, r := range readings {
		d, ok, err := a.Store.FindByPath(r.path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		atPath[r.path] = d
		p := r.parsed.Device
		if r.status == "ok" && sameSerial(p, d) && !otherWWN(p, d) {
			claim(r, d.ID)
		}
	}
	for _, r := range readings {
		p := r.parsed.Device
		if r.status != "ok" || r.key != "" || p.WWN == "" {
			continue
		}
		var match []string
		for _, d := range devices {
			if !seen[d.ID] && sameSerial(p, d.Device) && d.WWN == p.WWN {
				match = append(match, d.ID)
			}
		}
		if len(match) == 1 {
			claim(r, match[0])
		}
	}

	// A stored device found above has moved, so whatever fails at its old path
	// is another drive.
	var group []model.Device
	for _, r := range readings {
		if r.status == "ok" {
			group = append(group, r.parsed.Device)
			continue
		}
		r.stored = model.Device{Path: r.path}
		if d, ok := atPath[r.path]; ok && !seen[d.ID] {
			r.stored, seen[d.ID] = d, true
			group = append(group, d)
		}
	}

	keys, weak := model.IdentityKeys(group)
	i := -1
	newKeys := map[string]bool{}
	for _, r := range readings {
		if r.status != "ok" && r.stored.ID == "" {
			continue
		}
		i++
		if r.status != "ok" {
			continue
		}
		p := &r.parsed.Device
		if r.key == "" {
			r.key = freeKey(*p, keys[i], devices, seen, newKeys)
			newKeys[r.key] = true
			for _, d := range devices {
				if d.Key == r.key {
					seen[d.ID] = true
				}
			}
		}
		p.WeakIdentity = weak[i]
		for _, d := range devices {
			// A serial that another stored drive also has is not unique.
			if p.Serial != "" && d.Key != r.key && sameSerial(*p, d.Device) {
				p.WeakIdentity = true
			}
		}
	}
	return seen, nil
}

// freeKey returns the computed key unless its history belongs to another drive
// with the same serial.
func freeKey(p model.Device, key string, devices []store.StoredDevice, seen, newKeys map[string]bool) string {
	taken := func(key string) bool {
		if newKeys[key] {
			return true
		}
		for _, d := range devices {
			if d.Key == key {
				return seen[d.ID] || otherWWN(p, d.Device)
			}
		}
		return false
	}
	alone, _ := model.IdentityKeys([]model.Device{p})
	if bare := alone[0]; key == bare {
		// A suffixed key shows that the serial has had a twin, so this drive
		// may be either of them.
		twin := taken(bare)
		for _, d := range devices {
			if p.Serial != "" && sameSerial(p, d.Device) && d.Key != bare {
				twin = true
			}
		}
		if twin && p.WWN != "" {
			key = bare + "|wwn:" + p.WWN
		} else if twin {
			key = bare + "|" + p.Path
		}
	}
	for taken(key) {
		key += "|" + p.Path
	}
	return key
}

func sameSerial(a, b model.Device) bool {
	return a.Model == b.Model && a.Serial == b.Serial
}

// otherWWN reports whether the WWNs prove that a and b are different drives.
func otherWWN(a, b model.Device) bool {
	return a.WWN != "" && b.WWN != "" && a.WWN != b.WWN
}

func (a *App) readWithin(id string, since time.Time) (bool, error) {
	h, err := a.Store.History(id, since)
	if err != nil {
		return false, err
	}
	for _, s := range h {
		if s.Status == "ok" {
			return true, nil
		}
	}
	return false, nil
}

// process stores and assesses one reading and returns the alerts to deliver. A
// storage error is added to the report and does not stop the remaining steps.
func (a *App) process(r *reading, now time.Time) (DeviceReport, []outgoing) {
	report := DeviceReport{Device: r.stored, Status: r.status, Err: r.err}
	fail := func(err error) {
		if err != nil {
			report.Err = errors.Join(report.Err, err)
		}
	}
	unknown := scoring.Assess(scoring.Input{Now: now})

	isNew := false
	if r.status == "ok" {
		id, created, err := a.Store.UpsertDevice(r.key, r.parsed.Device)
		if err != nil {
			report.Device, report.Assessment = r.parsed.Device, unknown
			fail(err)
			return report, nil
		}
		isNew = created
		// Read back for the values that only the store has, such as the rating.
		stored, ok, err := a.Store.FindByPath(r.path)
		if err != nil || !ok || stored.ID != id {
			fail(err)
			stored = r.parsed.Device
			stored.ID = id
		}
		report.Device = stored
	}
	if report.Device.ID == "" {
		report.Assessment = unknown
		return report, nil
	}
	// A sleeping drive that is known is not an error.
	if r.status == "standby" {
		report.Err = nil
	}

	id := report.Device.ID
	history, historyErr := a.Store.History(id, time.Time{})
	snapshot := model.Snapshot{DeviceID: id, Firmware: r.parsed.Device.Firmware, TakenAt: now.UTC(),
		Status: r.status, Metrics: r.parsed.Metrics}
	firmwareChanged := r.status == "ok" && firmwareDiffers(history, snapshot.Firmware)
	fail(a.Store.SaveSnapshot(snapshot, r.parsed.Attributes, r.raw))
	if historyErr != nil {
		// Judging by part of the history could resolve an alert that still holds.
		fail(historyErr)
		report.Assessment = unknown
		return report, nil
	}
	history = append(history, snapshot)

	report.Assessment = scoring.Assess(scoring.Input{Device: report.Device, History: history, Now: now})
	if r.status == "standby" {
		return report, nil
	}
	fail(a.Store.SaveAssessment(id, now, report.Assessment))

	active, err := a.Store.ActiveAlerts(id)
	if err != nil {
		// Without them every alert would look new.
		fail(err)
		return report, nil
	}
	changed, notify := alert.Evaluate(active, alert.EvalInput{
		DeviceID: id, Assessment: report.Assessment, FailedReads: failedReads(history),
		NewDevice: isNew, FirmwareChanged: firmwareChanged, Now: now,
	})
	savedID := map[string]int64{} // by rule
	for i := range changed {
		if err := a.Store.SaveAlert(&changed[i]); err != nil {
			fail(err)
			continue
		}
		savedID[changed[i].RuleID] = changed[i].ID
	}
	var queue []outgoing
	for _, n := range notify {
		// An alert that was not saved has no ID to record a delivery under. A
		// condition that persists is raised again in the next run; the one-time
		// events device_new and firmware_changed are lost, and only the storage
		// error in the report tells of it.
		if saved, ok := savedID[n.RuleID]; ok {
			n.ID = saved
			queue = append(queue, outgoing{n, report.Device})
		}
	}
	return report, queue
}

// failedReads counts the latest consecutive failures. Standby says nothing
// about whether the drive can be read, so it is skipped.
func failedReads(history []model.Snapshot) int {
	n := 0
	for i := len(history) - 1; i >= 0 && history[i].Status != "ok"; i-- {
		if history[i].Status == "failed" {
			n++
		}
	}
	return n
}

// firmwareDiffers compares firmware with the last successful snapshot. An
// unknown version on either side is not a change.
func firmwareDiffers(history []model.Snapshot, firmware string) bool {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Status == "ok" {
			return firmware != "" && history[i].Firmware != "" && history[i].Firmware != firmware
		}
	}
	return false
}

// deliver sends the alerts one by one, the most severe first because retries can
// hold up the rest, and returns the failures joined.
func (a *App) deliver(ctx context.Context, queue []outgoing) error {
	if a.Notifier == nil {
		return nil
	}
	slices.SortStableFunc(queue, func(x, y outgoing) int { return cmp.Compare(y.alert.Severity, x.alert.Severity) })
	var errs []error
	for _, o := range queue {
		attempts, err := a.Notifier.Send(ctx, o.alert, o.device)
		if err != nil {
			errs = append(errs, fmt.Errorf("alert %s untuk %s tidak terkirim: %w", o.alert.RuleID, o.device.Path, err))
		}
		if err := a.Store.RecordDelivery(o.alert.ID, channel, err == nil, attempts, a.now()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
