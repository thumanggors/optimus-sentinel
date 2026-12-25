package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// State is what Check found out about a database.
type State struct {
	Exists    bool
	InUse     bool   // a program has it open
	Version   int    // of its schema; 0 if it was never migrated
	Supported int    // the version that this program needs
	Backup    string // the newest copy that a migration left, or empty
}

// Check looks at the database at path without changing, migrating or creating
// anything, also while another program has it open. An error means that this program
// could not open it either.
func Check(path string) (State, error) {
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return State{}, err
	}
	all, err := loadMigrations(sub)
	if err != nil {
		return State{}, err
	}
	s := State{Supported: len(all)}
	if path, err = filepath.Abs(path); err != nil {
		return s, err
	}
	if s.Backup, err = newestBackup(path); err != nil {
		return s, err
	}
	if s.Exists, err = exists(path); err != nil || !s.Exists {
		return s, err
	}
	// The log appears with the first query after Open, and goes with the last connection.
	// So a version that refuses the database leaves none, although its service runs.
	if s.InUse, err = exists(path + "-wal"); err != nil {
		return s, err
	}
	journal, err := exists(path + "-journal")
	if err != nil {
		return s, err
	}
	uri, _, _ := strings.Cut(dsn(path), "?")
	uri += "?mode=ro&_pragma=busy_timeout(5000)"
	if !s.InUse && !journal {
		// Otherwise SQLite creates the log, even for reading.
		uri += "&immutable=1"
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return s, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if s.Version, err = schemaVersion(db); err != nil {
		return s, fmt.Errorf("read schema version: %w", err)
	}
	if s.Version == s.Supported {
		// The service does not use a database without this list.
		if _, err := (&Store{db: db}).Devices(); err != nil {
			return s, fmt.Errorf("read devices: %w", err)
		}
	}
	return s, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func newestBackup(path string) (string, error) {
	list, err := os.ReadDir(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	newest, at := "", ""
	for _, f := range list {
		rest, ok := strings.CutPrefix(f.Name(), filepath.Base(path)+".bak-v")
		if !ok || strings.HasSuffix(rest, partialSuffix) {
			continue
		}
		if _, made, _ := strings.Cut(rest, "-"); made > at {
			newest, at = filepath.Join(filepath.Dir(path), f.Name()), made
		}
	}
	return newest, nil
}
