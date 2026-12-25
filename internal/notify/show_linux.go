package notify

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// Show hands m to notify-send, without a shell.
func Show(ctx context.Context, m Message) error {
	// It waits for the notification daemon, which may hang.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "notify-send", notifySendArgs(m)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("notify-send gagal: %w %s", err, clean(string(out)))
	}
	return nil
}
