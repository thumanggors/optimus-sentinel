// Command sentineld monitors drive health. It only ever reads from the drives.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

const (
	secretEnv = "SENTINEL_WEBHOOK_SECRET"

	exitFailed = 1 // the run failed, found no drives, or a drive has an error
	exitUsage  = 2 // nothing was read
)

const usage = `Pemakaian:
  sentineld once --db <path> --smartctl <path absolut> [--webhook <url>]

  --db        file database; foldernya dibuat bila belum ada
  --smartctl  path absolut ke program smartctl
  --webhook   URL tujuan alert; butuh rahasia di variabel ` + secretEnv + `

Jalankan sebagai Administrator (Windows) atau root (Linux).
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	// Messages must not quote arguments: a misplaced one may be the webhook URL.
	misuse := func(msg string) int {
		fmt.Fprintf(stderr, "Kesalahan: %s\n\n%s", msg, usage)
		return exitUsage
	}
	if len(args) == 0 {
		return misuse("perintah belum diberikan")
	}
	switch args[0] {
	case "once":
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		return misuse("perintah tidak dikenal")
	}

	fs := flag.NewFlagSet("once", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	db := fs.String("db", "", "")
	smartctl := fs.String("smartctl", "", "")
	webhook := fs.String("webhook", "", "")
	switch err := fs.Parse(args[1:]); {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case err != nil:
		return misuse("opsi tidak dikenal atau tidak punya nilai")
	case fs.NArg() > 0:
		return misuse("ada argumen berlebih")
	case *db == "":
		return misuse("--db wajib diisi")
	case *smartctl == "":
		return misuse("--smartctl wajib diisi")
	}

	source, err := collector.NewSmartctl(*smartctl, nil)
	if err != nil {
		return misuse("--smartctl harus berupa path absolut di komputer ini")
	}
	source.OnSkip = func(name string) {
		fmt.Fprintf(stderr, "Peringatan: drive %q dilewati karena namanya tidak didukung\n", name)
	}
	a := &app.App{
		Collector: source,
		OnReports: func(r []app.DeviceReport) { printReports(stdout, r) },
	}
	if *webhook != "" {
		secret := getenv(secretEnv)
		if secret == "" {
			return misuse("--webhook butuh rahasia di variabel " + secretEnv)
		}
		if alert.ValidateURL(*webhook) != nil {
			return misuse("--webhook harus berupa URL https yang valid (http hanya untuk localhost dan 127.0.0.1)")
		}
		a.Notifier = alert.Webhook{URL: *webhook, Secret: []byte(secret)}
	}

	if err := os.MkdirAll(filepath.Dir(*db), 0o750); err != nil {
		fmt.Fprintf(stderr, "Folder database tidak bisa dibuat: %v\n", err)
		return exitFailed
	}
	if a.Store, err = store.Open(*db); err != nil {
		fmt.Fprintf(stderr, "Database tidak bisa dibuka: %v\n", err)
		return exitFailed
	}
	defer a.Store.Close()

	reports, err := a.RunOnce(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
	}
	return exitCode(reports, err)
}

// exitCode treats finding no drives as a failure: nothing is being monitored.
func exitCode(reports []app.DeviceReport, err error) int {
	if err != nil || len(reports) == 0 {
		return exitFailed
	}
	for _, r := range reports {
		if r.Err != nil {
			return exitFailed
		}
	}
	return 0
}

var readLabels = map[model.ReadStatus]string{
	"ok":      "terbaca",
	"standby": "standby, dilewati agar tidak terbangun",
	"failed":  "gagal dibaca",
}

var healthLabels = map[scoring.Status]string{
	"no_issues":     "Tidak ada tanda masalah",
	"attention":     "Perlu diperhatikan",
	"elevated_risk": "Risiko meningkat, pastikan backup",
	"critical":      "Kritis, backup sekarang",
}

var confidenceLabels = map[scoring.Confidence]string{"high": "tinggi", "medium": "sedang"}

func printReports(w io.Writer, reports []app.DeviceReport) {
	if len(reports) == 0 {
		fmt.Fprintln(w, "Tidak ada drive yang ditemukan. Pastikan perintah dijalankan sebagai Administrator atau root.")
		return
	}
	for i, r := range reports {
		if i > 0 {
			fmt.Fprintln(w)
		}
		name := printable(r.Device.Model)
		if name == "" {
			name = "Model tidak tersedia"
		}
		fmt.Fprintf(w, "%s (%s)\n", name, printable(r.Device.Path))
		line := func(label, value string) { fmt.Fprintf(w, "  %-10s: %s\n", label, value) }

		line("Pembacaan", readLabels[r.Status])
		health, ok := healthLabels[r.Assessment.Status]
		if !ok {
			health = "Tidak bisa dinilai"
		}
		line("Status", health)
		score := "tidak tersedia"
		if r.Assessment.Score != nil {
			score = fmt.Sprintf("%d dari 100", *r.Assessment.Score)
		}
		line("Skor", score)
		confidence, ok := confidenceLabels[r.Assessment.Confidence]
		if !ok {
			confidence = "rendah"
		}
		line("Keyakinan", confidence)
		if r.Assessment.Stale {
			line("Data", "usang, pembacaan berhasil terakhir lebih dari 24 jam lalu")
		}
		if len(r.Assessment.Reasons) == 0 {
			line("Alasan", "tidak ada aturan yang terpicu")
		} else {
			line("Alasan", "")
			for _, reason := range r.Assessment.Reasons {
				fmt.Fprintf(w, "    - %s\n", printable(reason.Message))
			}
		}
		if r.Err != nil {
			line("Kesalahan", printable(r.Err.Error()))
		}
	}
}

// printable keeps text reported by a drive from controlling the terminal.
func printable(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s))
}
