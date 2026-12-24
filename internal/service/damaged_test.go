package service

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/store"
)

func TestDamagedDatabaseDoesNotStopTheMonitoring(t *testing.T) {
	junk := bytes.Repeat([]byte("garbage!"), 2000)
	for name, c := range map[string]struct {
		damage, repair func(t *testing.T, path string)
	}{
		"not a database": {
			func(t *testing.T, path string) { must(t, os.WriteFile(path, junk, 0o600)) },
			func(t *testing.T, path string) {
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, junk) {
					t.Errorf("the database was changed: %v", err)
				}
				// Refused while an attempt to open it is under way.
				for os.Rename(path, path+".old") != nil {
					time.Sleep(time.Millisecond)
				}
			},
		},
		"unreadable devices": {
			func(t *testing.T, path string) {
				db, err := store.Open(path)
				must(t, err)
				must(t, db.Close())
				execDB(t, filepath.Dir(path), `ALTER TABLE devices RENAME TO lost`)
			},
			func(t *testing.T, path string) { execDB(t, filepath.Dir(path), `ALTER TABLE lost RENAME TO devices`) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := newHook(t), newSetup(t)
			s.minute = 5 * time.Millisecond
			saveConfig(t, s.DataDir, setWebhook(t, h.URL, hookSecret))
			saveConfig(t, s.DataDir, func(c *config.Config) { c.IntervalMinutes = 1 })
			path := filepath.Join(s.DataDir, dbName)
			c.damage(t, path)
			var reports []string
			started := false
			s.Report = func(msg string) {
				if started {
					t.Error("reported after the start")
				}
				reports = append(reports, msg)
			}
			s.Started = func() { started = true }

			r := launch(t, s)
			r.wait("20 cycles", func() bool { return s.fake.scans.Load() > 20 })
			if got := h.received(); len(got) != 3 { // one per critical rule
				t.Errorf("sent %d: %v", len(got), got)
			}
			select {
			case <-r.listening:
				t.Error("the API runs without a database")
			default:
			}
			c.repair(t, path)
			<-r.listening
			r.wait("stored alert", func() bool { return r.noted() == 1 })
			r.wait("queued delivery", func() bool { return len(h.received()) > 3 })
			n := s.fake.scans.Load()
			r.wait("more cycles", func() bool { return s.fake.scans.Load() > n+5 })
			must(t, r.stop())
			log := s.log.String()
			if len(reports) != 1 || !strings.Contains(reports[0], "database") {
				t.Errorf("reports %q", reports)
			}
			if strings.Count(log, "Z database: ") != 2 || !strings.Contains(log, "database: kembali normal") || strings.Contains(log, "SER-0001") {
				t.Errorf("log:\n%s", log)
			}
		})
	}
}

func TestStopWhileTheDatabaseIsDamaged(t *testing.T) {
	s := newSetup(t)
	must(t, os.WriteFile(filepath.Join(s.DataDir, dbName), bytes.Repeat([]byte("garbage!"), 2000), 0o600))
	r := launch(t, s)
	// There is no webhook either, so the log has to tell.
	r.wait("alert in the log", func() bool { return strings.Contains(s.log.String(), "smart_failed") })
	must(t, r.stop())
}
