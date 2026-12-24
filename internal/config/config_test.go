package config

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/platform"
)

func defaults() Config {
	return Config{IntervalMinutes: 15, Port: 47800, Smartctl: platform.DefaultSmartctl()}
}

func write(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestLoadWithoutFileGivesDefaults(t *testing.T) {
	dir := t.TempDir()
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, defaults()) {
		t.Errorf("got %+v, want %+v", got, defaults())
	}
	if n := names(t, dir); len(n) != 0 {
		t.Errorf("Load membuat file: %v", n)
	}
}

func TestLoadKeepsDefaultsForMissingFields(t *testing.T) {
	for name, content := range map[string]string{
		"satu field":   `{"port": 5000}`,
		"dengan BOM":   "\ufeff" + `{"port": 5000}`,
		"objek kosong": `{}`,
	} {
		dir := t.TempDir()
		write(t, dir, content)
		got, err := Load(dir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := defaults()
		if strings.Contains(content, "5000") {
			want.Port = 5000
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

func TestBadFileIsAnErrorAndStaysUntouched(t *testing.T) {
	const secret = "c2VjcmV0LXRva2Vu"
	for name, content := range map[string]string{
		"terpotong":           `{"port":`,
		"kosong":              "",
		"nol semua":           "\x00\x00\x00\x00",
		"tipe salah":          `{"port": "` + secret + `"}`,
		"base64 rusak":        `{"webhook_url": "%` + secret + `"}`,
		"sampah sesudah JSON": `{"port": 5000} ` + secret,
		"nilai di luar batas": `{"interval_minutes": 0}`,
		"smartctl relatif":    `{"smartctl": "smartctl"}`,
	} {
		dir := t.TempDir()
		path := write(t, dir, content)
		got, err := Load(dir)
		if err == nil {
			t.Errorf("%s: Load tidak gagal", name)
			continue
		}
		if !reflect.DeepEqual(got, Config{}) {
			t.Errorf("%s: config harus kosong saat error, got %+v", name, got)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "\u2014") {
			t.Errorf("%s: pesan error tidak boleh memuat isi file atau em dash: %v", name, err)
		}
		if after := read(t, path); string(after) != content {
			t.Errorf("%s: Load mengubah file", name)
		}
		if n := names(t, dir); len(n) != 1 {
			t.Errorf("%s: ada file tambahan: %v", name, n)
		}
	}
}

func TestLoadReportsUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "config.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("Load tidak gagal")
	}
	if err := Save(dir, defaults()); err == nil {
		t.Fatal("Save tidak gagal")
	}
}

func TestValidate(t *testing.T) {
	ok := defaults()
	for _, v := range []func(*Config){
		func(c *Config) {},
		func(c *Config) { c.IntervalMinutes = 1 },
		func(c *Config) { c.IntervalMinutes = 1440 },
		func(c *Config) { c.Port = 1 },
		func(c *Config) { c.Port = 65535 },
	} {
		c := ok
		v(&c)
		if err := c.Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for _, v := range []func(*Config){
		func(c *Config) { c.IntervalMinutes = 0 },
		func(c *Config) { c.IntervalMinutes = 1441 },
		func(c *Config) { c.Port = 0 },
		func(c *Config) { c.Port = 70000 },
		func(c *Config) { c.Smartctl = "" },
		func(c *Config) { c.Smartctl = "smartctl" },
		func(c *Config) { c.Smartctl = filepath.Join("bin", "smartctl") },
	} {
		c := ok
		v(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%+v diterima", c)
		}
	}
}

func TestSaveThenLoad(t *testing.T) {
	dir := t.TempDir()
	want := defaults()
	want.IntervalMinutes, want.Port = 30, 5000
	want.WebhookURL, want.WebhookSecret = []byte{1, 2, 3}, []byte{4, 5, 6}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if n := names(t, dir); !reflect.DeepEqual(n, []string{"config.json"}) {
		t.Errorf("isi folder: %v", n)
	}
}

func TestSaveBacksUpTheOldFile(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 24, 10, 30, 0, 0, time.FixedZone("WIB", 7*3600)) }
	t.Cleanup(func() { now = time.Now })

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := defaults()
	var versions [][]byte
	for _, port := range []int{5001, 5002, 5003} {
		c.Port = port
		if err := Save(dir, c); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, read(t, path))
	}
	// Dua cadangan dalam detik yang sama tidak boleh saling menimpa.
	first := path + ".bak-20261224T033000Z"
	if !bytes.Equal(read(t, first), versions[0]) {
		t.Error("cadangan pertama bukan versi pertama")
	}
	if !bytes.Equal(read(t, first+"-1"), versions[1]) {
		t.Error("cadangan kedua bukan versi kedua")
	}
	if n := names(t, dir); len(n) != 3 {
		t.Errorf("isi folder: %v", n)
	}
}

func TestSaveRefusesToReplaceACorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, `{"port":`)
	if err := Save(dir, defaults()); err == nil {
		t.Fatal("Save menimpa file rusak")
	}
	if string(read(t, path)) != `{"port":` {
		t.Error("file berubah")
	}
	if n := names(t, dir); len(n) != 1 {
		t.Errorf("isi folder: %v", n)
	}
}

func TestSaveRepairsInvalidValuesWithABackup(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, `{"interval_minutes": 0}`)
	if err := Save(dir, defaults()); err != nil {
		t.Fatal(err)
	}
	if n := names(t, dir); len(n) != 2 {
		t.Errorf("isi folder: %v", n)
	}
}

func TestSaveRefusesInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, defaults()); err != nil {
		t.Fatal(err)
	}
	before := read(t, filepath.Join(dir, "config.json"))
	bad := defaults()
	bad.Port = 0
	if err := Save(dir, bad); err == nil {
		t.Fatal("Save menerima port 0")
	}
	if !bytes.Equal(read(t, filepath.Join(dir, "config.json")), before) || len(names(t, dir)) != 1 {
		t.Error("folder berubah")
	}
}

func TestSavedFileDoesNotContainSecrets(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("di Linux rahasia hanya dilindungi izin file")
	}
	const url, secret = "https://hooks.example.test/T000/token-rahasia", "kunci-hmac-rahasia"
	c := defaults()
	var err error
	if c.WebhookURL, err = platform.Seal([]byte(url)); err != nil {
		t.Fatal(err)
	}
	if c.WebhookSecret, err = platform.Seal([]byte(secret)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Save(dir, c); err != nil {
		t.Fatal(err)
	}
	raw := read(t, filepath.Join(dir, "config.json"))
	for _, plain := range []string{url, secret} {
		if bytes.Contains(raw, []byte(plain)) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte(plain)))) {
			t.Error("file memuat teks rahasia")
		}
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := platform.Unseal(got.WebhookSecret); err != nil || string(plain) != secret {
		t.Errorf("rahasia tidak kembali: %v", err)
	}
}
