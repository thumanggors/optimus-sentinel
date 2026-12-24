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
	"sync"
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

// backup copies the database next to itself. The copy is written under a
// ".partial" name and gets its backup name only once complete, so a failed one
// cannot pass for a backup. No other file is replaced or removed.
//
// A service opens a database that cannot be migrated again and again. So a version
// that this process has already copied is not copied twice, and the unfinished
// copy of an earlier attempt makes way for the next.
func backup(db *sql.DB, path string, version int) error {
	copiesMu.Lock()
	defer copiesMu.Unlock()
	if last := copies[path]; last.version == version {
		if !last.unfinished {
			if _, err := os.Lstat(last.file); err == nil {
				return nil
			}
		} else if err := os.Remove(last.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	base := fmt.Sprintf("%s.bak-v%d-%s", path, version, now().UTC().Format("20060102T150405Z"))
	target, err := freeName(base)
	if err != nil {
		return err
	}
	partial := target + partialSuffix
	copies[path] = copied{version, partial, true}
	if err := vacuumInto(db, partial); err != nil {
		return fmt.Errorf("write %s: %w", partial, err)
	}
	// Checked again: the name may have been taken while the copy was written,
	// and a rename would replace that file.
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		if target, err = freeName(base); err != nil {
			return err
		}
	}
	if err := os.Rename(partial, target); err != nil {
		return fmt.Errorf("name the backup %s: %w", partial, err)
	}
	copies[path] = copied{version, target, false}
	return nil
}

// copied is the latest copy that this process made of a database.
type copied struct {
	version    int
	file       string
	unfinished bool
}

var (
	copiesMu sync.Mutex
	copies   = map[string]copied{} // by path of the database
)

const partialSuffix = ".partial"

var vacuumInto = func(db *sql.DB, target string) error {
	_, err := db.Exec(`VACUUM INTO ?`, target)
	return err
}

// freeName is base, or base with a number, such that neither it nor its partial
// name exists.
func freeName(base string) (string, error) {
	name := base
	for n := 2; ; n++ {
		taken := false
		for _, file := range []string{name, name + partialSuffix} {
			switch _, err := os.Lstat(file); {
			case err == nil:
				taken = true
			case !errors.Is(err, fs.ErrNotExist):
				return "", err
			}
		}
		if !taken {
			return name, nil
		}
		name = fmt.Sprintf("%s-%d", base, n)
	}
}
