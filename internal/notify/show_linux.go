package notify

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Show hands m to notify-send, without a shell. If that does not finish in time,
// the message may be on the screen all the same, and is shown again in a later step.
func Show(ctx context.Context, m Message) error {
	// It waits for the notification daemon, which may hang.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "notify-send", notifySendArgs(m)...)
	cmd.WaitDelay = 2 * time.Second // a child of it may keep the output open
	out, err := cmd.CombinedOutput()
	// ErrWaitDelay means that notify-send itself succeeded.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Errorf("notify-send gagal: %w %s", err, clean(string(out)))
	}
	return nil
}
