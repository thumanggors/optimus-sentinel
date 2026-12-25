package store

import (
	"path/filepath"
	"regexp"
	"testing"

	"optimus-sentinel/internal/alert"
)

func databaseID(t *testing.T, s *Store) string {
	t.Helper()
	id, err := s.DatabaseID()
	must(t, err)
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Errorf("id %q", id)
	}
	return id
}

func TestDatabaseIDStaysTheSame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := Open(path)
	must(t, err)
	id := databaseID(t, s)
	must(t, s.Close())
	s, err = Open(path)
	must(t, err)
	defer s.Close()
	if again := databaseID(t, s); again != id {
		t.Errorf("%s became %s", id, again)
	}
	if other := databaseID(t, newStore(t)); other == id {
		t.Error("two databases have the same id")
	}
	if _, err := s.db.Exec(`INSERT INTO database_identity VALUES (2, 'x')`); err == nil {
		t.Error("a second id was accepted")
	}
}

func TestDatabaseIDIsAddedByTheUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := openWithMigrations(path, schema(t, "0001_init.sql", "0002_outbox.sql", "0003_prefail.sql", "0004_device_indexes.sql"))
	must(t, err)
	a := queuedAlert(device(t, s, "a"), "r1", alert.Critical)
	must(t, s.SaveAlertAndQueue(&a, []string{"desktop"}, t0))
	must(t, s.Close())

	s, err = Open(path)
	must(t, err)
	id := databaseID(t, s)
	q, err := s.After("desktop", 0, 10)
	must(t, err)
	if len(q) != 1 || q[0].Alert.RuleID != "r1" || count(t, s, `SELECT count(*) FROM devices`) != 1 {
		t.Errorf("after the upgrade: %+v", q)
	}
	must(t, s.Close())
	s, err = Open(path)
	must(t, err)
	defer s.Close()
	if again := databaseID(t, s); again != id {
		t.Errorf("%s became %s", id, again)
	}
}
