package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLicenseFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"LICENSE", "LICENSE-3RD-PARTY.md", "PATENTS", "license.go", "unused/LICENSE", "loader/sdk/LICENSE.txt",
		"loader/sdk/x64/a.dll", "loader/loader.go", "Licence.txt/x"} {
		write(t, filepath.Join(root, filepath.FromSlash(name)), name)
	}
	got, err := licenseFiles(root, []string{root, filepath.Join(root, "loader"), filepath.Join(root, "loader", "sdk", "x64")})
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		rel, _ := filepath.Rel(root, got[i])
		got[i] = filepath.ToSlash(rel)
	}
	if want := []string{"LICENSE", "LICENSE-3RD-PARTY.md", "PATENTS", "loader/sdk/LICENSE.txt"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestDocument(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write(t, filepath.Join(a, "LICENSE"), "teks a\r\n")
	text, err := document([]component{{name: "satu", version: "v1", root: a, dirs: []string{a}}})
	if err != nil || !strings.Contains(text, "satu v1") || !strings.Contains(text, "teks a\r\n") {
		t.Errorf("%q, %v", text, err)
	}
	if text != crlf(text) {
		t.Error("mixed line endings")
	}

	// PATENTS alone says nothing about the licence, and an empty text neither.
	write(t, filepath.Join(b, "PATENTS"), "x")
	write(t, filepath.Join(b, "LICENSE"), " \n")
	_, err = document([]component{{name: "satu", root: a, dirs: []string{a}}, {name: "dua", version: "v2", root: b, dirs: []string{b}}})
	if err == nil || !strings.Contains(err.Error(), "dua v2") {
		t.Errorf("no licence: %v", err)
	}
}

func TestNpmPackages(t *testing.T) {
	web := t.TempDir()
	write(t, filepath.Join(web, "package-lock.json"), `{"packages": {
		"": {"name": "web"},
		"node_modules/uplot": {"version": "1.2.3"},
		"node_modules/a/node_modules/b": {"version": "2.0.0"},
		"node_modules/vite": {"version": "8.0.0", "dev": true}}}`)
	got, err := npmPackages(web)
	if err != nil || len(got) != 2 || got[0].name != "b" || got[1].name != "uplot" || got[1].version != "1.2.3" ||
		got[1].root != filepath.Join(web, "node_modules", "uplot") {
		t.Errorf("%+v, %v", got, err)
	}
}

// Fails when a module is linked into one of the programs and brings no licence.
func TestLinkedModulesHaveLicenses(t *testing.T) {
	list, err := goModules("../..")
	if err != nil {
		t.Fatal(err)
	}
	text, err := document(list)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"modernc.org/sqlite v", "github.com/jchv/go-winloader v", "golang.org/x/sys v", "Go go1.",
		"webviewloader/sdk/LICENSE.txt", "Microsoft Corporation"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing", want)
		}
	}
	if strings.Contains(text, "optimus-sentinel v") {
		t.Error("contains this program")
	}
}
