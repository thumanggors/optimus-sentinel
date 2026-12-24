package store

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var embedded embed.FS

type migration struct {
	version   int
	name, sql string
}

// loadMigrations reads the NNNN_name.sql files in the root of fsys, which must
// be numbered from 1 without gaps.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	names, err := fs.Glob(fsys, "*.sql") // sorted
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("no migrations")
	}
	var out []migration
	for i, name := range names {
		number, _, _ := strings.Cut(name, "_")
		if v, err := strconv.Atoi(number); err != nil || v != i+1 {
			return nil, fmt.Errorf("migration %q: expected version %d", name, i+1)
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{i + 1, name, string(body)})
	}
	return out, nil
}

type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

// schemaVersion is 0 for a database that was never migrated.
func schemaVersion(q queryer) (int, error) {
	var n int
	err := q.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&n)
	if err != nil || n == 0 {
		return 0, err
	}
	err = q.QueryRow(`SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&n)
	return n, err
}

// migrate brings the database up to the newest migration. An existing database
// is copied first; a newer one is rejected before anything is written.
func migrate(db *sql.DB, path string, all []migration) error {
	current, err := schemaVersion(db)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	latest := len(all)
	if current > latest {
		return fmt.Errorf("database schema version %d is newer than the supported version %d", current, latest)
	}
	if current == latest {
		return nil
	}
	if current > 0 {
		if err := backup(db, path, current); err != nil {
			return fmt.Errorf("back up before migration: %w", err)
		}
	}
	for _, m := range all[current:] {
		if err := apply(db, m); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
	}
	return nil
}

// apply runs one migration in one transaction.
func apply(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Another process may have migrated since the version was first read.
	current, err := schemaVersion(tx)
	if err != nil || current >= m.version {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	if _, err := tx.Exec(m.sql); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations VALUES (?, ?)`, m.version, formatTime(now())); err != nil {
		return err
	}
	return tx.Commit()
}

// backup copies the database next to itself, never over an existing file.
func backup(db *sql.DB, path string, version int) error {
	base := fmt.Sprintf("%s.bak-v%d-%s", path, version, now().UTC().Format("20060102T150405Z"))
	target := base
	for n := 2; ; n++ {
		_, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return err
		}
		target = fmt.Sprintf("%s-%d", base, n)
	}
	_, err := db.Exec(`VACUUM INTO ?`, target)
	return err
}
