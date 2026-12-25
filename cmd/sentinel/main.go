// Command sentinel is the program of the user: it opens the dashboard and shows
// alerts on the desktop. It needs no administrator rights.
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
	"time"

	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/notify"
	"optimus-sentinel/internal/platform"
	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/version"
)

const (
	defaultPort = 47800
	pollEvery   = 30 * time.Second

	// linkCommand is what the installer registers for the URL scheme of the toasts.
	linkCommand = "link"

	exitFailed = 1
	exitUsage  = 2
)

const optionsUsage = `
  --port <n>       port API service, bila bukan 47800
  --data <folder>  folder data service, berupa path absolut, bila bukan folder bawaan
  --version        tampilkan versi saja
`

type options struct {
	port int
	data string
}

func (o options) client() *client.Client {
	return client.New(o.port, filepath.Join(o.data, session.TokenFile))
}

// command returns the exit code. The commands of each system are in run_*.go; the
// one without a name runs if none is given.
type command func(ctx context.Context, o options, stdout, stderr io.Writer) int

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Messages do not quote arguments, like those of sentineld.
	misuse := func(msg string) int {
		fmt.Fprintf(stderr, "Kesalahan: %s\n\n%s", msg, usage+optionsUsage)
		return exitUsage
	}
	help := func() int {
		fmt.Fprint(stdout, usage+optionsUsage)
		return 0
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(stdout, version.Version)
		return 0
	}
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if args[0] == "help" {
			return help()
		}
		if name, args = args[0], args[1:]; name == "" {
			return misuse("perintah tidak dikenal")
		}
	}
	if name == linkCommand { // from any website: whatever else is there has no meaning
		args = nil
	}

	fs := flag.NewFlagSet("sentinel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o options
	fs.IntVar(&o.port, "port", defaultPort, "")
	fs.StringVar(&o.data, "data", platform.DefaultDataDir(), "")
	err := fs.Parse(args)
	execute, known := commands[name]
	switch {
	case errors.Is(err, flag.ErrHelp):
		return help()
	case !known && name == "":
		return misuse("perintah belum diberikan")
	case !known:
		return misuse("perintah tidak dikenal")
	case err != nil:
		return misuse("opsi tidak dikenal atau nilainya tidak valid")
	case fs.NArg() > 0:
		return misuse("ada argumen berlebih")
	case o.port < 1 || o.port > 65535:
		return misuse("--port harus antara 1 dan 65535")
	case !filepath.IsAbs(o.data):
		return misuse("--data harus berupa path absolut")
	}
	return execute(ctx, o, stdout, stderr)
}

// poll runs p until ctx ends, and calls onStep after each step. It returns
// client.ErrNoToken at once if this account cannot read the token at the start.
// When that happens later, it counts as a lost connection, so that the user hears
// that alerts have stopped.
func poll(ctx context.Context, p *notify.Poller, onStep func(error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	first := true
	var noToken error
	p.OnStep = func(err error) {
		if first && errors.Is(err, client.ErrNoToken) {
			noToken = err
			cancel()
			return
		}
		first = false
		onStep(err)
	}
	p.Run(ctx, pollEvery)
	return noToken
}

// reporter returns a function that writes the results of steps to w, leaving out
// those that are the same as the one before.
func reporter(w io.Writer) func(error) {
	last := ""
	return func(err error) {
		text := ""
		if err != nil {
			text = strings.ReplaceAll(err.Error(), "\n", "; ")
		}
		switch {
		case text == last:
		case text == "":
			fmt.Fprintln(w, "Berjalan normal lagi")
		default:
			fmt.Fprintf(w, "Peringatan: %s\n", text)
		}
		last = text
	}
}
