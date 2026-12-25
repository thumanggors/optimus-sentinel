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
	SessionUser     bool   // instead of User: whoever uses this desktop session
	Smartctl        string // "" = the configured one, or platform.DefaultSmartctl
	UseExistingData bool   // the content of the data folder is known to be trustworthy
}

// Installed is what whoever installed the service should know about it.
type Installed struct {
	Account   string // the full name of the account that may read the API token
	TokenKept bool   // the token existed before, so whoever knows it still has access
}
