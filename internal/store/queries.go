package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

var (
	ErrAlertNotFound = errors.New("alert tidak ditemukan")
	ErrAlertNotOpen  = errors.New("alert tidak berstatus open")
)

// LockAlerts keeps alerts from being acknowledged until unlock is called. Whoever
// reads alerts and later saves them from what was read must hold it throughout.
func (s *Store) LockAlerts() (unlock func()) {
	s.alertsMu.Lock()
	return s.alertsMu.Unlock
}

// AcknowledgeAlert marks an open alert as acknowledged. Otherwise it returns
// ErrAlertNotFound or ErrAlertNotOpen.
func (s *Store) AcknowledgeAlert(id int64) error {
	defer s.LockAlerts()()
	res, err := s.db.Exec(`UPDATE alerts SET state = 'acknowledged' WHERE id = ? AND state = 'open'`, id)
	if err != nil {
		return fmt.Errorf("acknowledge alert: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM alerts WHERE id = ?)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("acknowledge alert: %w", err)
	}
	if !exists {
		return ErrAlertNotFound
	}
	return ErrAlertNotOpen
}

// AlertFilter selects alerts. A zero State or Severity matches all of them.
type AlertFilter struct {
	State    alert.State
	Severity alert.Severity
	Limit    int
}

// Alerts returns the matching alerts of all devices, newest first.
func (s *Store) Alerts(f AlertFilter) ([]alert.Alert, error) {
	return s.alerts(`SELECT `+alertColumns+` FROM alerts
		WHERE (?1 = '' OR state = ?1) AND (?2 = 0 OR severity = ?2)
		ORDER BY id DESC LIMIT ?3`, f.State, f.Severity, f.Limit)
}

// SetRating stores the TBW rating of a device in bytes, or removes it when
// rating is nil. It reports whether the device exists.
func (s *Store) SetRating(deviceID string, rating *uint64) (bool, error) {
	res, err := s.db.Exec(`UPDATE devices SET rating_tbw = ? WHERE id = ?`, nullUint(rating), deviceID)
	if err != nil {
		return false, fmt.Errorf("set rating: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// LatestAssessment returns the assessment of a device that was saved last. Its
// Clear is not stored and therefore nil.
func (s *Store) LatestAssessment(deviceID string) (a scoring.Assessment, at time.Time, ok bool, err error) {
	var takenAt, reasons, wear string
	err = s.db.QueryRow(`SELECT taken_at, score, status, confidence, stale, reasons, wear, ruleset_version
		FROM assessments WHERE device_id = ? ORDER BY id DESC LIMIT 1`, deviceID).
		Scan(&takenAt, &a.Score, &a.Status, &a.Confidence, &a.Stale, &reasons, &wear, &a.RulesetVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return scoring.Assessment{}, time.Time{}, false, nil
	}
	if err == nil {
		at, err = parseTime(takenAt)
	}
	if err == nil {
		err = json.Unmarshal([]byte(reasons), &a.Reasons)
	}
	if err == nil {
		err = json.Unmarshal([]byte(wear), &a.Wear)
	}
	if err != nil {
		return scoring.Assessment{}, time.Time{}, false, fmt.Errorf("latest assessment: %w", err)
	}
	return a, at, true, nil
}

// LatestSnapshots returns the snapshot of a device that was saved last, and the
// last one that was read successfully. Each is nil if there is none.
func (s *Store) LatestSnapshots(deviceID string) (read, last *model.Snapshot, err error) {
	latest := func(condition string) (*model.Snapshot, error) {
		sn, err := scanSnapshot(s.db.QueryRow(`SELECT `+snapshotColumns+` FROM snapshots
			WHERE device_id = ? `+condition+` ORDER BY id DESC LIMIT 1`, deviceID).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("latest snapshot: %w", err)
		}
		return &sn, nil
	}
	if last, err = latest(""); err != nil || last == nil || last.Status == "ok" {
		return last, last, err
	}
	read, err = latest("AND status = 'ok'")
	return read, last, err
}

// ReportedTemperatureLimits returns the temperature limits that a device reported
// last, each nil if it never did. A later reading may lack them.
func (s *Store) ReportedTemperatureLimits(deviceID string) (warn, crit *int, err error) {
	for column, limit := range map[string]**int{"temp_warn_c": &warn, "temp_crit_c": &crit} {
		err := s.db.QueryRow(`SELECT `+column+` FROM snapshots
			WHERE device_id = ? AND status = 'ok' AND `+column+` IS NOT NULL ORDER BY id DESC LIMIT 1`, deviceID).Scan(limit)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, fmt.Errorf("temperature limits: %w", err)
		}
	}
	return warn, crit, nil
}

// Sampled returns at most limit snapshots of a device taken from since to until,
// in the order of their time. The period is divided into limit equal parts, and
// each gives its last successful reading, or its last snapshot if none was
// successful. A zero since or until stands for the first or last snapshot.
func (s *Store) Sampled(ctx context.Context, deviceID string, since, until time.Time, limit int) ([]model.Snapshot, error) {
	var first, last sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT min(taken_at), max(taken_at) FROM snapshots WHERE device_id = ?`, deviceID).
		Scan(&first, &last)
	if err != nil || !first.Valid {
		return nil, err
	}
	if since.IsZero() {
		if since, err = parseTime(first.String); err != nil {
			return nil, err
		}
	}
	if until.IsZero() {
		if until, err = parseTime(last.String); err != nil {
			return nil, err
		}
	}
	width := until.Sub(since)/time.Duration(limit) + 1

	rows, err := s.db.QueryContext(ctx, `SELECT `+snapshotColumns+` FROM snapshots
		WHERE device_id = ? AND taken_at BETWEEN ? AND ? ORDER BY taken_at, id`,
		deviceID, formatTime(since), formatTime(until))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Snapshot
	bucket := time.Duration(-1)
	for rows.Next() {
		sn, err := scanSnapshot(rows.Scan)
		if err != nil {
			return nil, err
		}
		b := sn.TakenAt.Sub(since) / width
		switch {
		case b != bucket:
			out, bucket = append(out, sn), b
		case sn.Status == "ok" || out[len(out)-1].Status != "ok":
			out[len(out)-1] = sn
		}
	}
	return out, rows.Err()
}
