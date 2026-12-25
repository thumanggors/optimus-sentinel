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
	"slices"
	"strings"
	"syscall"
	"unicode"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/app"
	"optimus-sentinel/internal/collector"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/service"
	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/store"
	"optimus-sentinel/internal/version"
)

const (
	secretEnv = collector.SecretEnv

	exitFailed = 1 // the run failed; for once also: no drives, or one has an error
	exitUsage  = 2 // nothing was read
)

const usage = `Pemakaian:
  sentineld run [--data <folder>]
  sentineld once --db <path> --smartctl <path absolut> [--webhook <url>]
  sentineld install (--user <DOMAIN\nama> | --session-user) [--smartctl <path absolut>]
                    [--use-existing-data]
  sentineld uninstall
  sentineld --version

run memantau terus sampai dihentikan:
  --data      folder data, berupa path absolut yang hanya bisa diubah admin;
              tanpa opsi ini dipakai folder bawaan

once membaca semua drive satu kali:
  --db        file database; foldernya dibuat bila belum ada
  --smartctl  path absolut ke program smartctl
  --webhook   URL tujuan alert; butuh rahasia di variabel ` + secretEnv + `

install memasang program ini sebagai service Windows yang berjalan sebagai SYSTEM,
lalu memulainya. uninstall menghentikan dan menghapus service itu tanpa menyentuh
folder data. Di Linux keduanya hanya menampilkan langkah untuk systemd.
  --user      akun yang boleh membaca token API
  --session-user
              pengganti --user: akun yang sedang login di sesi desktop ini
  --smartctl  path absolut ke smartctl, bila bukan di lokasi bawaan
  --use-existing-data
              pakai folder data yang sudah berisi; periksa dulu isinya, karena
              program tidak bisa memastikan siapa yang membuatnya

Perintah berikut dipakai oleh installer Windows:
  precheck    memeriksa apakah install dengan --session-user dan folder data yang
              sudah ada akan diterima, tanpa mengubah apa pun, lalu menampilkan akunnya
  check-data [--wait]
              memeriksa, tanpa mengubah apa pun, apakah database cocok dengan versi
              program ini dan sedang dipakai service; dengan --wait menunggu sampai
              15 detik
  close-app   menutup sentinel.exe dari folder program ini di semua sesi pengguna
  delete-data --yes
              menghapus folder data beserta histori dan pengaturannya, hanya bila
              service sudah dihapus

Jangan jalankan once pada database milik service atau run yang sedang berjalan:
alert yang baru ditandai sudah dilihat bisa terbuka lagi. Pakai file database
lain. run menolak folder data yang sedang dipakai service atau run lain.

Jalankan sebagai Administrator (Windows) atau root (Linux).
`

// Replaced in tests, which must never reach the real service manager.
var (
	installService   = service.Install
	uninstallService = service.Uninstall
	precheck         = service.Precheck
	checkData        = service.CheckData
	closeApp         = service.CloseApp
	deleteData       = service.DeleteData
)

func main() {
	if code, hosted := service.Host(func(ctx context.Context, ready func(), report io.Writer) int {
		return run(ctx, os.Args[1:], os.Getenv, io.Discard, report, ready)
	}); hosted {
		os.Exit(code)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr, nil)
	stop()
	os.Exit(code)
}

// run executes a command. The run command calls started, unless it is nil, once the
// monitoring has begun.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, started func()) int {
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
	case "run":
		return runService(ctx, args[1:], misuse, stdout, stderr, started)
	case "install", "uninstall", "precheck", "check-data", "close-app", "delete-data":
		if service.ManualSteps != "" {
			fmt.Fprint(stderr, service.ManualSteps)
			return exitUsage
		}
		switch args[0] {
		case "install":
			return install(args[1:], misuse, stdout, stderr)
		case "uninstall":
			return uninstall(args[1:], misuse, stdout, stderr)
		}
		return support(args[0], args[1:], misuse, stdout, stderr)
	case "--version":
		fmt.Fprintln(stdout, version.Version)
		return 0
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
		OnRepeat: func(name string) {
			fmt.Fprintf(stderr, "Peringatan: %q muncul lebih dari sekali dalam pemindaian. Hanya yang pertama dibaca, jadi mungkin ada drive yang tidak terpantau\n", name)
		},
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

	// A drive may be failing right now, so it is read even without a database.
	var dbErr error
	if a.Store, dbErr = openStore(*db); dbErr != nil {
		fmt.Fprintf(stderr, "Kesalahan: %v\nDrive tetap dibaca, tetapi hasilnya tidak disimpan dan tidak dibandingkan dengan histori.\n", dbErr)
	} else {
		defer a.Store.Close()
	}

	reports, err := a.RunOnce(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
	}
	return exitCode(reports, errors.Join(dbErr, err))
}

func runService(ctx context.Context, args []string, misuse func(string) int, stdout, stderr io.Writer, started func()) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "", "")
	given := false
	err := fs.Parse(args)
	fs.Visit(func(*flag.Flag) { given = true })
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case err != nil:
		return misuse("opsi tidak dikenal atau tidak punya nilai")
	case fs.NArg() > 0:
		return misuse("ada argumen berlebih")
	case given && !filepath.IsAbs(*data): // an empty one must not mean the default
		return misuse("--data harus berupa path absolut")
	}
	warn := func(msg string) { fmt.Fprintf(stderr, "Peringatan: %s\n", printable(msg)) }
	if err := service.Run(ctx, service.Options{DataDir: *data, Started: started, Report: warn}); err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
		return exitFailed
	}
	return 0
}

func install(args []string, misuse func(string) int, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o service.InstallOptions
	fs.StringVar(&o.User, "user", "", "")
	fs.BoolVar(&o.SessionUser, "session-user", false, "")
	fs.StringVar(&o.Smartctl, "smartctl", "", "")
	fs.BoolVar(&o.UseExistingData, "use-existing-data", false, "")
	err := fs.Parse(args)
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case err != nil:
		return misuse("opsi tidak dikenal atau tidak punya nilai")
	case fs.NArg() > 0:
		return misuse("ada argumen berlebih")
	case given["user"] && given["session-user"]:
		return misuse("--user dan --session-user tidak bisa dipakai bersama")
	case o.User == "" && !o.SessionUser:
		return misuse("--user atau --session-user wajib diisi")
	case given["smartctl"] && !filepath.IsAbs(o.Smartctl): // an empty one must not mean the default
		return misuse("--smartctl harus berupa path absolut")
	}
	done, err := installService(o)
	if err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
		return exitFailed
	}
	token := filepath.Join(platform.DefaultDataDir(), session.TokenFile)
	fmt.Fprintf(stdout, "Service %s terpasang dan berjalan.\nToken API ada di %s dan bisa dibaca oleh %s\n",
		service.Name, token, printable(done.Account))
	if done.TokenKept {
		fmt.Fprint(stdout, "Catatan: token yang sudah ada tetap dipakai, jadi siapa pun yang pernah membacanya masih bisa memakai API. "+
			"Untuk mencabut akses itu, jalankan uninstall, hapus api.token, lalu install lagi dengan --use-existing-data.\n")
	}
	return 0
}

func uninstall(args []string, misuse func(string) int, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) > 0 {
		return misuse("uninstall tidak punya opsi")
	}
	if err := uninstallService(); err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
		return exitFailed
	}
	fmt.Fprintf(stdout, "Service %s dihapus. Folder data %s tidak disentuh.\n", service.Name, platform.DefaultDataDir())
	return 0
}

// support runs the commands that only the installer needs.
func support(name string, args []string, misuse func(string) int, stdout, stderr io.Writer) int {
	var allowed []string
	if name == "delete-data" {
		allowed = []string{"--yes"}
	}
	wait := name == "check-data" && slices.Equal(args, []string{"--wait"})
	if !wait && !slices.Equal(args, allowed) {
		return misuse(strings.Join(append([]string{"pemakaian yang benar: sentineld", name}, allowed...), " "))
	}
	var done string
	var err error
	switch name {
	case "precheck": // the installer reads the account from this
		done, err = precheck()
		done = printable(done)
	case "check-data": // the installer reads these lines
		var s store.State
		s, err = checkData(wait)
		done = fmt.Sprintf("state=%s\nin-use=%s\nbackup=%s", schemaState(s), map[bool]string{true: "yes", false: "no"}[s.InUse], printable(s.Backup))
	case "close-app":
		var n int
		n, err = closeApp()
		done = fmt.Sprintf("Aplikasi yang ditutup: %d", n)
	case "delete-data":
		err = deleteData()
		done = fmt.Sprintf("Folder data %s dihapus.", platform.DefaultDataDir())
	}
	if err != nil {
		fmt.Fprintf(stderr, "Kesalahan: %s\n", printable(err.Error()))
		return exitFailed
	}
	fmt.Fprintln(stdout, done)
	return 0
}

func schemaState(s store.State) string {
	switch {
	case !s.Exists:
		return "missing"
	case s.Version < s.Supported:
		return "older"
	case s.Version > s.Supported:
		return "newer"
	}
	return "ready"
}

func openStore(path string) (*store.Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("folder database tidak bisa dibuat: %w", err)
	}
	s, err := store.Open(path)
	if err != nil {
		return nil, fmt.Errorf("database tidak bisa dibuka: %w", err)
	}
	return s, nil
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
			line("Data", "usang, tidak ada pembacaan yang berhasil dalam 24 jam terakhir")
		}
		if len(r.Assessment.Reasons) == 0 {
			line("Alasan", "tidak ada aturan yang terpicu")
		} else {
			line("Alasan", "")
			for _, reason := range r.Assessment.Reasons {
				fmt.Fprintf(w, "    - %s\n", printable(reason.Message))
			}
		}
		line("Keausan", wearText(r))
		if r.Err != nil {
			line("Kesalahan", printable(r.Err.Error()))
		}
	}
}

// wearText describes the remaining wear life, which is not a failure date.
func wearText(r app.DeviceReport) string {
	w := r.Assessment.Wear
	switch {
	case r.Device.Kind == "HDD":
		return "tidak ada perkiraan untuk HDD"
	case w.OverFiveYears:
		return "perkiraan sisa lebih dari 5 tahun"
	case w.Available:
		return fmt.Sprintf("perkiraan sisa %d sampai %d hari", w.MinDays, w.MaxDays)
	case w.Reason != "":
		return "belum bisa diperkirakan (" + w.Reason + ")"
	}
	return "belum bisa diperkirakan"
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
