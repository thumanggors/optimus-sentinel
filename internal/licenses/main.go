// Command licenses writes the licence texts of everything that is contained in the two
// Windows programs to a file, which the installer ships. It fails if a text is missing.
//
// It needs web/node_modules, and is run from the root of the project.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const intro = `Optimus Sentinel memuat perangkat lunak berikut. Teks lisensinya disalin tanpa
diubah dari paket masing-masing.
`

func main() {
	out := flag.String("out", "", "file to write")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "--out is missing")
		os.Exit(2)
	}
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	list, err := goModules(".")
	if err != nil {
		return err
	}
	npm, err := npmPackages("web")
	if err != nil {
		return err
	}
	// The bundler adds a few lines of its own to the dashboard.
	bundler := filepath.Join("web", "node_modules", "rolldown")
	version, err := npmVersion(bundler)
	if err != nil {
		return err
	}
	list = append(append(list, npm...), component{name: "rolldown", version: version, root: bundler, files: []string{"LICENSE"}})
	text, err := document(list)
	if err != nil {
		return err
	}
	return os.WriteFile(out, []byte(text), 0o644)
}

// component is something with a licence of its own. The texts are in files, or else in
// dirs and the folders between those and root.
type component struct {
	name, version, root string
	dirs, files         []string
}

// goModules returns the Go distribution and the modules that are linked into the
// Windows programs, with the folders of their linked packages and embedded files.
func goModules(dir string) ([]component, error) {
	cmd := exec.Command("go", "list", "-deps", "-json=ImportPath,Dir,Standard,EmbedFiles,Module", "./cmd/sentineld", "./cmd/sentinel")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	env, err := exec.Command("go", "env", "GOROOT", "GOVERSION").Output()
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	goroot, version, _ := strings.Cut(strings.TrimSpace(string(env)), "\n")
	goroot = strings.TrimSpace(goroot)
	list := []component{{name: "Go", version: version, root: goroot, dirs: []string{goroot}}}

	modules := map[string]*component{}
	for d := json.NewDecoder(bytes.NewReader(data)); ; {
		var p struct {
			ImportPath, Dir string
			Standard        bool
			EmbedFiles      []string
			Module          *struct {
				Path, Version, Dir string
				Main               bool
			}
		}
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		if p.Standard || p.Module != nil && p.Module.Main {
			continue
		}
		if p.Module == nil {
			return nil, fmt.Errorf("package %s has no module", p.ImportPath)
		}
		m := modules[p.Module.Path]
		if m == nil {
			m = &component{name: p.Module.Path, version: p.Module.Version, root: p.Module.Dir}
			modules[p.Module.Path] = m
		}
		m.dirs = append(m.dirs, p.Dir)
		for _, f := range p.EmbedFiles {
			m.dirs = append(m.dirs, filepath.Dir(filepath.Join(p.Dir, f)))
		}
	}
	for _, m := range modules {
		list = append(list, *m)
	}
	slices.SortFunc(list[1:], byName)
	return list, nil
}

func byName(a, b component) int { return cmp.Compare(a.name, b.name) }

// npmPackages returns the packages that the dashboard contains, which are those that
// are not only needed for development.
func npmPackages(web string) ([]component, error) {
	data, err := os.ReadFile(filepath.Join(web, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Version string
			Dev     bool
		}
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("package-lock.json: %w", err)
	}
	var list []component
	for path, p := range lock.Packages {
		if path == "" || p.Dev {
			continue
		}
		root := filepath.Join(web, filepath.FromSlash(path))
		_, name, _ := strings.Cut(path[strings.LastIndex(path, "node_modules/"):], "/")
		list = append(list, component{name: name, version: p.Version, root: root, dirs: []string{root}})
	}
	if len(list) == 0 {
		return nil, errors.New("package-lock.json names no package for the dashboard")
	}
	slices.SortFunc(list, byName)
	return list, nil
}

func npmVersion(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", err
	}
	var p struct{ Version string }
	err = json.Unmarshal(data, &p)
	return p.Version, err
}

var (
	licenseName = regexp.MustCompile(`(?i)^(licen[sc]e|copying|copyright|notice|patents)([-_.].*)?$`)
	sourceName  = regexp.MustCompile(`(?i)\.(go|js|ts)$`)
)

// licenseFiles looks in dirs, which are in root, and in every folder between them and root.
func licenseFiles(root string, dirs []string) ([]string, error) {
	folders := map[string]bool{root: true}
	for _, dir := range dirs {
		if rel, err := filepath.Rel(root, dir); err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("%s is not in %s", dir, root)
		}
		for ; !folders[dir]; dir = filepath.Dir(dir) {
			folders[dir] = true
		}
	}
	var files []string
	for folder := range folders {
		entries, err := os.ReadDir(folder)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() && licenseName.MatchString(e.Name()) && !sourceName.MatchString(e.Name()) {
				files = append(files, filepath.Join(folder, e.Name()))
			}
		}
	}
	slices.Sort(files)
	return files, nil
}

// document returns all texts. A component without a licence is an error.
func document(list []component) (string, error) {
	var b strings.Builder
	b.WriteString(intro)
	for _, c := range list {
		title := strings.TrimSpace(c.name + " " + c.version)
		files := c.files
		for i, f := range files {
			files[i] = filepath.Join(c.root, f)
		}
		if files == nil {
			var err error
			if files, err = licenseFiles(c.root, c.dirs); err != nil {
				return "", fmt.Errorf("%s: %w", title, err)
			}
		}
		licensed := false
		for _, f := range files {
			text, err := os.ReadFile(f)
			if err != nil {
				return "", fmt.Errorf("%s: %w", title, err)
			}
			if len(bytes.TrimSpace(text)) == 0 {
				continue
			}
			licensed = licensed || !strings.EqualFold(filepath.Base(f), "PATENTS")
			rel, err := filepath.Rel(c.root, f)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "\n%s\n%s (%s)\n%[1]s\n\n%[4]s\n", strings.Repeat("=", 80), title, filepath.ToSlash(rel), bytes.TrimSpace(text))
		}
		if !licensed {
			return "", fmt.Errorf("%s has no licence text in %s", title, c.root)
		}
	}
	return crlf(b.String()), nil
}

// crlf makes the text readable for every editor of Windows.
func crlf(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
}
