// Package config reads and writes config.json in the data folder.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"optimus-sentinel/internal/platform"
)

const fileName = "config.json"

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
// config.json.bak-<UTC>. A file that cannot be parsed is never replaced.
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
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("konfigurasi lama tidak bisa dibaca: %w", err)
	default:
		if _, err := decode(old); err != nil {
			return fmt.Errorf("konfigurasi %q rusak dan tidak ditimpa, perbaiki atau pindahkan dulu: %w", path, err)
		}
		if err := backup(path, old); err != nil {
			return fmt.Errorf("konfigurasi tidak disimpan karena cadangan gagal dibuat: %w", err)
		}
	}
	if err := replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("konfigurasi tidak bisa disimpan: %w", err)
	}
	return nil
}

// backup copies data to a new file next to path. No existing file is replaced.
func backup(path string, data []byte) error {
	base := path + ".bak-" + now().UTC().Format("20060102T150405Z")
	name := base
	for i := 1; ; i++ {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			name = fmt.Sprintf("%s-%d", base, i)
			continue
		}
		if err != nil {
			return err
		}
		if err := writeAndClose(f, data); err != nil {
			os.Remove(name) // a partial copy must not pass for a backup
			return err
		}
		return nil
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
