package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"optimus-sentinel/internal/client"
	"optimus-sentinel/internal/notify"
)

const usage = `Pemakaian:
  sentinel open [--port <n>] [--data <folder>]
  sentinel notify [--port <n>] [--data <folder>]

open membuka dashboard di browser. notify menampilkan alert baru sebagai notifikasi
desktop sampai dihentikan.
`

var commands = map[string]command{"open": openDashboard, "notify": showAlerts}

func openDashboard(ctx context.Context, o options, _, stderr io.Writer) int {
	url, err := o.client().DashboardURL(ctx)
	if err != nil {
		return failed(stderr, err)
	}
	// The output is dropped, because xdg-open quotes the URL and its code in errors.
	if err := exec.CommandContext(ctx, "xdg-open", url).Run(); err != nil {
		return failed(stderr, fmt.Errorf("browser tidak bisa dibuka dengan xdg-open: %w", err))
	}
	return 0
}

func showAlerts(ctx context.Context, o options, _, stderr io.Writer) int {
	path, err := notify.DefaultStatePath()
	if err != nil {
		return failed(stderr, err)
	}
	p := &notify.Poller{Source: o.client(), StatePath: path, Now: time.Now,
		Show: func(m notify.Message) error { return notify.Show(ctx, m) }}
	if err := poll(ctx, p, reporter(stderr)); err != nil {
		return failed(stderr, err)
	}
	return 0
}

func failed(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "Kesalahan: %v\n", err)
	if errors.Is(err, client.ErrNoToken) {
		fmt.Fprintln(stderr, "Pastikan service sentineld sudah pernah berjalan dan akun ini anggota grup sentinel. "+
			"Keanggotaan grup baru berlaku setelah masuk ulang ke desktop.")
	}
	return exitFailed
}
