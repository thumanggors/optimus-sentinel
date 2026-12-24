// Command devserver serves the dashboard and the API with made up drives, for
// development and for tests in a browser. It is not part of a release: nothing can
// import a main package. It sends no alerts, also when a webhook is saved.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"optimus-sentinel/internal/api"
	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/config"
	"optimus-sentinel/internal/session"
	"optimus-sentinel/internal/store"
)

const servicePort = 47800 // belongs to the real service

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run serves until ctx is cancelled or in says "q". Every other line of in asks for
// a new URL. The end of in changes nothing.
func run(ctx context.Context, args []string, in io.Reader, out io.Writer) (err error) {
	flags := flag.NewFlagSet("devserver", flag.ContinueOnError)
	port := flags.Int("port", 0, "port di 127.0.0.1, 0 = port bebas")
	empty := flags.Bool("empty", false, "mulai tanpa drive")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || *port < 0 || *port > 65535 || *port == servicePort {
		return fmt.Errorf("opsi tidak valid: --port harus antara 0 dan 65535 selain %d, tanpa argumen lain", servicePort)
	}
	ln, err := listen(*port)
	if err != nil {
		return err
	}
	defer ln.Close()
	actual := ln.Addr().(*net.TCPAddr).Port

	dir, err := os.MkdirTemp("", "sentinel-dev-*")
	if err != nil {
		return err
	}
	defer func() {
		if ctx.Err() != nil {
			err = nil // being stopped while starting is no failure
		}
		err = errors.Join(err, os.RemoveAll(dir))
	}()
	token, err := api.EnsureToken(dir)
	if err != nil {
		return err
	}
	// The interval at which the samples are spaced.
	c, err := config.Load(dir)
	if err != nil {
		return err
	}
	c.Port, c.IntervalMinutes = actual, int(step/time.Minute)
	if err := config.Save(dir, c); err != nil {
		return err
	}
	dbPath := filepath.Join(dir, "sentinel.db")
	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if !*empty {
		if err := seed(ctx, db, dbPath, time.Now()); err != nil {
			return err
		}
	}

	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: api.New(api.Deps{Store: db, Token: token,
		Port: actual, DataDir: dir, OnError: func(err error) { log.Print(err) }})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	defer func() {
		within, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if server.Shutdown(within) != nil {
			server.Close()
		}
	}()

	fmt.Fprintf(out, "Folder: %s\nPort: %d\n", dir, actual)
	dashboard := client.New(actual, filepath.Join(dir, session.TokenFile))
	printURL := func() error {
		url, err := dashboard.DashboardURL(ctx)
		if err == nil {
			fmt.Fprintf(out, "URL: %s\n", url)
		}
		return err
	}
	if err := printURL(); err != nil {
		return err
	}
	fmt.Fprintln(out, "URL berlaku satu menit untuk satu kali buka. Tekan Enter untuk URL baru, q lalu Enter untuk berhenti.")

	lines := make(chan string)
	go func() {
		for s := bufio.NewScanner(in); s.Scan(); {
			select {
			case lines <- s.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-served:
			return err
		case line := <-lines:
			if strings.TrimSpace(line) == "q" {
				return nil
			}
			if err := printURL(); err != nil {
				return err
			}
		}
	}
}

// listen never takes the port of the service, which a free port could turn out to be.
func listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil || ln.Addr().(*net.TCPAddr).Port != servicePort {
		return ln, err
	}
	defer ln.Close() // held until another one is found
	return listen(port)
}
