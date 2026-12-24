package service

import (
	"context"
	"io"
)

// Name is the name of the Windows service and of its source in the event log.
const Name = "OptimusSentinel"

// Program is what a service manager runs. It calls ready once the monitoring has
// started, ends when ctx is cancelled, writes its errors to report and returns an
// exit code.
type Program func(ctx context.Context, ready func(), report io.Writer) int

// InstallOptions are the choices of whoever installs the service.
type InstallOptions struct {
	User            string // the account that may read the API token
	Smartctl        string // "" = the configured one, or platform.DefaultSmartctl
	UseExistingData bool   // the content of the data folder is known to be trustworthy
}
