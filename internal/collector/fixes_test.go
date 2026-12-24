package collector

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func short() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Millisecond)
}

// within fails the test instead of hanging when a call is not bounded.
func within(t *testing.T, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("call did not return")
		return nil
	}
}

func TestStuckRunnerIsAbandonedAndNotRepeated(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	c := newFake(t, func(context.Context, string, ...string) ([]byte, int, error) {
		calls.Add(1)
		<-release // ignores ctx, like a process stuck in device I/O
		return []byte(`{}`), 0, nil
	})
	read := func(name string) error {
		return within(t, func() error {
			ctx, cancel := short()
			defer cancel()
			_, err := c.Read(ctx, DeviceRef{Name: name})
			return err
		})
	}
	scan := func() error {
		return within(t, func() error {
			ctx, cancel := short()
			defer cancel()
			_, err := c.Scan(ctx)
			return err
		})
	}

	eq(t, errors.Is(read("/dev/sda"), context.DeadlineExceeded), true)
	eq(t, errors.Is(read("/dev/sda"), errStuck), true)
	eq(t, calls.Load(), int32(1))
	eq(t, errors.Is(read("/dev/sdb"), context.DeadlineExceeded), true)
	eq(t, errors.Is(scan(), context.DeadlineExceeded), true)
	eq(t, errors.Is(scan(), errStuck), true)
	eq(t, calls.Load(), int32(3))

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for read("/dev/sda") != nil {
		if time.Now().After(deadline) {
			t.Fatal("device still refused after the stuck call returned")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRejectsUNCPath(t *testing.T) {
	for _, p := range []string{`\\server\share\smartctl.exe`, `//server/share/smartctl.exe`, `\\?\C:\smartctl.exe`, `\\?\UNC\server\share\smartctl.exe`} {
		if _, err := NewSmartctl(p, nil); err == nil {
			t.Fatalf("%q accepted", p)
		}
	}
}

func TestReadRejectsInvalidJSON(t *testing.T) {
	for _, out := range []string{``, `{"smartctl":{`, `smartctl 7.4`} {
		for _, exit := range []int{0, 0x04} {
			var args []string
			if _, err := newFake(t, fake(out, exit, &args)).Read(context.Background(), sda); err == nil {
				t.Fatalf("out %q exit %d accepted", out, exit)
			}
		}
	}
}

func TestFailureWithoutMessagesQuotesStderr(t *testing.T) {
	long := "STANDBY access denied " + strings.Repeat("x", 5000)
	c := newFake(t, func(ctx context.Context, _ string, _ ...string) ([]byte, int, error) {
		io.WriteString(stderrOf(ctx), long)
		return nil, 0x02, nil
	})
	_, readErr := c.Read(context.Background(), sda)
	_, scanErr := c.Scan(context.Background())
	for _, err := range []error{readErr, scanErr} {
		// stderr text must never be mistaken for a standby report.
		if err == nil || errors.Is(err, ErrStandby) {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(err.Error(), "access denied") || len(err.Error()) > 400 {
			t.Fatalf("bad excerpt (%d bytes): %v", len(err.Error()), err)
		}
	}
}

func TestScanReportsSkippedNames(t *testing.T) {
	var args, skipped []string
	c := newFake(t, fake(`{"devices":[{"name":"-t"},{"name":"/dev/sda"},{"name":"/dev/a b"}]}`, 0, &args))
	c.OnSkip = func(name string) { skipped = append(skipped, name) }
	refs, err := c.Scan(context.Background())
	must(t, err)
	eq(t, refs, []DeviceRef{{Name: "/dev/sda"}})
	eq(t, skipped, []string{"-t", "/dev/a b"})
}
