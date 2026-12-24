package app

import (
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
)

// An acknowledgement that arrives after the alerts were read and before they are
// saved must not be overwritten with the state that was read.
func TestAcknowledgeBetweenReadAndSave(t *testing.T) {
	e := newQueueEnv(t)
	e.col.set(nvme, failingNVMe(), nil)
	d := e.cycle()[0].Device
	a, ok := e.alert(d.ID, "smart_failed")
	if !ok || a.State != "open" {
		t.Fatalf("alert %+v", a)
	}

	done := make(chan error, 1)
	_, err := e.app.updateAlerts(d, e.now, func(active []alert.Alert, unread bool) (changed, notify []alert.Alert) {
		if len(active) == 0 || unread {
			t.Errorf("active %v, unread %v", active, unread)
		}
		go func() { done <- e.app.Store.AcknowledgeAlert(a.ID) }()
		select {
		case err := <-done:
			t.Errorf("acknowledged in between: %v", err)
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
		return active, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a, _ := e.alert(d.ID, "smart_failed"); a.State != "acknowledged" {
		t.Errorf("state %q after the save", a.State)
	}
	// The next cycles keep it as long as the drive gets no worse.
	e.cycle()
	if a, _ := e.alert(d.ID, "smart_failed"); a.State != "acknowledged" {
		t.Errorf("state %q after a cycle", a.State)
	}
}
