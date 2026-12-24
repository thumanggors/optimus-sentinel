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
	// How long an alert that could not be stored is not sent again.
	repeatDirect = 24 * time.Hour
	// How long a drive that vanished from the scan still counts as failing.
	absentWindow = 7 * 24 * time.Hour
	// Name under which deliveries are recorded and queued.
	channel = "webhook"
)

// ErrScan matches the error of a run in which the drives could not be listed.
var ErrScan = errors.New("pemindaian drive gagal")

var (
	errAbsent     = errors.New("drive tidak muncul saat pemindaian")
	errNoIdentity = errors.New("laporan smartctl tidak memuat model, serial, atau WWN")
)

// Notifier sends one alert and returns the number of attempts it made.
type Notifier interface {
	Send(ctx context.Context, a alert.Alert, d model.Device) (int, error)
}

// directTimeout limits the sending of alerts that could not be queued.
var directTimeout = 10 * time.Second

type App struct {
	Collector collector.Collector
	Store     *store.Store     // nil = no database: assess only, send only critical alerts
	Notifier  Notifier         // nil = alerts are only stored
	Now       func() time.Time // nil = time.Now
	// OnRepeat, if set, receives each scanned name that was already read in this
	// run. smartctl gets only the name, so it would read the same drive again.
	OnRepeat func(name string)
	// OnReports, if set, receives the reports before alerts are delivered,
	// because delivery can block for a long time.
	OnReports func([]DeviceReport)
	// Channels, if not empty, are the outbox channels in which alerts are queued
	// instead of being sent. The Notifier then only gets the critical alerts that
	// could not be stored. It may be changed between runs.
	Channels []string
	Assess   func(scoring.Input) scoring.Assessment // nil = scoring.Assess

	// The last alerts that sendDirect got through. They are not in the database, so
	// every run raises them again.
	direct map[directKey]directSend
}

// directKey names a rule of a drive: by ID, or by path and serial without one,
// because another drive may take over the path.
type directKey struct{ id, path, serial, rule string }

type directSend struct {
	at       time.Time
	severity alert.Severity
	value    uint64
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
	stored model.Device // as last stored; no ID = unknown drive
}

type outgoing struct {
	alert  alert.Alert
	device model.Device
}

// RunOnce reads every drive once, stores and assesses the readings, and then
// delivers the alerts that were not queued. A failure of one drive, even a panic,
// is in its report. The returned error covers the run itself and failed
// deliveries. There are reports with it unless ctx was cancelled: a failing
// database must not hide a failing drive, and when the scan fails, the known
// drives count as unreadable.
func (a *App) RunOnce(ctx context.Context) ([]DeviceReport, error) {
	refs, scanErr := a.Collector.Scan(ctx)
	absent := errAbsent
	if scanErr != nil {
		scanErr = fmt.Errorf("%w: %w", ErrScan, scanErr)
		if ctx.Err() != nil {
			return nil, scanErr
		}
		refs, absent = nil, scanErr
	}
	readings, err := a.readAll(ctx, refs)
	if err != nil {
		return nil, err
	}
	devices, seen, storeErr := a.match(readings)

	now := a.now()
	var reports []DeviceReport
	var queue []outgoing
	for _, r := range readings {
		report, send := a.processSafely(r, now)
		reports = append(reports, report)
		queue = append(queue, send...)
	}
	for _, d := range devices {
		if seen[d.ID] {
			continue
		}
		due, err := a.absentDue(d.ID, now)
		if err != nil {
			reports = append(reports, DeviceReport{Device: d.Device, Status: "failed", Err: err})
			continue
		}
		if due {
			report, send := a.processSafely(&reading{path: d.Path, status: "failed", err: absent, stored: d.Device}, now)
			reports = append(reports, report)
			queue = append(queue, send...)
		}
	}

	// Without a scan, an empty list does not mean that there are no drives.
	if a.OnReports != nil && (scanErr == nil || len(reports) > 0) {
		a.OnReports(reports)
	}
	send := a.deliver
	if len(a.Channels) > 0 {
		send = a.sendDirect
	}
	return reports, errors.Join(scanErr, storeErr, a.queueUnsent(now), send(ctx, queue))
}

// queueUnsent queues the open alerts that the webhook never got, because they were
// raised before there was one. It runs after the alerts of this run were queued.
func (a *App) queueUnsent(now time.Time) error {
	if a.Store == nil || !slices.Contains(a.Channels, channel) {
		return nil
	}
	defer a.Store.LockAlerts()()
	return a.Store.QueueUnsent(now)
}

// match finds the stored devices that the readings belong to. If the database
// fails, every reading is of an unknown drive and no stored device is returned.
func (a *App) match(readings []*reading) (devices []store.StoredDevice, seen map[string]bool, err error) {
	if a.Store != nil {
		if devices, err = a.Store.Devices(); err == nil {
			seen, err = a.identify(readings, devices)
		}
		if err == nil {
			return devices, seen, nil
		}
		err = fmt.Errorf("daftar drive tidak bisa dibaca dari database: %w", err)
	}
	for _, r := range readings {
		r.key, r.stored = "", model.Device{Path: r.path}
	}
	return nil, nil, err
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
			if a.OnRepeat != nil {
				a.OnRepeat(ref.Name)
			}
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
			if d.Key == r.key {
				r.stored = d.Device
			}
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

// absentDue reports whether a drive that the scan did not find is still
// processed: until it has been reported as unreadable, and after that for
// absentWindow since it was last seen.
func (a *App) absentDue(id string, now time.Time) (bool, error) {
	active, err := a.Store.ActiveAlerts(id)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(active, func(x alert.Alert) bool { return x.RuleID == alert.UnreadableRule }) {
		return true, nil
	}
	history, err := a.Store.History(id, time.Time{})
	if err != nil {
		return false, err
	}
	for i, s := range slices.Backward(history) {
		if s.Status == "failed" {
			continue
		}
		// With a clock that was ahead, the samples after it tell the time better.
		at := s.TakenAt
		for _, later := range history[i+1:] {
			if at.After(now) {
				at = later.TakenAt
			}
		}
		return !at.Before(now.Add(-absentWindow)), nil
	}
	return false, nil
}

// processSafely is process, but a panic ends up in the report, so that one odd
// drive does not keep the others from being assessed.
func (a *App) processSafely(r *reading, now time.Time) (report DeviceReport, send []outgoing) {
	err := Safely(func() error {
		report, send = a.process(r, now)
		return nil
	})
	if err != nil {
		report = DeviceReport{Device: r.stored, Status: r.status, Err: errors.Join(r.err, err)}
		report.Device.Path = r.path
	}
	return report, send
}

// process stores and assesses one reading and returns the alerts to send. A
// storage error is added to the report and does not stop the remaining steps.
func (a *App) process(r *reading, now time.Time) (DeviceReport, []outgoing) {
	report := DeviceReport{Device: r.stored, Status: r.status, Err: r.err}
	fail := func(err error) {
		if err != nil {
			report.Err = errors.Join(report.Err, err)
		}
	}

	isNew := false
	if r.status == "ok" {
		var err error
		report.Device, isNew, err = a.saveDevice(r)
		fail(err)
	}
	id := report.Device.ID
	// A sleeping drive that is known is not an error.
	if r.status == "standby" && id != "" {
		report.Err = nil
	}

	// Without all of the history, the current reading is judged alone.
	var history []model.Snapshot
	partial := id == ""
	if id != "" {
		var err error
		if history, err = a.Store.History(id, time.Time{}); err != nil {
			fail(err)
			history, partial = nil, true
		}
	}
	snapshot := model.Snapshot{DeviceID: id, Firmware: r.parsed.Device.Firmware, TakenAt: now.UTC(),
		Status: r.status, Metrics: r.parsed.Metrics}
	firmwareChanged := r.status == "ok" && firmwareDiffers(history, snapshot.Firmware)
	history = append(history, snapshot)
	if id != "" {
		fail(a.Store.SaveSnapshot(snapshot, r.parsed.Attributes, r.raw))
	}

	assess := a.Assess
	if assess == nil {
		assess = scoring.Assess
	}
	report.Assessment = assess(scoring.Input{Device: report.Device, History: history, Now: now})
	if r.status == "standby" {
		if len(a.Channels) == 0 || id == "" {
			return report, nil
		}
		// Nothing new is known, but a failing drive must not fall silent by sleeping.
		queue, err := a.updateAlerts(report.Device, now, func(active []alert.Alert, _ bool) (changed, notify []alert.Alert) {
			due := alert.Remind(active, now)
			return due, due
		})
		fail(err)
		return report, queue
	}
	if !partial {
		fail(a.Store.SaveAssessment(id, now, report.Assessment))
	}

	queue, err := a.updateAlerts(report.Device, now, func(active []alert.Alert, unread bool) (changed, notify []alert.Alert) {
		return alert.Evaluate(active, alert.EvalInput{
			DeviceID: id, Assessment: report.Assessment, FailedReads: failedReads(history),
			NewDevice: isNew, FirmwareChanged: firmwareChanged, Partial: partial || unread, Now: now,
		})
	})
	fail(err)
	return report, queue
}

// updateAlerts saves what next makes of the active alerts of a drive, and returns
// the alerts that are left to send. unread means that they could not be read.
// Nobody can acknowledge an alert in between: the save would undo it.
func (a *App) updateAlerts(d model.Device, now time.Time,
	next func(active []alert.Alert, unread bool) (changed, notify []alert.Alert)) ([]outgoing, error) {
	var active []alert.Alert
	var readErr error
	if d.ID != "" {
		defer a.Store.LockAlerts()()
		if active, readErr = a.Store.ActiveAlerts(d.ID); readErr != nil {
			active = nil
		}
	}
	changed, notify := next(active, readErr != nil)
	queue, err := a.saveAlerts(d, changed, notify, now)
	return queue, errors.Join(readErr, err)
}

// saveAlerts stores the changed alerts of a drive, and queues those in notify if
// there are Channels. It returns the alerts that are left to send.
func (a *App) saveAlerts(d model.Device, changed, notify []alert.Alert, now time.Time) ([]outgoing, error) {
	var errs []error
	savedID := map[string]int64{} // by rule
	for i := range changed {
		if d.ID == "" {
			break
		}
		x := &changed[i]
		var err error
		if len(a.Channels) > 0 && slices.ContainsFunc(notify, func(n alert.Alert) bool { return n.RuleID == x.RuleID }) {
			err = a.Store.SaveAlertAndQueue(x, a.Channels, now)
		} else {
			err = a.Store.SaveAlert(x)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		savedID[x.RuleID] = x.ID
	}
	var queue []outgoing
	for _, n := range notify {
		saved, ok := savedID[n.RuleID]
		if ok && len(a.Channels) > 0 {
			continue // queued
		}
		if ok {
			n.ID = saved
		}
		// An unsaved alert is raised again in the next run, so only a critical one
		// is worth sending. The one-time events device_new and
		// firmware_changed are lost, and only the error in the report tells of it.
		if ok || n.Severity == alert.Critical {
			queue = append(queue, outgoing{n, d})
		}
	}
	return queue, errors.Join(errs...)
}

// saveDevice stores the drive of a successful reading and returns it as stored.
// If that fails, it returns the drive as read, with the ID and rating of the
// stored device it belongs to, if any, so that its history can still be used.
func (a *App) saveDevice(r *reading) (d model.Device, isNew bool, err error) {
	d = r.parsed.Device
	d.ID, d.RatingTBWBytes = r.stored.ID, r.stored.RatingTBWBytes
	if d.Kind == "unknown" && r.stored.ID != "" {
		d.Kind = r.stored.Kind
	}
	if d.Protocol == "" {
		d.Protocol = r.stored.Protocol
	}
	if r.key == "" {
		return d, false, nil // no database
	}
	id, isNew, err := a.Store.UpsertDevice(r.key, r.parsed.Device)
	if err != nil {
		return d, false, err
	}
	d.ID = id
	stored, ok, err := a.Store.FindByPath(r.path)
	if err != nil || !ok || stored.ID != id {
		return d, isNew, err
	}
	return stored, isNew, nil
}

// failedReads counts the latest consecutive failures. Standby says nothing
// about whether the drive can be read, so it is skipped. A successful read
// without any key metric is a failure if the drive has reported some before.
func failedReads(history []model.Snapshot) int {
	failed, empty := 0, 0
	for _, s := range slices.Backward(history) {
		switch {
		case s.Status == "failed":
			failed++
		case s.Status == "ok" && scoring.ReportsKeyMetrics(s.Metrics):
			return failed + empty
		case s.Status == "ok":
			empty++
		}
	}
	// It never had key metrics, so every successful read is a full one.
	failed = 0
	for _, s := range slices.Backward(history) {
		if s.Status == "ok" {
			break
		}
		if s.Status == "failed" {
			failed++
		}
	}
	return failed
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
		if o.alert.ID == 0 {
			continue // not in the database
		}
		if err := a.Store.RecordDelivery(o.alert.ID, channel, err == nil, attempts, a.now()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sendDirect sends the alerts that could not be queued, all at once so that a
// slow answer to one does not use up the time of the others. It returns after
// directTimeout even if the notifier does not. What was sent within repeatDirect
// is left out unless it got worse.
func (a *App) sendDirect(ctx context.Context, queue []outgoing) error {
	now := a.now()
	queue = slices.DeleteFunc(queue, func(o outgoing) bool {
		last, ok := a.direct[keyOf(o)]
		return ok && now.Sub(last.at).Abs() < repeatDirect && o.alert.Severity <= last.severity && o.alert.Value <= last.value
	})
	if a.Notifier == nil {
		var errs []error
		for _, o := range queue {
			errs = append(errs, fmt.Errorf("alert %s untuk %s tidak bisa disimpan dan tidak ada webhook untuk mengirimnya", o.alert.RuleID, o.device.Path))
		}
		return errors.Join(errs...)
	}
	ctx, cancel := context.WithTimeout(ctx, directTimeout)
	defer cancel()
	notifier := a.Notifier
	results := make([]chan error, len(queue))
	for i, o := range queue {
		result := make(chan error, 1)
		results[i] = result
		go func() {
			_, err := notifier.Send(ctx, o.alert, o.device)
			result <- err
		}()
	}
	var errs []error
	for i, o := range queue {
		var err error
		select {
		case err = <-results[i]:
		case <-ctx.Done():
			select {
			case err = <-results[i]: // it was sent just in time
			default:
				err = ctx.Err()
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("alert %s untuk %s tidak terkirim: %w", o.alert.RuleID, o.device.Path, err))
			continue
		}
		if a.direct == nil {
			a.direct = map[directKey]directSend{}
		}
		a.direct[keyOf(o)] = directSend{now, o.alert.Severity, o.alert.Value}
	}
	return errors.Join(errs...)
}

func keyOf(o outgoing) directKey {
	if o.device.ID != "" {
		return directKey{id: o.device.ID, rule: o.alert.RuleID}
	}
	return directKey{path: o.device.Path, serial: o.device.Serial, rule: o.alert.RuleID}
}
