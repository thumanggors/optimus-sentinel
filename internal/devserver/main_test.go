package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/store"
)

type running struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan string
	done  chan error
}

func startServer(t *testing.T, args ...string) *running {
	inR, inW := io.Pipe()
	r := startWith(t, t.Context(), inR, args...)
	r.in = inW
	return r
}

func startWith(t *testing.T, ctx context.Context, in io.Reader, args ...string) *running {
	outR, outW := io.Pipe()
	r := &running{t: t, lines: make(chan string, 100), done: make(chan error, 1)}
	go func() {
		err := run(ctx, args, in, outW)
		outW.Close()
		r.done <- err
	}()
	go func() {
		for s := bufio.NewScanner(outR); s.Scan(); {
			r.lines <- s.Text()
		}
		close(r.lines)
	}()
	return r
}

// value waits for the line with this label.
func (r *running) value(label string) string {
	r.t.Helper()
	timeout := time.After(time.Minute)
	for {
		select {
		case line, ok := <-r.lines:
			if !ok {
				r.t.Fatalf("no %q: %v", label, <-r.done)
			}
			if v, found := strings.CutPrefix(line, label+": "); found {
				return v
			}
		case <-timeout:
			r.t.Fatalf("no %q", label)
		}
	}
}

func (r *running) quit() {
	r.t.Helper()
	io.WriteString(r.in, "q\n")
	if err := <-r.done; err != nil {
		r.t.Error(err)
	}
}

type driveID struct{ ID string }

func (r *running) drives(url string) []driveID {
	r.t.Helper()
	_, _, drives := r.open(url)
	return drives
}

// open opens the URL as the page does, and returns the session and the drives.
func (r *running) open(url string) (base, key string, drives []driveID) {
	r.t.Helper()
	base, code, ok := strings.Cut(url, "/#code=")
	if !ok {
		r.t.Fatalf("URL %q", url)
	}
	var opened struct{ Session string }
	r.fetch("POST", base+"/api/session", "", `{"code": "`+code+`"}`, &opened)
	var list struct{ Drives []driveID }
	r.fetch("GET", base+"/api/drives", opened.Session, "", &list)
	return base, opened.Session, list.Drives
}

func (r *running) fetch(method, url, key, body string, out any) {
	r.t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil || resp.StatusCode != 200 {
		r.t.Fatalf("%s: %d %v", url, resp.StatusCode, err)
	}
}

func TestServesSampleDrives(t *testing.T) {
	r := startServer(t)
	folder, port, first := r.value("Folder"), r.value("Port"), r.value("URL")
	if !strings.HasPrefix(first, "http://127.0.0.1:"+port+"/") {
		t.Errorf("port %s, URL %s", port, first)
	}
	if _, err := os.Stat(filepath.Join(folder, "api.token")); err != nil {
		t.Error(err)
	}
	base, key, drives := r.open(first)
	if len(drives) != 5 {
		t.Errorf("%d drives", len(drives))
	}
	var defaults []bool
	for _, d := range drives {
		var detail struct {
			Limits struct{ Default bool } `json:"temperature_limits"`
		}
		r.fetch("GET", base+"/api/drives/"+d.ID, key, "", &detail)
		defaults = append(defaults, detail.Limits.Default)
	}
	slices.SortFunc(defaults, func(a, b bool) int { return strings.Compare(strconv.FormatBool(a), strconv.FormatBool(b)) })
	io.WriteString(r.in, "\n")
	if second := r.value("URL"); second == first || len(r.drives(second)) != 5 {
		t.Errorf("second URL %s", second)
	}
	r.quit()
	if want := []bool{false, false, false, true, true}; !slices.Equal(defaults, want) {
		t.Errorf("drives with default temperature limits: %v, want %v", defaults, want)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("folder left behind: %v", err)
	}
}

func TestEmpty(t *testing.T) {
	r := startServer(t, "--empty")
	if n := len(r.drives(r.value("URL"))); n != 0 {
		t.Errorf("%d drives", n)
	}
	r.quit()
}

// Without a terminal, stdin is at its end from the start.
func TestRunsUntilCancelledWithoutInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := startWith(t, ctx, strings.NewReader(""), "--empty")
	r.drives(r.value("URL"))
	select {
	case err := <-r.done:
		t.Fatalf("stopped: %v", err)
	default:
	}
	cancel()
	if err := <-r.done; err != nil {
		t.Error(err)
	}
}

func TestCancelledWhileStarting(t *testing.T) {
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := new(bytes.Buffer)
	if err := run(ctx, nil, strings.NewReader(""), out); err != nil || out.Len() > 0 {
		t.Errorf("%v, output %q", err, out)
	}
	if left, err := os.ReadDir(temp); err != nil || len(left) > 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

func TestSeedingCanBeCancelled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := seed(ctx, db, path, time.Now()); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestRefusesThePortOfTheService(t *testing.T) {
	for _, args := range [][]string{{"--port", "47800"}, {"--port", "-1"}, {"extra"}} {
		if err := run(t.Context(), args, strings.NewReader(""), io.Discard); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestSampleData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	if err := seed(t.Context(), db, path, now); err != nil {
		t.Fatal(err)
	}
	devices, err := db.Devices()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{} // status and last reading by model
	for _, d := range devices {
		if !strings.HasPrefix(d.Model, "Contoh ") || d.Serial != "" && !strings.HasPrefix(d.Serial, "CONTOH-") {
			t.Errorf("not marked as a sample: %q %q", d.Model, d.Serial)
		}
		a, _, ok, err := db.LatestAssessment(d.ID)
		if err != nil || !ok {
			t.Fatalf("%s: no assessment: %v", d.Model, err)
		}
		read, last, err := db.LatestSnapshots(d.ID)
		if err != nil || read == nil {
			t.Fatalf("%s: no reading: %v", d.Model, err)
		}
		if last.Status == "ok" && now.Sub(last.TakenAt) >= step {
			t.Errorf("%s: last read at %s", d.Model, last.TakenAt)
		}
		got[d.Model] = string(a.Status) + " " + string(last.Status)
		if m := read.Metrics; d.Protocol == "ATA" && (m.PercentageUsed != nil || m.MediaErrors != nil || m.ReallocatedSectors == nil) {
			t.Errorf("%s: metrics of another protocol: %+v", d.Model, m)
		}

		history, err := db.History(d.ID, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(samples, func(s sample) bool { return s.device.Model == d.Model })
		if want := historyOf(d.ID, samples[i], now.Add(-length).UTC()); !reflect.DeepEqual(history, want) {
			t.Errorf("%s: the history was not stored as it is", d.Model)
		}
		gaps := 0
		for i, s := range history[1:] {
			switch gap := s.TakenAt.Sub(history[i].TakenAt); {
			case gap == 9*time.Hour:
				gaps++
			case gap != step:
				t.Errorf("%s: %s between two readings", d.Model, gap)
			}
		}
		if span := now.Sub(history[0].TakenAt); gaps != 1 || span < 30*24*time.Hour || last.TakenAt.After(now) {
			t.Errorf("%s: %d gaps in %s", d.Model, gaps, span)
		}
	}
	want := map[string]string{
		"Contoh NVMe 1TB":        "no_issues ok",
		"Contoh SSD SATA 500GB":  "elevated_risk ok",
		"Contoh NVMe 2TB":        "critical ok",
		"Contoh HDD 4TB":         "attention standby",
		"Contoh USB tanpa SMART": "unknown failed",
	}
	for model, w := range want {
		if got[model] != w {
			t.Errorf("%s: %q, want %q", model, got[model], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("drives %v", got)
	}

	alerts, err := db.Alerts(store.AlertFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[any]bool{}
	for i, a := range alerts {
		seen[a.Severity], seen[a.State] = true, true
		if (a.State == "resolved") != !a.ResolvedAt.IsZero() || a.OpenedAt.After(now) || a.ResolvedAt.After(now) {
			t.Errorf("alert %+v", a)
		}
		if i > 0 && a.OpenedAt.After(alerts[i-1].OpenedAt) {
			t.Errorf("alert %d opened after a newer one", a.ID)
		}
	}
	for _, v := range []any{alert.Info, alert.Warning, alert.Critical, alert.State("open"), alert.State("acknowledged"), alert.State("resolved")} {
		if !seen[v] {
			t.Errorf("no alert with %v", v)
		}
	}
}
