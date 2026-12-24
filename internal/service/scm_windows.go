package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	startWithin = time.Minute
	endWithin   = 30 * time.Second // Run needs up to 10 seconds
	pollEvery   = 300 * time.Millisecond
	eventID     = 1 // the event source knows 1 to 1000
)

// scm is the Service Control Manager of this machine.
type scm struct{}

func serviceConfig() mgr.Config {
	return mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		ServiceStartName: "LocalSystem",
		DisplayName:      "Optimus Sentinel",
		Description:      "Memantau kesehatan SSD dan HDD.",
	}
}

// recoveryActions restarts the service. The last action applies to every failure
// after it as well.
func recoveryActions() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Minute}}
}

func connect() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, fmt.Errorf("butuh hak admin, jalankan dari terminal Administrator: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("pengelola service Windows tidak bisa dihubungi: %w", err)
	}
	return m, nil
}

// with calls f with the service.
func with(name string, f func(*mgr.Service) error) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("service %s tidak bisa dibuka: %w", name, err)
	}
	defer s.Close()
	return f(s)
}

func (scm) Exists(name string) (bool, error) {
	err := with(name, func(*mgr.Service) error { return nil })
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, nil
	}
	return err == nil, err
}

func (scm) Create(name, exe string, args []string) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.CreateService(name, exe, serviceConfig(), args...) // quotes exe if needed
	if err != nil {
		return fmt.Errorf("service %s tidak bisa dibuat: %w", name, err)
	}
	defer s.Close()
	err = s.SetRecoveryActions(recoveryActions(), uint32((24 * time.Hour).Seconds()))
	if err == nil {
		// Otherwise only a crash counts, and not an exit with an error code.
		err = s.SetRecoveryActionsOnNonCrashFailures(true)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("pemulihan otomatis service tidak bisa diatur: %w", err), s.Delete())
	}
	// Without a source the messages still arrive, with a remark by Windows. It
	// may be left from an earlier installation.
	_ = eventlog.InstallAsEventCreate(name, eventlog.Error|eventlog.Warning|eventlog.Info)
	return nil
}

func (scm) Start(name string) error {
	return with(name, func(s *mgr.Service) error {
		if err := s.Start(); err != nil {
			return fmt.Errorf("service %s tidak bisa dimulai: %w", name, err)
		}
		for end := time.Now().Add(startWithin); time.Now().Before(end); time.Sleep(pollEvery) {
			st, err := s.Query()
			switch {
			case err != nil:
				return fmt.Errorf("keadaan service %s tidak bisa dibaca: %w", name, err)
			case st.State == svc.Running:
				return nil
			case st.State == svc.Stopped:
				return fmt.Errorf("service %s berhenti saat dimulai, sebabnya ada di Event Viewer (Windows Logs, Application)", name)
			}
		}
		return fmt.Errorf("service %s belum berjalan setelah %v", name, startWithin)
	})
}

func (scm) Stop(name string) error {
	return with(name, func(s *mgr.Service) error {
		var last error
		for end := time.Now().Add(endWithin); time.Now().Before(end); time.Sleep(pollEvery) {
			st, err := s.Query()
			switch {
			case err != nil:
				return fmt.Errorf("keadaan service %s tidak bisa dibaca: %w", name, err)
			case st.State == svc.Stopped:
				return nil
			case st.State != svc.StopPending:
				// Refused while the service is starting, so it is tried again.
				_, last = s.Control(svc.Stop)
			}
		}
		return errors.Join(fmt.Errorf("service %s belum berhenti setelah %v", name, endWithin), last)
	})
}

func (scm) Delete(name string) error {
	return with(name, func(s *mgr.Service) error {
		if err := s.Delete(); err != nil {
			return fmt.Errorf("service %s tidak bisa dihapus: %w", name, err)
		}
		_ = eventlog.Remove(name) // only affects how old messages are shown
		return nil
	})
}

// Host runs program under the Service Control Manager if that started this
// process. Otherwise it does nothing and hosted is false.
func Host(program Program) (code int, hosted bool) {
	is, err := svc.IsWindowsService()
	if err != nil {
		// If this is a service after all, Windows will give up on it.
		reportEvent("tidak bisa dipastikan apakah program dijalankan sebagai service: " + err.Error())
	}
	if err != nil || !is {
		return 0, false
	}
	h := &handler{program: program, report: reportEvent}
	if err := svc.Run(Name, h); err != nil {
		reportEvent("service tidak bisa dijalankan: " + err.Error())
		return 1, true
	}
	return int(h.code), true
}

// reportEvent writes to the event log of Windows, which needs no data folder.
func reportEvent(msg string) {
	l, err := eventlog.Open(Name)
	if err != nil {
		return // there is nowhere left to say so
	}
	defer l.Close()
	_ = l.Error(eventID, strings.ReplaceAll(msg, "\x00", " "))
}

// handler speaks the service protocol for program.
type handler struct {
	program Program
	report  func(msg string)
	code    uint32
}

func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending, WaitHint: uint32(startWithin.Milliseconds())}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}, 1), make(chan int, 1)
	var messages messages
	go func() { done <- h.program(ctx, func() { ready <- struct{}{} }, &messages) }()

	stopping := false
	for {
		select {
		case <-ready:
			if msg := messages.take(); msg != "" {
				h.report(msg)
			}
			if !stopping {
				status <- svc.Status{State: svc.Running, Accepts: accepts}
			}
		case r := <-requests:
			switch {
			case r.Cmd == svc.Interrogate:
				status <- r.CurrentStatus
			case (r.Cmd == svc.Stop || r.Cmd == svc.Shutdown) && !stopping:
				stopping = true
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(endWithin.Milliseconds())}
				cancel()
			}
		case code := <-done:
			msg := messages.take()
			if msg == "" && !stopping {
				msg = "pemantauan berhenti tanpa diminta"
			}
			if msg != "" {
				h.report(msg)
			}
			if stopping {
				return true, 0 // any other code would make Windows restart it
			}
			h.code = uint32(max(code, 1))
			return true, h.code
		}
	}
}

// messages collects what a program reports. It may be used concurrently.
type messages struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (m *messages) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.Write(p)
}

// take returns what was written since the last call.
func (m *messages) take() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.b.Reset()
	return strings.TrimSpace(m.b.String())
}
