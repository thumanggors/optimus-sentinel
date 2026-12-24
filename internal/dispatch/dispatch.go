// Package dispatch delivers the queued webhook alerts.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/store"
)

const (
	channel = "webhook"
	maxAge  = 7 * 24 * time.Hour
)

// retryDelays are the waits after each failed attempt; the last one repeats.
var retryDelays = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, store.MaxDueAhead}

// Dispatcher sends what is queued for the webhook. Its methods must not be
// called concurrently.
type Dispatcher struct {
	Store *store.Store
	// Sender returns the notifier to use now, or an error while there is none.
	// The notifier must make a single attempt per call.
	Sender func() (app.Notifier, error)
	Now    func() time.Time // nil = time.Now

	// Results that the database refused, by entry. Without them an alert that
	// was sent would go out again on every run.
	unsaved map[int64]result
}

// result is what became of an entry: finished, or to be tried again at due.
type result struct {
	attempts int
	done, ok bool
	at, due  time.Time
}

// Once makes one attempt for every entry that is due, the most severe first. A
// failed entry is tried again later, and given up when the failure is permanent
// or the entry is older than maxAge. While no request can be made, for lack of
// a webhook, entries wait without using up attempts. The error joins all
// failures.
//
// An entry is finished only after it was sent, so a crash in between sends it
// twice rather than never.
func (d *Dispatcher) Once(ctx context.Context) error {
	due, err := d.Store.Due(channel, d.now(), -1)
	if err != nil {
		return fmt.Errorf("antrean alert tidak bisa dibaca: %w", err)
	}
	if len(due) == 0 {
		return nil
	}
	notifier, senderErr := d.Sender()
	if senderErr == nil && notifier == nil {
		senderErr = errors.New("webhook tidak tersedia")
	}

	var errs []error
	for _, q := range due {
		if ctx.Err() != nil {
			break
		}
		if r, held := d.unsaved[q.ID]; held {
			errs = append(errs, d.save(q.ID, r))
			if r.done || !store.IsDue(r.due, d.now()) {
				continue
			}
			q.Attempts = r.attempts
		}

		if senderErr == nil {
			var attempts int
			var device model.Device
			device, err = d.device(q.DeviceID)
			errs = append(errs, err)
			attempts, err = notifier.Send(ctx, q.Alert, device)
			switch {
			case err != nil && ctx.Err() != nil:
				// Cut short by the shutdown, which says nothing about the webhook.
				errs = append(errs, ctx.Err())
				return errors.Join(errs...)
			case attempts == 0 && errors.Is(err, alert.ErrPermanent):
				senderErr = err // no request was made: the webhook settings are at fault
			default:
				errs = append(errs, d.settle(q, err))
				continue
			}
		}
		if now := d.now(); expired(q, now) {
			errs = append(errs, fmt.Errorf("alert %s dihentikan setelah 7 hari tanpa webhook", q.Alert.RuleID),
				d.save(q.ID, result{attempts: q.Attempts, done: true, at: now}))
		}
	}
	if senderErr != nil {
		errs = append(errs, fmt.Errorf("alert menunggu di antrean: %w", senderErr))
	}
	return errors.Join(append(errs, ctx.Err())...)
}

// DueNow makes the next Once try every waiting entry, for when the webhook has
// changed.
func (d *Dispatcher) DueNow() error {
	now := d.now()
	if err := d.Store.DueNow(channel, now); err != nil {
		return err
	}
	for id, r := range d.unsaved {
		if !r.done {
			r.due = now
			d.unsaved[id] = r
		}
	}
	return nil
}

// settle records the outcome of one attempt.
func (d *Dispatcher) settle(q store.Queued, sendErr error) error {
	now := d.now()
	r := result{attempts: q.Attempts + 1, ok: sendErr == nil, at: now}
	r.done = r.ok || errors.Is(sendErr, alert.ErrPermanent) || expired(q, now)
	if !r.done {
		r.due = now.Add(retryDelays[min(r.attempts, len(retryDelays))-1])
	}
	if sendErr != nil {
		outcome := "belum terkirim"
		if r.done {
			outcome = "gagal dikirim dan tidak dicoba lagi"
		}
		sendErr = fmt.Errorf("alert %s %s: %w", q.Alert.RuleID, outcome, sendErr)
	}
	return errors.Join(sendErr, d.save(q.ID, r),
		d.Store.RecordDelivery(q.Alert.ID, channel, r.ok, r.attempts, now))
}

// save stores the result, or keeps it for the next run if that fails.
func (d *Dispatcher) save(id int64, r result) error {
	var err error
	if r.done {
		err = d.Store.Finish(id, r.attempts, r.ok, r.at)
	} else {
		err = d.Store.Reschedule(id, r.attempts, r.due)
	}
	if err == nil {
		delete(d.unsaved, id)
		return nil
	}
	if d.unsaved == nil {
		d.unsaved = map[int64]result{}
	}
	d.unsaved[id] = r
	return err
}

// device returns the device of an alert. Without its details the alert is still
// worth sending.
func (d *Dispatcher) device(id string) (model.Device, error) {
	dev, ok, err := d.Store.Device(id)
	if err != nil {
		err = fmt.Errorf("data drive untuk alert tidak bisa dibaca: %w", err)
	}
	if err != nil || !ok {
		return model.Device{ID: id}, err
	}
	return dev, nil
}

func (d *Dispatcher) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}

func expired(q store.Queued, now time.Time) bool { return now.Sub(q.CreatedAt) > maxAge }
