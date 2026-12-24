package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	callTimeout = 30 * time.Second
	// How long to wait for output pipes after smartctl exits or is killed.
	pipeWait = 2 * time.Second

	// smartctl exit status bits that mean no usable data was read.
	exitBadCommandLine = 0x01
	exitOpenFailed     = 0x02
	exitFatal          = exitBadCommandLine | exitOpenFailed
)

// deviceName keeps a name from being read by smartctl as an option.
var deviceName = regexp.MustCompile(`^/dev/[A-Za-z0-9/_,]+$`)

// Runner runs a program and returns its stdout and exit status. A non-zero
// status is not an error.
type Runner func(ctx context.Context, path string, args ...string) (stdout []byte, exit int, err error)

// Smartctl collects through smartctl. It runs elevated, so it only ever passes
// "--scan --json" and "--json -a -n standby <device>".
type Smartctl struct {
	path string
	run  Runner
}

var _ Collector = (*Smartctl)(nil)

// NewSmartctl requires an absolute path so that PATH cannot choose the binary.
// A nil run executes the program with os/exec.
func NewSmartctl(absPath string, run Runner) (*Smartctl, error) {
	if !filepath.IsAbs(absPath) {
		return nil, fmt.Errorf("smartctl path %q is not absolute", absPath)
	}
	if run == nil {
		run = execRunner
	}
	return &Smartctl{path: absPath, run: run}, nil
}

func (s *Smartctl) Scan(ctx context.Context) ([]DeviceRef, error) {
	out, exit, err := s.call(ctx, "--scan", "--json")
	if err != nil {
		return nil, fmt.Errorf("smartctl scan: %w", err)
	}
	if exit&exitFatal != 0 {
		return nil, fmt.Errorf("smartctl scan: exit status %d: %s", exit, messages(out))
	}
	var doc struct {
		Devices []DeviceRef `json:"devices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("smartctl scan: %w", err)
	}
	var refs []DeviceRef
	for _, d := range doc.Devices {
		if deviceName.MatchString(d.Name) {
			refs = append(refs, d)
		}
	}
	return refs, nil
}

func (s *Smartctl) Read(ctx context.Context, ref DeviceRef) (RawReading, error) {
	if !deviceName.MatchString(ref.Name) {
		return RawReading{}, fmt.Errorf("unsafe device name %q", ref.Name)
	}
	// -n standby keeps a sleeping disk from being spun up.
	out, exit, err := s.call(ctx, "--json", "-a", "-n", "standby", ref.Name)
	if err != nil {
		return RawReading{}, fmt.Errorf("smartctl read %s: %w", ref.Name, err)
	}
	if exit&exitFatal != 0 {
		msg := messages(out)
		if exit&exitOpenFailed != 0 && strings.Contains(msg, "STANDBY") {
			return RawReading{}, ErrStandby
		}
		return RawReading{}, fmt.Errorf("smartctl read %s: exit status %d: %s", ref.Name, exit, msg)
	}
	return RawReading{JSON: out, ExitCode: exit}, nil
}

func (s *Smartctl) call(ctx context.Context, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	out, exit, err := s.run(ctx, s.path, args...)
	// Output produced under an expired context may be cut short.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, 0, ctxErr
	}
	if err != nil {
		return nil, 0, err
	}
	if exit < 0 {
		return nil, 0, fmt.Errorf("process ended without an exit status (%d)", exit)
	}
	return out, exit, nil
}

// messages joins smartctl.messages from a JSON report.
func messages(out []byte) string {
	var doc struct {
		Smartctl struct {
			Messages []struct {
				String string `json:"string"`
			} `json:"messages"`
		} `json:"smartctl"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Smartctl.Messages) == 0 {
		return "no smartctl.messages"
	}
	s := make([]string, len(doc.Smartctl.Messages))
	for i, m := range doc.Smartctl.Messages {
		s[i] = m.String
	}
	return strings.Join(s, "; ")
}

// execRunner runs the program directly, without a shell.
func execRunner(ctx context.Context, path string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = pipeWait
	out, err := cmd.Output()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, 0, ctxErr
	}
	var exitErr *exec.ExitError
	// smartctl statuses fit in one byte. Anything else is a crash: a signal
	// gives -1 on Unix and an NTSTATUS value on Windows.
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 && exitErr.ExitCode() <= 0xff {
		return out, exitErr.ExitCode(), nil
	}
	if err != nil {
		return nil, 0, err
	}
	return out, 0, nil
}
