// Package notify decides which alerts are shown on the desktop of the user. How
// they are shown is up to the caller.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"optimus-sentinel/internal/client"
)

const (
	maxAge    = 7 * 24 * time.Hour // older ones are no news
	maxSingle = 3                  // more at once become one message
	lostAfter = 5 * time.Minute
	oldAfter  = time.Hour // then a message says when the alert was recorded
)

// Source is implemented by client.Client.
type Source interface {
	Notifications(ctx context.Context, after int64) (client.NotificationPage, error)
}

// Message is one desktop notification. Neither text is empty or has control characters.
type Message struct {
	Title, Body string
	Critical    bool
}

// Poller shows each notification of the service once, also across restarts. Only
// Connected may be called while Step or Run is running.
type Poller struct {
	Source    Source
	Show      func(Message) error // one that fails is tried again in the next step
	StatePath string
	Now       func() time.Time
	OnStep    func(error) // called by Run after each step that was not cut off, with its result; may be nil

	connected atomic.Bool
	lostSince time.Time // first failure since the last connection, zero without one
	lostShown bool

	loaded bool
	done   position // the last notification that needs no more attention
	saved  position // what the state file holds, with LastID -1 if that is not usable
}

// Connected reports whether the last step reached the service. It is false before
// the first one, and can be called from any goroutine.
func (p *Poller) Connected() bool { return p.connected.Load() }

// Run does a step at once and then every so often, until ctx ends.
func (p *Poller) Run(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := p.Step(ctx)
		if ctx.Err() != nil {
			return // what a stopped step reports is no news
		}
		if p.OnStep != nil {
			p.OnStep(err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// Step asks for new notifications once and shows them. Every error of Source
// counts as a lost connection, client.ErrNoToken too: whether an account without
// a token should go on at all is for the caller to decide, with errors.Is.
func (p *Poller) Step(ctx context.Context) error {
	p.load()
	list, start, err := p.fetch(ctx)
	if err != nil {
		if ctx.Err() != nil { // being stopped says nothing about the service
			return errors.Join(err, p.save())
		}
		p.connected.Store(false)
		return errors.Join(err, p.lost(), p.save())
	}
	p.connected.Store(true)
	p.lostSince, p.lostShown = time.Time{}, false

	p.done = start
	err = p.show(ctx, list)
	return errors.Join(err, p.save())
}

// lost tells the user when the service has been out of reach for too long. The
// time counts from the first failure, not from the last success: that one may be
// hours ago because the computer slept.
func (p *Poller) lost() error {
	now := p.Now()
	if p.lostSince.IsZero() {
		p.lostSince = now
	}
	if p.lostShown || now.Sub(p.lostSince) <= lostAfter {
		return nil
	}
	err := p.Show(Message{Title: "Pemantauan drive tidak terhubung",
		Body: "Alert baru tidak bisa ditampilkan sampai service Optimus Sentinel menjawab lagi."})
	if err != nil {
		return fmt.Errorf("notifikasi tidak bisa ditampilkan: %w", err)
	}
	p.lostShown = true
	return nil
}

// fetch returns everything queued after position, and the position before the first
// entry of that list, which is another one if the database is another one. The
// service sends a limited number at a time. It fails as a whole, because the number
// decides how they are shown.
func (p *Poller) fetch(ctx context.Context) ([]client.Notification, position, error) {
	var list []client.Notification
	start, after, restarted := p.done, p.done.LastID, false
	for {
		page, err := p.Source.Notifications(ctx, after)
		if err != nil {
			return nil, position{}, err
		}
		// A restored backup has the same id, but not all of the entries.
		other := page.DatabaseID != "" && page.DatabaseID != start.DatabaseID
		if (other || page.Latest < after) && after > 0 {
			if restarted { // twice in one step: the next one sorts it out
				return list, start, nil
			}
			list, after, restarted = nil, 0, true
			start.LastID = 0
			continue
		}
		if other {
			start.DatabaseID = page.DatabaseID
		}
		before := after
		for _, n := range page.Notifications {
			if n.ID > after {
				list = append(list, n)
				after = n.ID
			}
		}
		if after == before || after >= page.Latest {
			return list, start, nil
		}
	}
}

// show moves p.done past everything in list that was shown or needs no showing.
func (p *Poller) show(ctx context.Context, list []client.Notification) error {
	now := p.Now()
	// The service queues every reminder and every escalation, so an alert can be in the
	// list more than once. Only its last entry counts.
	last := map[int64]int64{}
	skip := func(n client.Notification) bool {
		return n.Severity == "info" || now.Sub(n.CreatedAt) > maxAge || n.AlertID != 0 && last[n.AlertID] > n.ID
	}
	for _, n := range list {
		if !skip(n) {
			last[n.AlertID] = n.ID
		}
	}
	count, critical := 0, 0
	for _, n := range list {
		if !skip(n) {
			count++
			if n.Severity == "critical" {
				critical++
			}
		}
	}
	if count > maxSingle {
		err := p.Show(Message{Title: "Optimus Sentinel", Critical: critical > 0,
			Body: fmt.Sprintf("%d alert baru, %d di antaranya kritis", count, critical)})
		if err != nil {
			return fmt.Errorf("notifikasi tidak bisa ditampilkan: %w", err)
		}
		p.done.LastID = list[len(list)-1].ID
		return nil
	}
	for _, n := range list {
		if skip(n) {
			p.done.LastID = n.ID
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.Show(message(n, now)); err != nil {
			return fmt.Errorf("notifikasi tidak bisa ditampilkan: %w", err)
		}
		p.done.LastID = n.ID
		p.save() // an error is not lost: the save at the end of the step tries again
	}
	return nil
}

func message(n client.Notification, now time.Time) Message {
	m := Message{Title: "Peringatan: ", Body: clean(n.Message), Critical: n.Severity == "critical"}
	if m.Critical {
		m.Title = "Kritis: "
	}
	if m.Body == "" { // Windows does not show a message without one
		m.Body = "Rincian tidak tersedia"
	}
	if now.Sub(n.CreatedAt) > oldAfter { // first, because the end of a long text is cut off
		m.Body = "Tercatat " + timeText(n.CreatedAt.Local()) + ": " + m.Body
	}
	model := ""
	if n.DeviceModel != nil {
		model = clean(*n.DeviceModel)
	}
	if model == "" {
		model = "Drive tanpa nama"
	}
	m.Title += model
	return m
}

// timeText writes t as the dashboard does.
func timeText(t time.Time) string {
	months := [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
	return fmt.Sprintf("%d %s %s", t.Day(), months[t.Month()-1], t.Format("2006, 15.04"))
}

// clean keeps text reported by a drive from controlling whatever shows it.
func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s))
}

// position is how far the user is up to date, and the content of the state file.
type position struct {
	LastID     int64  `json:"last_id"`
	DatabaseID string `json:"database_id,omitempty"` // empty if no service told it yet
}

// load reads the state file once. Starting from 0 shows some alerts again, which
// is better than showing none because the file is damaged.
func (p *Poller) load() {
	if p.loaded {
		return
	}
	p.loaded = true
	data, err := os.ReadFile(p.StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	unusable := position{LastID: -1}
	read := unusable
	if err != nil || json.Unmarshal(data, &read) != nil || read.LastID < 0 {
		p.saved = unusable
		return
	}
	p.done, p.saved = read, read
}

// save writes p.done if the file does not hold it yet. After a failure the poller
// goes on with what it has in memory, and the next step tries again.
func (p *Poller) save() error {
	if p.done == p.saved {
		return nil
	}
	if err := p.write(); err != nil {
		return fmt.Errorf("keadaan notifikasi tidak bisa disimpan: %w", err)
	}
	p.saved = p.done
	return nil
}

// write replaces the file in one step, so that it is never half written.
func (p *Poller) write() error {
	data, err := json.Marshal(p.done)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p.StatePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(p.StatePath)+".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no effect once renamed
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), p.StatePath)
}

// DefaultStatePath returns where the state of this user belongs.
func DefaultStatePath() (string, error) { return statePath(runtime.GOOS, os.Getenv) }

func statePath(goos string, getenv func(string) string) (string, error) {
	if goos == "windows" {
		if dir := getenv("LOCALAPPDATA"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "OptimusSentinel", "notify.json"), nil
		}
		return "", errors.New("folder keadaan tidak diketahui: LOCALAPPDATA tidak berisi path absolut")
	}
	dir := getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(dir) { // the XDG specification says to ignore a relative one
		home := getenv("HOME")
		if !filepath.IsAbs(home) {
			return "", errors.New("folder keadaan tidak diketahui: HOME tidak berisi path absolut")
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "optimus-sentinel", "notify.json"), nil
}
