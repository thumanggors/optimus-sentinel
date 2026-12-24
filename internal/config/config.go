// Package config reads and writes config.json in the data folder.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"optimus-sentinel/internal/platform"
)

const (
	fileName     = "config.json"
	backupPrefix = fileName + ".bak-"
	stampLayout  = "20060102T150405Z"
	keptBackups  = 5
)

var now = time.Now

// Config holds the settings of the service. The webhook fields are the output
// of platform.Seal, never plain text.
type Config struct {
	IntervalMinutes int    `json:"interval_minutes"`
	Port            int    `json:"port"`
	Smartctl        string `json:"smartctl"`
	WebhookURL      []byte `json:"webhook_url,omitempty"`
	WebhookSecret   []byte `json:"webhook_secret,omitempty"`
}

func defaultConfig() Config {
	return Config{IntervalMinutes: 15, Port: 47800, Smartctl: platform.DefaultSmartctl()}
}

// Validate checks the values. Its messages do not repeat them.
func (c Config) Validate() error {
	switch {
	case c.IntervalMinutes < 1 || c.IntervalMinutes > 1440:
		return errors.New("interval_minutes harus antara 1 dan 1440")
	case c.Port < 1 || c.Port > 65535:
		return errors.New("port harus antara 1 dan 65535")
	case !filepath.IsAbs(c.Smartctl):
		return errors.New("smartctl harus berupa path absolut")
	}
	return nil
}

// Load reads config.json in dir. Without that file it returns the defaults, and
// a field the file leaves out keeps its default. A file that cannot be read or
// is not valid is an error, and is left as it is.
func Load(dir string) (Config, error) {
	path := filepath.Join(dir, fileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return defaultConfig(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("konfigurasi tidak bisa dibaca: %w", err)
	}
	c, err := decode(data)
	if err == nil {
		err = c.Validate()
	}
	if err != nil {
		return Config{}, fmt.Errorf("konfigurasi %q tidak valid: %w", path, err)
	}
	return c, nil
}

func decode(data []byte) (Config, error) {
	c := defaultConfig()
	// Some Windows editors put a byte order mark in front.
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &c); err != nil {
		// The decoder's message can quote the file, which holds the secrets.
		return Config{}, errors.New("isinya bukan JSON konfigurasi yang benar")
	}
	return c, nil
}

// Save writes c to config.json in dir. The file it replaces is first copied to
// config.json.bak-<UTC>. A file that cannot be parsed is never replaced. After a
// save only the newest backups are kept.
func Save(dir string, c Config) error {
	if err := c.Validate(); err != nil {
		return fmt.Errorf("konfigurasi tidak disimpan: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("konfigurasi tidak bisa disusun: %w", err)
	}
	path := filepath.Join(dir, fileName)
	old, err := os.ReadFile(path)
	made := "" // the name of the new backup
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("konfigurasi lama tidak bisa dibaca: %w", err)
	default:
		if _, err := decode(old); err != nil {
			return fmt.Errorf("konfigurasi %q rusak dan tidak ditimpa, perbaiki atau pindahkan dulu: %w", path, err)
		}
		if made, err = backup(dir, old); err != nil {
			return fmt.Errorf("konfigurasi tidak disimpan karena cadangan gagal dibuat: %w", err)
		}
	}
	if err := replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("konfigurasi tidak bisa disimpan: %w", err)
	}
	prune(dir, made)
	return nil
}

// backup copies data to a new file in dir and returns its name. No existing file
// is replaced.
func backup(dir string, data []byte) (string, error) {
	stamp := now().UTC().Format(stampLayout)
	// Number after the last one of this second, not into a gap that pruning left,
	// or the new copy would count as older than those before it.
	next := 0
	entries, _ := os.ReadDir(dir) // without them, O_EXCL still protects every file
	for _, b := range backups(entries) {
		if b.stamp == stamp {
			next = max(next, b.n+1)
		}
	}
	for tries := 1; ; tries, next = tries+1, next+1 {
		name := backupPrefix + stamp
		if next > 0 {
			name += "-" + strconv.Itoa(next)
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && tries < 100 {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := writeAndClose(f, data); err != nil {
			os.Remove(path) // a partial copy must not pass for a backup
			return "", err
		}
		return name, nil
	}
}

var backupName = regexp.MustCompile(`^` + regexp.QuoteMeta(backupPrefix) + `([0-9]{8}T[0-9]{6}Z)(?:-([1-9][0-9]*))?$`)

type backupFile struct {
	fs.DirEntry
	stamp string
	n     int // the suffix, 0 without one
}

// backups returns the entries whose whole name is one that backup gives.
func backups(entries []fs.DirEntry) []backupFile {
	var out []backupFile
	for _, e := range entries {
		m := backupName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		if _, err := time.Parse(stampLayout, m[1]); err != nil {
			continue
		}
		b := backupFile{DirEntry: e, stamp: m[1]}
		if m[2] != "" {
			var err error
			if b.n, err = strconv.Atoi(m[2]); err != nil {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// prune removes all but the newest backups, never the one named made. The copies
// hold the sealed secrets, so they are not kept for ever. It does not report a
// failure: the settings are saved by then, and the next save tries again.
func prune(dir, made string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := keptBackups
	var old []backupFile
	for _, b := range backups(entries) {
		switch {
		case !b.Type().IsRegular(): // no folder and no link
		case b.Name() == made:
			keep--
		default:
			old = append(old, b)
		}
	}
	slices.SortFunc(old, func(a, b backupFile) int {
		return cmp.Or(strings.Compare(b.stamp, a.stamp), cmp.Compare(b.n, a.n)) // newest first
	})
	for _, b := range old[min(keep, len(old)):] {
		os.Remove(filepath.Join(dir, b.Name()))
	}
}

// replace swaps in the new content in one step, so that path never holds a half
// written file.
func replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), fileName+".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no effect once renamed
	if err := writeAndClose(f, data); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func writeAndClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
