// Package store keeps the drive history in SQLite. It never deletes rows.
//
// Times are stored as fixed width UTC text, so that they sort as strings.
// Unsigned 64 bit values are stored as integers, or as decimal text above
// math.MaxInt64. NULL means unavailable.
package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

type Store struct {
	db       *sql.DB
	alertsMu sync.Mutex // see LockAlerts
}

var now = time.Now

// Open opens or creates the database at path and migrates it.
func Open(path string) (*Store, error) {
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return nil, err
	}
	return openWithMigrations(path, sub)
}

func openWithMigrations(path string, fsys fs.FS) (*Store, error) {
	all, err := loadMigrations(fsys)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	err = migrate(db, path, all)
	if err == nil {
		// Only now: switching to WAL writes to the file.
		err = enableWAL(db)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// enableWAL switches to write-ahead logging. SQLite answers with the mode in
// effect and reports no error when it keeps another one.
func enableWAL(db *sql.DB) error {
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
		return fmt.Errorf("enable WAL: %w", err)
	}
	if mode != "wal" {
		return fmt.Errorf("enable WAL: journal mode stayed %q", mode)
	}
	return nil
}

// dsn is a SQLite URI, so that no character of the path is read as an option.
func dsn(path string) string {
	p := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(path))
	if strings.HasPrefix(p, "//") {
		p = "//" + p // UNC: empty authority
	}
	return "file:" + p + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
}

func (s *Store) Close() error { return s.db.Close() }

// DatabaseID returns the random id that the database got when it was created or
// upgraded. Ids of rows mean nothing in a database with another one.
func (s *Store) DatabaseID() (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM database_identity`).Scan(&id)
	return id, err
}

// UpsertDevice stores the device under its identity key and returns its id.
// An empty field, an "unknown" kind or a nil size never replaces a stored value.
func (s *Store) UpsertDevice(key string, d model.Device) (id string, isNew bool, err error) {
	if d.Kind == "unknown" {
		d.Kind = ""
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()

	err = tx.QueryRow(`SELECT id FROM devices WHERE identity_key = ?`, key).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, isNew = uuid.NewString(), true
	case err != nil:
		return "", false, err
	}
	seen := formatTime(now())
	_, err = tx.Exec(`INSERT INTO devices (id, identity_key, model, serial, firmware, wwn, path, protocol, kind,
			capacity_bytes, rating_tbw, weak_identity, first_seen, last_seen, seen_seq)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (SELECT coalesce(max(seen_seq), 0) + 1 FROM devices))
		ON CONFLICT (identity_key) DO UPDATE SET
			model          = coalesce(nullif(excluded.model, ''), model),
			serial         = coalesce(nullif(excluded.serial, ''), serial),
			firmware       = coalesce(nullif(excluded.firmware, ''), firmware),
			wwn            = coalesce(nullif(excluded.wwn, ''), wwn),
			path           = coalesce(nullif(excluded.path, ''), path),
			protocol       = coalesce(nullif(excluded.protocol, ''), protocol),
			kind           = coalesce(nullif(excluded.kind, ''), kind),
			capacity_bytes = coalesce(excluded.capacity_bytes, capacity_bytes),
			rating_tbw     = coalesce(excluded.rating_tbw, rating_tbw),
			weak_identity  = excluded.weak_identity,
			last_seen      = excluded.last_seen,
			seen_seq       = excluded.seen_seq`,
		id, key, d.Model, d.Serial, d.Firmware, d.WWN, d.Path, d.Protocol, d.Kind,
		nullUint(d.CapacityBytes), nullUint(d.RatingTBWBytes), d.WeakIdentity, seen, seen)
	if err != nil {
		return "", false, fmt.Errorf("upsert device: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return id, isNew, nil
}

// StoredDevice is a device with the identity key its history is stored under.
type StoredDevice struct {
	Key string
	model.Device
}

const deviceColumns = `identity_key, id, model, serial, firmware, wwn, path, protocol, kind,
	capacity_bytes, rating_tbw, weak_identity`

func scanDevice(scan func(...any) error) (StoredDevice, error) {
	var d StoredDevice
	var capacity, rating uint64Value
	if err := scan(&d.Key, &d.ID, &d.Model, &d.Serial, &d.Firmware, &d.WWN, &d.Path, &d.Protocol, &d.Kind,
		&capacity, &rating, &d.WeakIdentity); err != nil {
		return StoredDevice{}, err
	}
	if d.Kind == "" {
		d.Kind = "unknown"
	}
	d.CapacityBytes, d.RatingTBWBytes = capacity.ptr(), rating.ptr()
	return d, nil
}

// FindByPath returns the most recently seen device at path.
func (s *Store) FindByPath(path string) (model.Device, bool, error) {
	if path == "" {
		return model.Device{}, false, nil
	}
	d, err := scanDevice(s.db.QueryRow(`SELECT `+deviceColumns+`
		FROM devices WHERE path = ? ORDER BY seen_seq DESC LIMIT 1`, path).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, false, nil
	}
	if err != nil {
		return model.Device{}, false, err
	}
	return d.Device, true, nil
}

// Devices returns every stored device, most recently seen first.
func (s *Store) Devices() ([]StoredDevice, error) {
	rows, err := s.db.Query(`SELECT ` + deviceColumns + ` FROM devices ORDER BY seen_seq DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []StoredDevice
	for rows.Next() {
		d, err := scanDevice(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const metricColumns = `temperature_c, temp_warn_c, temp_crit_c, percentage_used, available_spare_pct,
	spare_threshold, power_on_hours, power_cycles, bytes_written, bytes_read, media_errors,
	error_log_entries, unsafe_shutdowns, reallocated_sectors, reported_uncorrect, pending_sectors,
	offline_uncorrectable, crc_errors, critical_warning, smart_passed, prefail_below_threshold,
	prefail_ids, prefail_failing_ids`

func metricArgs(m model.Metrics) []any {
	return []any{m.TemperatureC, m.TempWarnC, m.TempCritC, m.PercentageUsed, m.AvailableSparePct,
		m.SpareThreshold, nullUint(m.PowerOnHours), nullUint(m.PowerCycles), nullUint(m.BytesWritten),
		nullUint(m.BytesRead), nullUint(m.MediaErrors), nullUint(m.ErrorLogEntries),
		nullUint(m.UnsafeShutdowns), nullUint(m.ReallocatedSectors), nullUint(m.ReportedUncorrect),
		nullUint(m.PendingSectors), nullUint(m.OfflineUncorrectable), nullUint(m.CRCErrors),
		m.CriticalWarning, m.SmartPassed, m.PrefailBelowThreshold,
		idList(m.PrefailIDs), idList(m.PrefailFailingIDs)}
}

// SaveSnapshot stores a reading and its attributes. The raw report is kept once
// per UTC day and read status, and whenever the health state changed.
func (s *Store) SaveSnapshot(sn model.Snapshot, attrs []model.ATAAttribute, raw []byte) error {
	if sn.TakenAt.IsZero() {
		return errors.New("save snapshot: TakenAt is zero")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	at := formatTime(sn.TakenAt)
	keepRaw := false
	if len(raw) > 0 {
		// Before the insert, so the snapshot is not compared with itself.
		if keepRaw, err = rawDue(tx, sn, at); err != nil {
			return fmt.Errorf("save snapshot: %w", err)
		}
	}

	args := append([]any{sn.DeviceID, at, sn.Status, sn.Firmware}, metricArgs(sn.Metrics)...)
	res, err := tx.Exec(`INSERT INTO snapshots (device_id, taken_at, status, firmware, `+metricColumns+`)
		VALUES (`+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+`)`, args...)
	if err != nil {
		return fmt.Errorf("save snapshot: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for seq, a := range attrs {
		if _, err := tx.Exec(`INSERT INTO ata_attributes
				(snapshot_id, seq, attr_id, name, value, worst, thresh, raw, when_failed, prefail)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, seq, a.ID, a.Name, a.Value, a.Worst, a.Thresh, nullUint(&a.Raw), a.WhenFailed, a.Prefail); err != nil {
			return fmt.Errorf("save attribute %d: %w", a.ID, err)
		}
	}
	if keepRaw {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(raw); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO raw_readings (device_id, taken_at, status, data) VALUES (?, ?, ?, ?)`,
			sn.DeviceID, at, sn.Status, buf.Bytes()); err != nil {
			return fmt.Errorf("save raw reading: %w", err)
		}
	}
	return tx.Commit()
}

// rawDue reports whether this day has no raw report of this status yet, or
// whether a health flag or error counter differs from its last known value. A
// value that is missing now is not a change.
func rawDue(tx *sql.Tx, sn model.Snapshot, at string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM raw_readings
		WHERE device_id = ? AND status = ? AND substr(taken_at, 1, 10) = ?`,
		sn.DeviceID, sn.Status, at[:10]).Scan(&n)
	if err != nil || n == 0 {
		return true, err
	}

	m := sn.Metrics
	differs := func(column string, value any) (bool, error) {
		var same bool
		// column is one of the constants below, never input.
		err := tx.QueryRow(`SELECT `+column+` IS ? FROM snapshots
			WHERE device_id = ? AND `+column+` IS NOT NULL
			ORDER BY id DESC LIMIT 1`, value, sn.DeviceID).Scan(&same)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil // first time the value is known
		}
		return !same, err
	}
	watched := []struct {
		column string
		value  any
		known  bool
	}{
		{"smart_passed", m.SmartPassed, m.SmartPassed != nil},
		{"critical_warning", m.CriticalWarning, m.CriticalWarning != nil},
		{"media_errors", nullUint(m.MediaErrors), m.MediaErrors != nil},
		{"error_log_entries", nullUint(m.ErrorLogEntries), m.ErrorLogEntries != nil},
		{"reallocated_sectors", nullUint(m.ReallocatedSectors), m.ReallocatedSectors != nil},
		{"reported_uncorrect", nullUint(m.ReportedUncorrect), m.ReportedUncorrect != nil},
		{"pending_sectors", nullUint(m.PendingSectors), m.PendingSectors != nil},
		{"offline_uncorrectable", nullUint(m.OfflineUncorrectable), m.OfflineUncorrectable != nil},
		{"crc_errors", nullUint(m.CRCErrors), m.CRCErrors != nil},
	}
	for _, w := range watched {
		if !w.known {
			continue
		}
		if changed, err := differs(w.column, w.value); err != nil || changed {
			return changed, err
		}
	}
	return false, nil
}

// History returns the snapshots of a device taken at or after since, in the order
// they were saved: the clock may have been wrong for some of them. A zero since
// returns all of them.
func (s *Store) History(deviceID string, since time.Time) ([]model.Snapshot, error) {
	from := ""
	if !since.IsZero() {
		from = formatTime(since)
	}
	rows, err := s.db.Query(`SELECT `+snapshotColumns+`
		FROM snapshots WHERE device_id = ? AND taken_at >= ? ORDER BY id`, deviceID, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Snapshot
	for rows.Next() {
		sn, err := scanSnapshot(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

const snapshotColumns = `device_id, taken_at, status, firmware, ` + metricColumns

func scanSnapshot(scan func(...any) error) (model.Snapshot, error) {
	var sn model.Snapshot
	var at string
	var hours, cycles, written, read, media, errlog, unsafe, realloc, reported, pending, offline, crc uint64Value
	m := &sn.Metrics
	if err := scan(&sn.DeviceID, &at, &sn.Status, &sn.Firmware,
		&m.TemperatureC, &m.TempWarnC, &m.TempCritC, &m.PercentageUsed, &m.AvailableSparePct,
		&m.SpareThreshold, &hours, &cycles, &written, &read, &media, &errlog, &unsafe, &realloc,
		&reported, &pending, &offline, &crc,
		&m.CriticalWarning, &m.SmartPassed, &m.PrefailBelowThreshold,
		(*idList)(&m.PrefailIDs), (*idList)(&m.PrefailFailingIDs)); err != nil {
		return model.Snapshot{}, err
	}
	m.PowerOnHours, m.PowerCycles = hours.ptr(), cycles.ptr()
	m.BytesWritten, m.BytesRead = written.ptr(), read.ptr()
	m.MediaErrors, m.ErrorLogEntries, m.UnsafeShutdowns = media.ptr(), errlog.ptr(), unsafe.ptr()
	m.ReallocatedSectors, m.ReportedUncorrect = realloc.ptr(), reported.ptr()
	m.PendingSectors, m.OfflineUncorrectable, m.CRCErrors = pending.ptr(), offline.ptr(), crc.ptr()
	var err error
	sn.TakenAt, err = parseTime(at)
	return sn, err
}

// SaveAssessment appends an assessment to the device's history.
func (s *Store) SaveAssessment(deviceID string, at time.Time, a scoring.Assessment) error {
	reasons, err := json.Marshal(a.Reasons)
	if err != nil {
		return err
	}
	wear, err := json.Marshal(a.Wear)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO assessments
			(device_id, taken_at, score, status, confidence, stale, reasons, wear, ruleset_version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		deviceID, formatTime(at), a.Score, a.Status, a.Confidence, a.Stale,
		string(reasons), string(wear), a.RulesetVersion)
	if err != nil {
		return fmt.Errorf("save assessment: %w", err)
	}
	return nil
}

// ActiveAlerts returns the alerts of a device that are not resolved.
func (s *Store) ActiveAlerts(deviceID string) ([]alert.Alert, error) {
	return s.alerts(`SELECT `+alertColumns+`
		FROM alerts WHERE device_id = ? AND state != 'resolved' ORDER BY id`, deviceID)
}

const alertColumns = `id, device_id, rule_id, severity, state, message, value, ok_streak,
	opened_at, resolved_at, last_notified_at`

func (s *Store) alerts(query string, args ...any) ([]alert.Alert, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []alert.Alert
	for rows.Next() {
		var a alert.Alert
		var value uint64Value
		var opened string
		var resolved, notified sql.NullString
		if err := rows.Scan(&a.ID, &a.DeviceID, &a.RuleID, &a.Severity, &a.State, &a.Message, &value,
			&a.OKStreak, &opened, &resolved, &notified); err != nil {
			return nil, err
		}
		a.Value = value.v
		if a.OpenedAt, err = parseTime(opened); err != nil {
			return nil, err
		}
		if resolved.Valid {
			if a.ResolvedAt, err = parseTime(resolved.String); err != nil {
				return nil, err
			}
		}
		if notified.Valid {
			if a.LastNotifiedAt, err = parseTime(notified.String); err != nil {
				return nil, err
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveAlert inserts the alert and sets its ID when ID is 0, and updates it
// otherwise. An update leaves the device and rule unchanged.
func (s *Store) SaveAlert(a *alert.Alert) error {
	id, err := saveAlert(s.db, *a)
	if err != nil {
		return err
	}
	a.ID = id
	return nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// saveAlert is SaveAlert on a database or a transaction. It returns the ID.
func saveAlert(db execer, a alert.Alert) (int64, error) {
	args := []any{a.Severity, a.State, a.Message, nullUint(&a.Value), a.OKStreak,
		formatTime(a.OpenedAt), nullTime(a.ResolvedAt), nullTime(a.LastNotifiedAt)}
	if a.ID == 0 {
		res, err := db.Exec(`INSERT INTO alerts (severity, state, message, value, ok_streak,
				opened_at, resolved_at, last_notified_at, device_id, rule_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, append(args, a.DeviceID, a.RuleID)...)
		if err != nil {
			return 0, fmt.Errorf("insert alert: %w", err)
		}
		return res.LastInsertId()
	}
	res, err := db.Exec(`UPDATE alerts SET severity = ?, state = ?, message = ?, value = ?, ok_streak = ?,
			opened_at = ?, resolved_at = ?, last_notified_at = ?
		WHERE id = ?`, append(args, a.ID)...)
	if err != nil {
		return 0, fmt.Errorf("update alert: %w", err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = fmt.Errorf("update alert: no alert with id %d", a.ID)
	}
	return a.ID, err
}

// RecordDelivery logs one attempt to send an alert over a channel.
func (s *Store) RecordDelivery(alertID int64, channel string, ok bool, attempt int, at time.Time) error {
	_, err := s.db.Exec(`INSERT INTO deliveries (alert_id, channel, ok, attempt, at) VALUES (?, ?, ?, ?, ?)`,
		alertID, channel, ok, attempt, formatTime(at))
	if err != nil {
		return fmt.Errorf("record delivery: %w", err)
	}
	return nil
}

const timeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func parseTime(s string) (time.Time, error) { return time.Parse(timeLayout, s) }

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return formatTime(t)
}

// nullUint is the stored form of an optional unsigned value.
func nullUint(p *uint64) driver.Value {
	switch {
	case p == nil:
		return nil
	case *p > math.MaxInt64:
		return strconv.FormatUint(*p, 10)
	}
	return int64(*p)
}

// uint64Value scans what nullUint stored.
type uint64Value struct {
	v     uint64
	valid bool
}

func (u *uint64Value) Scan(src any) error {
	*u = uint64Value{}
	switch x := src.(type) {
	case nil:
		return nil
	case int64:
		if x < 0 {
			return fmt.Errorf("negative value %d in an unsigned column", x)
		}
		u.v = uint64(x)
	case string:
		v, err := strconv.ParseUint(x, 10, 64)
		if err != nil {
			return err
		}
		u.v = v
	default:
		return fmt.Errorf("unexpected %T in an unsigned column", src)
	}
	u.valid = true
	return nil
}

func (u uint64Value) ptr() *uint64 {
	if !u.valid {
		return nil
	}
	return &u.v
}

// idList is stored as a JSON array, so that an empty list differs from nil.
type idList []int

func (l idList) Value() (driver.Value, error) {
	if l == nil {
		return nil, nil
	}
	b, err := json.Marshal([]int(l))
	return string(b), err
}

func (l *idList) Scan(src any) error {
	*l = nil
	switch x := src.(type) {
	case nil:
		return nil
	case string:
		return json.Unmarshal([]byte(x), (*[]int)(l))
	}
	return fmt.Errorf("unexpected %T in an ID list column", src)
}
