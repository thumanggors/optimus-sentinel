package main

import (
	"context"
	"fmt"
	"io"
)

const usage = `Pemakaian:
  sentinel [--port <n>] [--data <folder>]

Jendela aplikasi untuk Windows belum tersedia.
`

var commands = map[string]command{"": unavailable}

func unavailable(_ context.Context, _ options, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "Perintah ini belum tersedia di Windows.")
	return exitUsage
}
