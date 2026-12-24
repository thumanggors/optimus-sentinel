// Package service runs the monitoring for as long as the machine is up: it reads
// the drives at an interval, delivers the alerts and serves the API.
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/api"
	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/dispatch"
	"optimus-sentinel/internal/normalize"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/store"
)

const (
	dbName     = "sentinel.db"
	lockName   = "sentineld.lock"
	stopWithin = 8 * time.Second // for everything
	httpWithin = 2 * time.Second // for open requests, as part of it
)

// Replaced in tests.
var unseal = platform.Unseal

var errNoWebhook = errors.New("webhook belum diatur")

// Options are the parts of the service that tests replace. The zero value is the
// real service.
type Options struct {
	DataDir   string                                             // "" = platform.DefaultDataDir
	Collector func(smartctl string) (collector.Collector, error) // nil = smartctl
	Listen    func(addr string) (net.Listener, error)            // nil = TCP
	Log       io.Writer                                          // nil = sentineld.log in DataDir

	// What makes it safe to run with full privileges. Folders that a user can
	// write to do not pass, so tests cannot use the real checks.
	SecureDir   func(path string) error // nil = platform.SecureDataDir
	CheckBinary func(path string) error // nil = platform.CheckAdminOnly

	Started func() // called once the monitoring runs; may be nil
	// Report, if set, receives a problem that did not keep the monitoring from starting.
	// It is called before Started.
	Report func(msg string)

	minute      time.Duration // the unit of the configured interval
	sendEvery   time.Duration // between two runs of the dispatcher
	listenEvery time.Duration // between two attempts to start the API
	stopWithin  time.Duration // how long to wait for a running cycle
}

func (o Options) withDefaults() Options {
	if o.DataDir == "" {
		o.DataDir = platform.DefaultDataDir()
	}
	if o.Collector == nil {
		o.Collector = func(path string) (collector.Collector, error) { return collector.NewSmartctl(path, nil) }
	}
	if o.Listen == nil {
		o.Listen = func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
	}
	if o.SecureDir == nil {
		o.SecureDir = platform.SecureDataDir
	}
	if o.CheckBinary == nil {
		o.CheckBinary = platform.CheckAdminOnly
	}
	if o.minute == 0 {
		o.minute = time.Minute
	}
	if o.sendEvery == 0 {
		o.sendEvery = 30 * time.Second
	}
	if o.listenEvery == 0 {
		o.listenEvery = 30 * time.Second
	}
	if o.stopWithin == 0 {
		o.stopWithin = stopWithin
	}
	return o
}

// settings are what can change while the service runs. They are replaced as a
// whole and never modified.
type settings struct {
	interval time.Duration
	channels []string
	notifier app.Notifier // nil = hookErr tells why
	hookErr  error

	sealedURL, sealedSecret []byte // as in the config, to notice a change
}

type service struct {
	dir       string
	log       *logger
	db        *store.Store  // to be read by others only after opened is closed
	opened    chan struct{} // closed once db is set
	drives    collector.Collector
	minute    time.Duration
	sendEvery time.Duration

	current atomic.Pointer[settings]
	changed chan struct{} // holds a value after current was replaced
	newHook atomic.Bool   // the webhook changed and send has yet to notice
}

// Run monitors until ctx is cancelled, and then returns nil within 10 seconds. An
// error means that the monitoring could not start. The API and the database never
// keep it from starting and never end it.
//
// The path of smartctl and the port are read from the config only here. The other
// settings change while running.
func Run(ctx context.Context, o Options) (err error) {
	o = o.withDefaults()
	// First, because even a log must not be written to a folder that a user could
	// have prepared. This error is therefore only returned.
	if err := o.SecureDir(o.DataDir); err != nil {
		return err
	}
	// Before the log, which belongs to whoever holds the lock.
	lock, lockErr := platform.Lock(filepath.Join(o.DataDir, lockName))
	if errors.Is(lockErr, platform.ErrLocked) {
		return fmt.Errorf("folder data %q %w, hentikan sentineld lain yang berjalan di sana lebih dulu", o.DataDir, lockErr)
	}
	left := false // whether a cycle is still running when Run returns
	unlock := func() {
		if lock != nil {
			lock.Close()
		}
	}
	defer func() {
		if !left {
			unlock()
		}
	}()
	if o.Log == nil {
		file := &rotatingFile{path: filepath.Join(o.DataDir, logName), limit: maxLog}
		defer file.Close()
		o.Log = file
	}
	s := &service{dir: o.DataDir, log: newLogger(o.Log), minute: o.minute, sendEvery: o.sendEvery,
		opened: make(chan struct{}), changed: make(chan struct{}, 1)}
	defer func() {
		if err != nil {
			s.log.printf("service berhenti karena kesalahan: %v", err)
		} else {
			s.log.printf("service berhenti")
		}
	}()

	if lockErr != nil {
		// A drive that is failing may refuse the file, and has to be monitored.
		s.log.printf("%s tidak bisa dikunci, pastikan tidak ada sentineld lain di folder data ini: %v", lockName, lockErr)
	}
	c, err := config.Load(s.dir)
	if err != nil {
		return err
	}
	if err := o.CheckBinary(c.Smartctl); err != nil {
		return fmt.Errorf("smartctl tidak dipakai: %w", err)
	}
	drives, err := o.Collector(c.Smartctl)
	if err != nil {
		return fmt.Errorf("smartctl tidak bisa dipakai: %w", err)
	}
	s.drives = drives
	s.use(c)
	cycles := s.newCycles()
	// A drive that is failing may have damaged the database, so it is monitored
	// without one as well.
	if err := cycles.openDB(); err != nil && o.Report != nil {
		o.Report(fmt.Sprintf("%v. Drive tetap dipantau tanpa histori dan API, dan hanya alert kritis yang dikirim. Database dicoba lagi pada setiap siklus.", err))
	}

	s.log.printf("service mulai")
	if o.Started != nil {
		o.Started()
	}
	var work sync.WaitGroup
	work.Go(func() { s.monitor(ctx, cycles) })
	work.Go(func() {
		if s.waitForDB(ctx) {
			s.send(ctx)
		}
	})
	// Last and on its own: whoever takes the port must not stop the monitoring.
	work.Go(func() {
		if s.waitForDB(ctx) {
			s.serveAPI(ctx, o, c.Port)
		}
	})
	<-ctx.Done()

	done := make(chan struct{})
	go func() {
		work.Wait()
		if s.db != nil {
			if err := s.db.Close(); err != nil {
				s.log.printf("database tidak tertutup dengan benar: %v", err)
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(o.stopWithin):
		s.log.printf("siklus yang berjalan belum selesai dan ditinggalkan")
		left = true
		go func() {
			<-done
			unlock()
		}()
	}
	return nil
}

// waitForDB returns true once the database is open, or false if ctx is cancelled.
func (s *service) waitForDB(ctx context.Context) bool {
	select {
	case <-s.opened:
		return true
	case <-ctx.Done():
		return false
	}
}

// serveAPI keeps the API running until ctx is cancelled. While it cannot start,
// the drives are monitored and the webhook is served all the same.
func (s *service) serveAPI(ctx context.Context, o Options, port int) {
	state := notes{log: s.log}
	for {
		err := app.Safely(func() error {
			return s.serve(ctx, o.Listen, port, func() { state.set("API", nil) })
		})
		if ctx.Err() != nil {
			return
		}
		state.set("API", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.listenEvery):
		}
	}
}

// serve runs the API until ctx is cancelled or it fails. It calls started once the
// port is open.
func (s *service) serve(ctx context.Context, listen func(string) (net.Listener, error), port int, started func()) error {
	token, err := api.EnsureToken(s.dir)
	if err != nil {
		return err
	}
	s.log.hide(token)
	ln, err := listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("port %d tidak bisa dibuka, mungkin dipakai program lain: %w", port, err)
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return errors.New("butuh port TCP")
	}
	server := s.server(ctx, api.New(api.Deps{Store: s.db, Token: token, Port: addr.Port, DataDir: s.dir,
		ConfigChanged: s.reload,
		OnError:       func(err error) { s.log.printf("API: %v", err) },
	}))
	started()
	s.log.printf("API terbuka di %s", addr)

	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	select {
	case <-ctx.Done():
		err = nil
	case err = <-served:
		err = fmt.Errorf("berhenti: %w", err)
	}
	// Also after a failure: the next API must not share config.json with requests
	// that this one still answers.
	within, cancel := context.WithTimeout(context.Background(), httpWithin)
	defer cancel()
	if server.Shutdown(within) != nil {
		server.Close()
	}
	return err
}

func (s *service) server(ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      time.Minute, // a long history has to wait for its turn
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(s.log, "", 0),
		BaseContext:       func(net.Listener) context.Context { return ctx }, // stopping ends long queries
	}
}

// reload applies the settings that the API has just saved. It runs while the API
// keeps others from the file.
func (s *service) reload() {
	c, err := config.Load(s.dir)
	if err != nil {
		s.log.printf("pengaturan baru tidak bisa dimuat, pengaturan lama tetap dipakai: %v", err)
		return
	}
	old := s.current.Load()
	s.use(c)
	if old != nil && !(bytes.Equal(old.sealedURL, c.WebhookURL) && bytes.Equal(old.sealedSecret, c.WebhookSecret)) {
		s.newHook.Store(true) // after use, so that send finds the new webhook
	}
	select {
	case s.changed <- struct{}{}:
	default: // the monitoring has yet to notice the change before
	}
}

// use makes c the current settings.
func (s *service) use(c config.Config) {
	next := &settings{interval: time.Duration(c.IntervalMinutes) * s.minute, channels: []string{"desktop"}, hookErr: errNoWebhook,
		sealedURL: c.WebhookURL, sealedSecret: c.WebhookSecret}
	state := "tidak aktif"
	switch {
	case len(c.WebhookURL) > 0 && len(c.WebhookSecret) > 0:
		// Alerts are queued even if it cannot be opened, for when it is repaired.
		next.channels = append(next.channels, "webhook")
		next.notifier, next.hookErr = s.openWebhook(c)
		state = "aktif"
		if next.hookErr != nil {
			state = "bermasalah: " + next.hookErr.Error()
		}
	case len(c.WebhookURL) > 0 || len(c.WebhookSecret) > 0:
		state = "tidak aktif karena URL atau rahasianya tidak ada di konfigurasi"
	}
	s.current.Store(next)
	s.log.printf("pengaturan dipakai: interval %d menit, webhook %s", c.IntervalMinutes, state)
}

func (s *service) openWebhook(c config.Config) (app.Notifier, error) {
	url, err := unseal(c.WebhookURL)
	if err != nil {
		return nil, fmt.Errorf("URL webhook tersimpan tidak bisa dibuka, isi ulang URL dan rahasianya: %w", err)
	}
	secret, err := unseal(c.WebhookSecret)
	if err != nil {
		return nil, fmt.Errorf("rahasia webhook tersimpan tidak bisa dibuka, isi ulang URL dan rahasianya: %w", err)
	}
	s.log.hide(string(url), string(secret))
	// The dispatcher schedules the retries.
	return alert.Webhook{URL: string(url), Secret: secret, SingleAttempt: true}, nil
}

// monitor runs a cycle at once and then one per interval, counted from start to
// start. A cycle that takes longer delays the next one.
func (s *service) monitor(ctx context.Context, c *cycles) {
	for first := true; ctx.Err() == nil; first = false {
		start := time.Now()
		if c.app.Store == nil && !first { // Run has just tried
			c.openDB()
		}
		c.run(ctx)
		for waiting := true; waiting; {
			timer := time.NewTimer(time.Until(start.Add(s.current.Load().interval)))
			select {
			case <-ctx.Done():
				waiting = false
			case <-timer.C:
				waiting = false
			case <-s.changed: // the interval may be another one
			}
			timer.Stop()
		}
	}
}

// cycles is what the monitoring keeps from one cycle to the next.
type cycles struct {
	*service
	app   app.App
	notes notes

	// Of the current cycle.
	repeated []string
	skipped  int
}

func (s *service) newCycles() *cycles {
	c := &cycles{service: s, notes: notes{log: s.log}}
	c.app = app.App{Collector: guarded{s.drives, s.log}, Store: s.db,
		OnRepeat: func(name string) { c.repeated = append(c.repeated, name) }}
	if source, ok := s.drives.(*collector.Smartctl); ok {
		source.OnSkip = func(string) { c.skipped++ }
	}
	return c
}

// openDB opens the database, and lets the cycles, the dispatcher and the API use it.
// A damaged one is left as it is.
func (c *cycles) openDB() error {
	var db *store.Store
	err := app.Safely(func() (err error) {
		if db, err = store.Open(filepath.Join(c.dir, dbName)); err != nil {
			return fmt.Errorf("database tidak bisa dibuka: %w", err)
		}
		devices, err := db.Devices()
		if err != nil {
			return fmt.Errorf("daftar drive tidak bisa dibaca dari database: %w", err)
		}
		for _, d := range devices {
			c.log.hide(d.Serial)
		}
		return nil
	})
	c.notes.set("database", err)
	if err != nil {
		if db != nil {
			db.Close()
		}
		return err
	}
	c.db, c.app.Store = db, db
	close(c.opened)
	return nil
}

func (c *cycles) run(ctx context.Context) {
	now := c.current.Load()
	c.app.Channels, c.app.Notifier = now.channels, now.notifier
	c.repeated, c.skipped = nil, 0

	var reports []app.DeviceReport
	err := app.Safely(func() (err error) {
		reports, err = c.app.RunOnce(ctx)
		return err
	})
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return // it was cut short, which is no problem
	}
	c.notes.set("siklus", err)
	for _, r := range reports {
		name := "drive " + r.Device.Path
		if r.Device.ID != "" {
			name += " (" + r.Device.ID + ")" // a drive that is gone may share the path
		}
		c.notes.set(name, r.Err)
	}
	if errors.Is(err, app.ErrScan) || err != nil && reports == nil {
		return // the scan is not known to be better or worse than before
	}
	var none, repeated, skipped error
	if len(reports) == 0 {
		none = errors.New("tidak ada drive yang ditemukan, jadi tidak ada yang dipantau")
	}
	c.notes.set("pemindaian", none)
	if len(c.repeated) > 0 {
		repeated = fmt.Errorf("%s muncul lebih dari sekali dan hanya dibaca sekali, jadi mungkin ada drive yang tidak terpantau",
			strings.Join(c.repeated, ", "))
	}
	c.notes.set("nama drive", repeated)
	if c.skipped > 0 {
		// The names are left out, because such a name may contain the serial.
		skipped = fmt.Errorf("%d dilewati karena namanya tidak didukung", c.skipped)
	}
	c.notes.set("drive lain", skipped)
}

// guarded lets a panic of the collector count as a failure of the scan or of the
// drive, so that the rest is still monitored. It also hides the serial of every drive
// from the log before anything else can fail on it.
type guarded struct {
	collector.Collector
	log *logger
}

func (g guarded) Scan(ctx context.Context) (out []collector.DeviceRef, err error) {
	err = app.Safely(func() (err error) {
		out, err = g.Collector.Scan(ctx)
		return err
	})
	return out, err
}

func (g guarded) Read(ctx context.Context, ref collector.DeviceRef) (out collector.RawReading, err error) {
	err = app.Safely(func() (err error) {
		if out, err = g.Collector.Read(ctx, ref); err != nil {
			return err
		}
		// A report that cannot be parsed fails again, and is reported, in the app.
		parsed, _ := normalize.Parse(out.JSON)
		g.log.hide(strings.TrimSpace(parsed.Device.Serial))
		return nil
	})
	return out, err
}

// send runs the only dispatcher until ctx is cancelled.
func (s *service) send(ctx context.Context) {
	d := &dispatch.Dispatcher{Store: s.db, Sender: func() (app.Notifier, error) {
		now := s.current.Load()
		return now.notifier, now.hookErr
	}}
	last := ""
	for {
		err := app.Safely(func() error {
			// Not done by reload: an attempt at the old webhook that is under way
			// would postpone its alert afterwards.
			var err error
			if s.newHook.Swap(false) {
				if err = d.DueNow(); err != nil {
					s.newHook.Store(true)
				}
			}
			return errors.Join(err, d.Once(ctx))
		})
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return
		}
		// While alerts wait for a webhook, every run fails in the same way.
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if msg != "" && msg != last {
			s.log.printf("pengiriman: %s", withStack(err))
		}
		last = msg
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.sendEvery):
		}
	}
}

// withStack returns the text of err, and where it happened if it was a panic.
func withStack(err error) string {
	var p *app.PanicError
	if errors.As(err, &p) {
		return err.Error() + "\n" + p.Stack
	}
	return err.Error()
}
