package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// SecretEnv holds the webhook secret. It is not passed on to smartctl.
const SecretEnv = "SENTINEL_WEBHOOK_SECRET"

const (
	callTimeout = 30 * time.Second
	// How long to wait for output pipes after smartctl exits or is killed.
	pipeWait = 2 * time.Second
	// How much stderr is kept to explain a failure.
	stderrLimit = 200
	// Key of the scan call; device names all start with /dev/.
	scanKey = "scan"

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
	// OnSkip, if set, receives each scanned name that Scan refuses to use.
	OnSkip func(name string)

	path string
	run  Runner

	mu sync.Mutex
	// stuck counts abandoned calls that have not returned, by device or scan.
	stuck map[string]int
}

var errStuck = errors.New("an earlier smartctl call has still not returned")

var _ Collector = (*Smartctl)(nil)

// NewSmartctl requires an absolute path so that PATH cannot choose the binary.
// A nil run executes the program with os/exec.
func NewSmartctl(absPath string, run Runner) (*Smartctl, error) {
	if !filepath.IsAbs(absPath) {
		return nil, fmt.Errorf("smartctl path %q is not absolute", absPath)
	}
	// A UNC path would run a binary from another machine with our privileges.
	if strings.HasPrefix(filepath.VolumeName(absPath), `\\`) {
		return nil, fmt.Errorf("smartctl path %q is a UNC path", absPath)
	}
	if run == nil {
		run = execRunner
	}
	return &Smartctl{path: absPath, run: run, stuck: map[string]int{}}, nil
}

func (s *Smartctl) Scan(ctx context.Context) ([]DeviceRef, error) {
	out, stderr, exit, err := s.call(ctx, scanKey, "--scan", "--json")
	if err != nil {
		return nil, fmt.Errorf("smartctl scan: %w", err)
	}
	if exit&exitFatal != 0 {
		return nil, fmt.Errorf("smartctl scan: exit status %d: %s", exit, explain(messages(out), stderr))
	}
	var doc struct {
		Devices []DeviceRef `json:"devices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("smartctl scan: %w: %s", err, explain(messages(out), stderr))
	}
	var refs []DeviceRef
	for _, d := range doc.Devices {
		if deviceName.MatchString(d.Name) {
			refs = append(refs, d)
		} else if s.OnSkip != nil {
			s.OnSkip(d.Name)
		}
	}
	return refs, nil
}

func (s *Smartctl) Read(ctx context.Context, ref DeviceRef) (RawReading, error) {
	if !deviceName.MatchString(ref.Name) {
		return RawReading{}, fmt.Errorf("unsafe device name %q", ref.Name)
	}
	// -n standby keeps a sleeping disk from being spun up.
	out, stderr, exit, err := s.call(ctx, ref.Name, "--json", "-a", "-n", "standby", ref.Name)
	if err != nil {
		return RawReading{}, fmt.Errorf("smartctl read %s: %w", ref.Name, err)
	}
	if exit&exitFatal != 0 {
		msg := messages(out)
		if exit&exitOpenFailed != 0 && strings.Contains(msg, "STANDBY") {
			return RawReading{}, ErrStandby
		}
		return RawReading{}, fmt.Errorf("smartctl read %s: exit status %d: %s", ref.Name, exit, explain(msg, stderr))
	}
	if !json.Valid(out) {
		return RawReading{}, fmt.Errorf("smartctl read %s: exit status %d: output is not valid JSON: %s", ref.Name, exit, explain(messages(out), stderr))
	}
	return RawReading{JSON: out, ExitCode: exit}, nil
}

// call runs smartctl and returns no later than the timeout, even if the
// process cannot be killed because it is stuck in device I/O.
func (s *Smartctl) call(ctx context.Context, key string, args ...string) (stdout []byte, stderr string, exit int, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, "", 0, err
	}

	s.mu.Lock()
	busy := s.stuck[key] > 0
	s.mu.Unlock()
	if busy {
		return nil, "", 0, errStuck
	}

	type result struct {
		out  []byte
		exit int
		err  error
	}
	done := make(chan result, 1)
	errBuf := &headBuffer{}
	// finished and abandoned are guarded by s.mu.
	var finished, abandoned bool
	go func() {
		out, exit, err := s.run(context.WithValue(ctx, stderrKey{}, errBuf), s.path, args...)
		s.mu.Lock()
		finished = true
		if abandoned {
			s.stuck[key]--
		}
		s.mu.Unlock()
		done <- result{out, exit, err}
	}()

	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		s.mu.Lock()
		if !finished {
			abandoned = true
			s.stuck[key]++
		}
		s.mu.Unlock()
		return nil, "", 0, ctx.Err()
	}
	// Output produced under an expired context may be cut short.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", 0, ctxErr
	}
	if r.err != nil {
		return nil, "", 0, r.err
	}
	if r.exit < 0 {
		return nil, "", 0, fmt.Errorf("process ended without an exit status (%d)", r.exit)
	}
	return r.out, string(errBuf.b), r.exit, nil
}

// stderrKey carries the stderr buffer to the Runner, whose signature has no
// place for it.
type stderrKey struct{}

func stderrOf(ctx context.Context) io.Writer {
	if b, ok := ctx.Value(stderrKey{}).(*headBuffer); ok {
		return b
	}
	return io.Discard
}

// headBuffer keeps the first stderrLimit bytes and drops the rest.
type headBuffer struct{ b []byte }

func (h *headBuffer) Write(p []byte) (int, error) {
	h.b = append(h.b, p[:min(len(p), stderrLimit-len(h.b))]...)
	return len(p), nil
}

// explain prefers smartctl's own messages and falls back to stderr.
func explain(msg, stderr string) string {
	switch {
	case msg != "":
		return msg
	case stderr != "":
		return fmt.Sprintf("no smartctl.messages; stderr: %q", stderr)
	}
	return "no smartctl.messages"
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
		return ""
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
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, SecretEnv) // Windows ignores case
	})
	cmd.Stderr = stderrOf(ctx)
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
