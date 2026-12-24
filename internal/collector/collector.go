// Package collector reads drive health data without ever changing a drive.
package collector

import (
	"context"
	"errors"
)

type DeviceRef struct{ Name, Type, Protocol string }

type RawReading struct {
	JSON     []byte
	ExitCode int
}

type Collector interface {
	Scan(ctx context.Context) ([]DeviceRef, error)
	Read(ctx context.Context, ref DeviceRef) (RawReading, error)
}

// ErrStandby means the drive was left spun down and nothing was read.
var ErrStandby = errors.New("drive in standby")
