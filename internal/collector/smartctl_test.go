package collector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var absBin = filepath.Join(os.TempDir(), "smartctl")

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func fake(out string, exit int, got *[]string) Runner {
	return func(_ context.Context, _ string, a ...string) ([]byte, int, error) {
		*got = a
		return []byte(out), exit, nil
	}
}

func newFake(t *testing.T, run Runner) *Smartctl {
	t.Helper()
	c, err := NewSmartctl(absBin, run)
	must(t, err)
	return c
}

var sda = DeviceRef{Name: "/dev/sda"}

func TestReadArgsAndExitBits(t *testing.T) {
	var path string
	var args []string
	c := newFake(t, func(_ context.Context, p string, a ...string) ([]byte, int, error) {
		path, args = p, a
		return []byte(`{}`), 0x08, nil
	})
	r, err := c.Read(context.Background(), DeviceRef{Name: "/dev/sda", Type: "sat"})
	must(t, err)
	eq(t, path, absBin)
	eq(t, strings.Join(args, " "), "--json -a -n standby /dev/sda")
	eq(t, string(r.JSON), `{}`)
	eq(t, r.ExitCode, 0x08)
}

func TestReadFailureBits(t *testing.T) {
	const out = `{"smartctl":{"messages":[{"string":"Smartctl open device: /dev/sda failed"},{"string":"Permission denied"}]}}`
	for _, exit := range []int{0x01, 0x02, 0x0a} {
		var args []string
		_, err := newFake(t, fake(out, exit, &args)).Read(context.Background(), sda)
		if err == nil || errors.Is(err, ErrStandby) {
			t.Fatalf("exit %#x: err = %v", exit, err)
		}
		for _, want := range []string{"open device", "Permission denied"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("exit %#x: %q missing from %q", exit, want, err)
			}
		}
	}
}

func TestReadFailureBitsWithBrokenJSON(t *testing.T) {
	var args []string
	_, err := newFake(t, fake(`not json STANDBY`, 0x02, &args)).Read(context.Background(), sda)
	if err == nil || errors.Is(err, ErrStandby) {
		t.Fatalf("err = %v", err)
	}
}

func TestReadStandby(t *testing.T) {
	var args []string
	c := newFake(t, fake(`{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)"}]}}`, 0x02, &args))
	_, err := c.Read(context.Background(), sda)
	eq(t, errors.Is(err, ErrStandby), true)
}

func TestRejectsUnsafeInput(t *testing.T) {
	var args []string
	for _, p := range []string{"smartctl", "", "./smartctl"} {
		if _, err := NewSmartctl(p, nil); err == nil {
			t.Fatalf("path %q accepted", p)
		}
	}
	c := newFake(t, fake(`{}`, 0, &args))
	for _, n := range []string{"-t", "/dev/sda -t long", "../x", "", "/dev/", "/dev/../x", "/dev/sda\n", "/dev/sda\x00", `\\.\PhysicalDrive0`} {
		if _, err := c.Read(context.Background(), DeviceRef{Name: n}); err == nil {
			t.Fatalf("%q accepted", n)
		}
	}
	eq(t, len(args), 0)
}

func TestScan(t *testing.T) {
	var args []string
	c := newFake(t, fake(`{"devices":[{"name":"/dev/sda","type":"sat","protocol":"ATA"}]}`, 0, &args))
	refs, err := c.Scan(context.Background())
	must(t, err)
	eq(t, strings.Join(args, " "), "--scan --json")
	eq(t, refs, []DeviceRef{{Name: "/dev/sda", Type: "sat", Protocol: "ATA"}})
}

func TestScanSkipsUnsafeNames(t *testing.T) {
	var args []string
	c := newFake(t, fake(`{"devices":[{"name":"-t"},{"name":"/dev/csmi0,1","type":"ata","protocol":"ATA"}]}`, 0, &args))
	refs, err := c.Scan(context.Background())
	must(t, err)
	eq(t, refs, []DeviceRef{{Name: "/dev/csmi0,1", Type: "ata", Protocol: "ATA"}})
}

func TestScanFailures(t *testing.T) {
	for _, tc := range []struct {
		out  string
		exit int
	}{
		{`{"devices":[]}`, 0x01},
		{`{"devices":[]}`, 0x02},
		{`not json`, 0},
		{``, 0},
		{`{}`, -1},
	} {
		var args []string
		if _, err := newFake(t, fake(tc.out, tc.exit, &args)).Scan(context.Background()); err == nil {
			t.Fatalf("out %q exit %d accepted", tc.out, tc.exit)
		}
	}
}

func TestRunnerError(t *testing.T) {
	boom := errors.New("boom")
	c := newFake(t, func(context.Context, string, ...string) ([]byte, int, error) {
		return []byte(`{}`), 0, boom
	})
	_, err := c.Read(context.Background(), sda)
	eq(t, errors.Is(err, boom), true)
	_, err = c.Scan(context.Background())
	eq(t, errors.Is(err, boom), true)
}

func TestCallsAreBoundedTo30Seconds(t *testing.T) {
	var left []time.Duration
	c := newFake(t, func(ctx context.Context, _ string, _ ...string) ([]byte, int, error) {
		d, ok := ctx.Deadline()
		eq(t, ok, true)
		left = append(left, time.Until(d))
		return []byte(`{}`), 0, nil
	})
	_, err := c.Scan(context.Background())
	must(t, err)
	_, err = c.Read(context.Background(), sda)
	must(t, err)
	eq(t, len(left), 2)
	for _, d := range left {
		if d <= 29*time.Second || d > 30*time.Second {
			t.Fatalf("timeout = %v", d)
		}
	}
}

func TestReadTimeout(t *testing.T) {
	// The runner claims success, so only the collector can report the deadline.
	c := newFake(t, func(ctx context.Context, _ string, _ ...string) ([]byte, int, error) {
		<-ctx.Done()
		return []byte(`{"devices":[]}`), 0, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := c.Read(ctx, sda)
	eq(t, errors.Is(err, context.DeadlineExceeded), true)
	_, err = c.Scan(ctx)
	eq(t, errors.Is(err, context.DeadlineExceeded), true)
}
