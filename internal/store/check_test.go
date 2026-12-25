package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// files returns the content of every file in dir. The index of the write-ahead log is
// left out: it holds the marks of the readers and cannot be read while it is locked.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	list, err := os.ReadDir(dir)
	must(t, err)
	for _, f := range list {
		if filepath.Ext(f.Name()) == ".db-shm" {
			out[f.Name()] = ""
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, f.Name()))
		must(t, err)
		out[f.Name()] = string(body)
	}
	return out
}

func TestCheck(t *testing.T) {
	embeddedFS, err := fs.Sub(embedded, "migrations")
	must(t, err)
	all, err := loadMigrations(embeddedFS)
	must(t, err)
	latest := len(all)
	dir := filepath.Join(t.TempDir(), "a #50% folder")
	must(t, os.Mkdir(dir, 0o700))
	path := filepath.Join(dir, "s.db")
	check := func(name string, want State) {
		t.Helper()
		want.Supported = latest
		before := files(t, dir)
		got, err := Check(path)
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
		if after := files(t, dir); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: the files changed", name)
		}
	}

	check("missing", State{})

	s, err := openWithMigrations(path, schema(t, "0001_init.sql", "0002_outbox.sql"))
	must(t, err)
	device(t, s, "a")
	check("old, open", State{Exists: true, InUse: true, Version: 2})
	must(t, s.Close())
	check("old, closed", State{Exists: true, Version: 2})

	s, err = Open(path)
	must(t, err)
	made := backups(t, path)
	if len(made) != 1 {
		t.Fatalf("backups %q", made)
	}
	// Neither an older copy nor an unfinished one is named.
	must(t, os.WriteFile(path+".bak-v9-20000101T000000Z", nil, 0o600))
	must(t, os.WriteFile(path+".bak-v2-29990101T000000Z.partial", nil, 0o600))
	backup := filepath.Join(dir, filepath.Base(made[0]))
	device(t, s, "b") // still in the write-ahead log
	check("current, open", State{Exists: true, InUse: true, Version: latest, Backup: backup})
	must(t, s.Close())
	check("current, closed", State{Exists: true, Version: latest, Backup: backup})

	// The version that made the database refuses it now, and the new one still opens it
	// with the history. The installer promises this after it put the old version back.
	if s, err := openWithMigrations(path, schema(t, "0001_init.sql", "0002_outbox.sql")); err == nil {
		s.Close()
		t.Fatal("the old version opened a newer schema")
	}
	check("refused by the old version", State{Exists: true, Version: latest, Backup: backup})
	// The same after a power failure, which leaves the log behind.
	s, err = Open(path)
	must(t, err)
	device(t, s, "b")
	crashed := t.TempDir()
	for name, body := range files(t, dir) {
		if name == "s.db" || name == "s.db-wal" {
			must(t, os.WriteFile(filepath.Join(crashed, name), []byte(body), 0o600))
		}
	}
	must(t, s.Close())
	if got, err := Check(filepath.Join(crashed, "s.db")); err != nil || got.Version != latest {
		t.Errorf("after a crash: %+v, %v", got, err)
	}
	if s, err := openWithMigrations(filepath.Join(crashed, "s.db"), schema(t, "0001_init.sql")); err == nil {
		s.Close()
		t.Fatal("the old version opened a newer schema")
	}
	if got, err := Check(filepath.Join(crashed, "s.db")); err != nil || got.InUse || got.Version != latest {
		t.Errorf("after a crash, refused: %+v, %v", got, err)
	}

	s, err = Open(path)
	must(t, err)
	if n := count(t, s, `SELECT count(*) FROM devices`); n != 2 {
		t.Errorf("%d devices", n)
	}
	_, err = s.db.Exec(`INSERT INTO schema_migrations VALUES (99, '')`)
	must(t, err)
	must(t, s.Close())
	check("newer", State{Exists: true, Version: 99, Backup: backup})
}

func TestCheckOfADamagedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	must(t, os.WriteFile(path, []byte("this is no database, but it is long enough to have a header of one hundred bytes, which SQLite reads first"), 0o600))
	before := files(t, filepath.Dir(path))
	if s, err := Check(path); err == nil {
		t.Errorf("accepted: %+v", s)
	}
	if after := files(t, filepath.Dir(path)); !reflect.DeepEqual(after, before) {
		t.Error("the files changed")
	}
	// The service needs the drives as well.
	path = filepath.Join(t.TempDir(), "s.db")
	s, err := Open(path)
	must(t, err)
	_, err = s.db.Exec(`PRAGMA foreign_keys = OFF; DROP TABLE devices`)
	must(t, err)
	must(t, s.Close())
	if s, err := Check(path); err == nil {
		t.Errorf("accepted without devices: %+v", s)
	}
}
