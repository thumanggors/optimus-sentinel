package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
)

// Queued is an alert waiting to be sent, or already sent, over one channel. The
// alert carries what was copied when it was queued: Value, OKStreak, ResolvedAt
// and LastNotifiedAt are not kept.
type Queued struct {
	ID               int64
	Alert            alert.Alert
	DeviceID         string
	Attempts         int
	CreatedAt, DueAt time.Time
}

// SaveAlertAndQueue saves the alert as SaveAlert does and queues it for each
// channel, due at now. All of it happens or none does; on failure the ID of a
// new alert stays 0.
//
// An equal entry still waiting for the webhook is not queued twice: its age
// starts again and its retry schedule stays. Otherwise the reminders of a long
// outage would all arrive at once.
func (s *Store) SaveAlertAndQueue(a *alert.Alert, channels []string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	id, err := saveAlert(tx, *a)
	if err != nil {
		return err
	}
	at := formatTime(now)
	for _, channel := range channels {
		if channel == "webhook" {
			res, err := tx.Exec(`UPDATE outbox SET created_at = ?
				WHERE alert_id = ? AND channel = ? AND severity = ? AND state = ? AND message = ? AND done_at IS NULL`,
				at, id, channel, a.Severity, a.State, a.Message)
			if err != nil {
				return fmt.Errorf("refresh queued alert: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("refresh queued alert: %w", err)
			}
			if n > 0 {
				continue
			}
		}
		if _, err := tx.Exec(`INSERT INTO outbox (alert_id, device_id, channel, rule_id, severity, state,
				message, opened_at, created_at, due_at, attempts)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			id, a.DeviceID, channel, a.RuleID, a.Severity, a.State, a.Message,
			formatTime(a.OpenedAt), at, at); err != nil {
			return fmt.Errorf("queue alert for %q: %w", channel, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.ID = id
	return nil
}

// QueueUnsent queues for the webhook, due at now, every open alert of at least
// Warning that was never queued for it nor sent over it.
func (s *Store) QueueUnsent(now time.Time) error {
	at := formatTime(now)
	_, err := s.db.Exec(`INSERT INTO outbox (alert_id, device_id, channel, rule_id, severity, state,
			message, opened_at, created_at, due_at, attempts)
		SELECT id, device_id, 'webhook', rule_id, severity, state, message, opened_at, ?, ?, 0 FROM alerts a
		WHERE state = 'open' AND severity >= ?
			AND NOT EXISTS (SELECT 1 FROM outbox WHERE alert_id = a.id AND channel = 'webhook')
			AND NOT EXISTS (SELECT 1 FROM deliveries WHERE alert_id = a.id AND channel = 'webhook' AND ok = 1)
		ORDER BY id`, at, at, alert.Warning)
	if err != nil {
		return fmt.Errorf("queue unsent alerts: %w", err)
	}
	return nil
}

const queuedColumns = `id, alert_id, device_id, rule_id, severity, state, message, opened_at,
	attempts, created_at, due_at`

// MaxDueAhead is the longest wait an entry may be given.
const MaxDueAhead = 6 * time.Hour

// IsDue reports whether an entry with this due time is due at now. One further
// ahead than MaxDueAhead got its time before the clock was set back.
func IsDue(due, now time.Time) bool {
	return !due.After(now) || due.After(now.Add(MaxDueAhead))
}

// Due returns up to limit unfinished entries of a channel for which IsDue holds
// at now, the most severe first and then in the order they were queued. A
// negative limit means all of them.
func (s *Store) Due(channel string, now time.Time, limit int) ([]Queued, error) {
	return s.queued(`SELECT `+queuedColumns+` FROM outbox
		WHERE channel = ? AND done_at IS NULL AND (due_at <= ? OR due_at > ?)
		ORDER BY severity DESC, id LIMIT ?`, channel, formatTime(now), formatTime(now.Add(MaxDueAhead)), limit)
}

// After returns up to limit entries of a channel queued after the entry id,
// finished or not, in the order they were queued.
func (s *Store) After(channel string, id int64, limit int) ([]Queued, error) {
	return s.queued(`SELECT `+queuedColumns+` FROM outbox
		WHERE channel = ? AND id > ? ORDER BY id LIMIT ?`, channel, id, limit)
}

// LatestQueued returns the id of the newest entry of a channel, or 0 without one.
func (s *Store) LatestQueued(channel string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT coalesce(max(id), 0) FROM outbox WHERE channel = ?`, channel).Scan(&id)
	return id, err
}

func (s *Store) queued(query string, args ...any) ([]Queued, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Queued
	for rows.Next() {
		var q Queued
		var opened, created, due string
		a := &q.Alert
		if err := rows.Scan(&q.ID, &a.ID, &a.DeviceID, &a.RuleID, &a.Severity, &a.State, &a.Message, &opened,
			&q.Attempts, &created, &due); err != nil {
			return nil, err
		}
		q.DeviceID = a.DeviceID
		if a.OpenedAt, err = parseTime(opened); err != nil {
			return nil, err
		}
		if q.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		if q.DueAt, err = parseTime(due); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// Reschedule records the attempts made so far and when to try again.
func (s *Store) Reschedule(id int64, attempts int, due time.Time) error {
	return s.updateQueued("reschedule", id, `UPDATE outbox SET attempts = ?, due_at = ? WHERE id = ? AND done_at IS NULL`,
		attempts, formatTime(due), id)
}

// DueNow makes every unfinished entry of a channel due at now.
func (s *Store) DueNow(channel string, now time.Time) error {
	if _, err := s.db.Exec(`UPDATE outbox SET due_at = ? WHERE channel = ? AND done_at IS NULL`, formatTime(now), channel); err != nil {
		return fmt.Errorf("make queued alerts due: %w", err)
	}
	return nil
}

// Finish marks an entry as sent, or as given up when ok is false.
func (s *Store) Finish(id int64, attempts int, ok bool, at time.Time) error {
	return s.updateQueued("finish", id, `UPDATE outbox SET attempts = ?, ok = ?, done_at = ? WHERE id = ? AND done_at IS NULL`,
		attempts, ok, formatTime(at), id)
}

// updateQueued runs an update of the single unfinished entry id.
func (s *Store) updateQueued(what string, id int64, query string, args ...any) error {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return fmt.Errorf("%s queued alert: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = fmt.Errorf("%s queued alert: no unfinished entry with id %d", what, id)
	}
	return err
}

// Device returns the stored device with this id.
func (s *Store) Device(id string) (model.Device, bool, error) {
	d, err := scanDevice(s.db.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, false, nil
	}
	if err != nil {
		return model.Device{}, false, err
	}
	return d.Device, true, nil
}
