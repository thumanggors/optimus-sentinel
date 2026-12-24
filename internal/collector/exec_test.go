package collector

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// helperEnv turns this test binary into a stand-in child process, so the
// default Runner can be tested without smartctl or a drive.
const helperEnv = "SENTINEL_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "exit":
		fmt.Print("data")
		os.Exit(4)
	case "env":
		fmt.Print(strings.Join(os.Environ(), "\n"))
	case "fail":
		fmt.Fprint(os.Stderr, "helper: permission denied")
		os.Exit(2)
	case "sleep":
		time.Sleep(10 * time.Second)
	case "killed":
		// Windows cannot tell an outside kill from an exit, so use a crash status.
		if runtime.GOOS == "windows" {
			status := uint32(0xC0000005)
			os.Exit(int(status))
		}
		p, _ := os.FindProcess(os.Getpid())
		p.Kill()
		time.Sleep(10 * time.Second)
	}
	os.Exit(0)
}

func helper(t *testing.T, mode string) string {
	t.Helper()
	t.Setenv(helperEnv, mode)
	exe, err := os.Executable()
	must(t, err)
	return exe
}

func TestExecRunnerNonZeroExitIsData(t *testing.T) {
	out, exit, err := execRunner(context.Background(), helper(t, "exit"))
	must(t, err)
	eq(t, string(out), "data")
	eq(t, exit, 4)
}

func TestExecRunnerTimeoutIsError(t *testing.T) {
	exe := helper(t, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := execRunner(ctx, exe)
	eq(t, errors.Is(err, context.DeadlineExceeded), true)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("returned after %v", d)
	}
}

func TestExecRunnerKilledIsError(t *testing.T) {
	if _, exit, err := execRunner(context.Background(), helper(t, "killed")); err == nil {
		t.Fatalf("killed process reported exit %d", exit)
	}
}

func TestExecRunnerMissingBinaryIsError(t *testing.T) {
	if _, _, err := execRunner(context.Background(), absBin+"-does-not-exist"); err == nil {
		t.Fatal("missing binary accepted")
	}
}

func TestDefaultRunnerStderrReachesError(t *testing.T) {
	c, err := NewSmartctl(helper(t, "fail"), nil)
	must(t, err)
	_, err = c.Read(context.Background(), sda)
	if err == nil || !strings.Contains(err.Error(), "helper: permission denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestWebhookSecretIsKeptFromSmartctl(t *testing.T) {
	t.Setenv("SENTINEL_WEBHOOK_SECRET", "s3cret-value")
	out, _, err := execRunner(context.Background(), helper(t, "env"))
	must(t, err)
	if strings.Contains(string(out), "s3cret-value") {
		t.Error("the child process got the webhook secret")
	}
	if !strings.Contains(string(out), helperEnv+"=env") {
		t.Error("the rest of the environment is missing")
	}
}
