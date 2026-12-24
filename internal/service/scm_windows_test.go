package service

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

// hosted runs a handler the way the svc package does, without a manager.
type hosted struct {
	t        *testing.T
	requests chan svc.ChangeRequest
	states   chan svc.Status
	reports  chan string
	exit     chan uint32
}

func host(t *testing.T, program Program) *hosted {
	h := &hosted{t, make(chan svc.ChangeRequest), make(chan svc.Status), make(chan string, 1), make(chan uint32, 1)}
	go func() {
		_, code := (&handler{program: program, report: func(msg string) { h.reports <- msg }}).Execute(nil, h.requests, h.states)
		h.exit <- code
	}()
	return h
}

func (h *hosted) state(want svc.State, accepts svc.Accepted) {
	h.t.Helper()
	select {
	case s := <-h.states:
		if s.State != want || s.Accepts != accepts {
			h.t.Fatalf("status %+v, want state %d", s, want)
		}
	case <-time.After(10 * time.Second):
		h.t.Fatalf("no status, want state %d", want)
	}
}

func (h *hosted) send(cmd svc.Cmd) {
	h.t.Helper()
	select {
	case h.requests <- svc.ChangeRequest{Cmd: cmd, CurrentStatus: svc.Status{State: svc.Running, Accepts: accepted}}:
	case <-time.After(10 * time.Second):
		h.t.Fatal("request not taken")
	}
}

func (h *hosted) code() uint32 {
	h.t.Helper()
	select {
	case c := <-h.exit:
		return c
	case <-time.After(10 * time.Second):
		h.t.Fatal("still running")
		return 0
	}
}

const accepted = svc.AcceptStop | svc.AcceptShutdown

func TestHandlerStops(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		start, finish := make(chan struct{}), make(chan struct{})
		h := host(t, func(ctx context.Context, ready func(), _ io.Writer) int {
			<-start
			ready()
			<-ctx.Done()
			<-finish
			return 0
		})
		h.state(svc.StartPending, 0)
		close(start)
		h.state(svc.Running, accepted)
		h.send(svc.Interrogate)
		h.state(svc.Running, accepted)
		h.send(cmd)
		h.state(svc.StopPending, 0)
		h.send(cmd) // must neither block nor report another status
		close(finish)
		if code := h.code(); code != 0 || len(h.reports) != 0 {
			t.Errorf("code %d, %d reports", code, len(h.reports))
		}
	}
}

// The exit code is what makes the manager restart the service.
func TestHandlerReportsAFailure(t *testing.T) {
	h := host(t, func(_ context.Context, _ func(), report io.Writer) int {
		fmt.Fprintln(report, "Kesalahan: folder data ditolak")
		return 1
	})
	h.state(svc.StartPending, 0)
	if code := h.code(); code != 1 {
		t.Errorf("code %d", code)
	}
	if got := <-h.reports; !strings.Contains(got, "folder data ditolak") {
		t.Errorf("report %q", got)
	}
}

// A stop that was asked for must not lead to a restart.
func TestHandlerFailureWhileStopping(t *testing.T) {
	h := host(t, func(ctx context.Context, ready func(), report io.Writer) int {
		ready()
		<-ctx.Done()
		fmt.Fprint(report, "x")
		return 1
	})
	h.state(svc.StartPending, 0)
	h.state(svc.Running, accepted)
	h.send(svc.Stop)
	h.state(svc.StopPending, 0)
	if code := h.code(); code != 0 || <-h.reports != "x" {
		t.Errorf("code %d", code)
	}
}

// Ending without being asked leaves the drives unwatched, whatever the code says.
func TestHandlerUnexpectedEnd(t *testing.T) {
	h := host(t, func(context.Context, func(), io.Writer) int { return 0 })
	h.state(svc.StartPending, 0)
	if code := h.code(); code == 0 || <-h.reports == "" {
		t.Error("counts as a success")
	}
}

// A service that runs with a problem says so now, and not when it ends.
func TestHandlerReportsAProblemAtTheStart(t *testing.T) {
	h := host(t, func(ctx context.Context, ready func(), report io.Writer) int {
		fmt.Fprintln(report, "Peringatan: database rusak")
		ready()
		<-ctx.Done()
		return 0
	})
	h.state(svc.StartPending, 0)
	h.state(svc.Running, accepted)
	select {
	case got := <-h.reports:
		if got != "Peringatan: database rusak" {
			t.Errorf("report %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no report while running")
	}
	h.send(svc.Stop)
	h.state(svc.StopPending, 0)
	if code := h.code(); code != 0 || len(h.reports) != 0 {
		t.Errorf("code %d, %d more reports", code, len(h.reports))
	}
}
