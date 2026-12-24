// Package model holds the domain types shared by all other packages.
// A nil pointer means the value is unavailable; it is never replaced by zero.
package model

import "time"

type Protocol string   // "NVMe", "ATA"
type Kind string       // "SSD", "HDD", "unknown"
type ReadStatus string // "ok", "standby", "failed"

type Device struct {
	ID, Model, Serial, Firmware, WWN, Path string
	Protocol                               Protocol
	Kind                                   Kind
	CapacityBytes                          *uint64
	RatingTBWBytes                         *uint64
	WeakIdentity                           bool
}

type Metrics struct {
	TemperatureC, TempWarnC, TempCritC                 *int
	PercentageUsed, AvailableSparePct, SpareThreshold  *int
	PowerOnHours, PowerCycles, BytesWritten, BytesRead *uint64
	MediaErrors, ErrorLogEntries, UnsafeShutdowns      *uint64
	ReallocatedSectors, ReportedUncorrect              *uint64
	PendingSectors, OfflineUncorrectable, CRCErrors    *uint64
	CriticalWarning                                    *uint8
	SmartPassed, PrefailBelowThreshold                 *bool
	// IDs of the ATA prefail attributes in the reading, and of those that are
	// below their threshold now. Empty means none, nil means unavailable.
	PrefailIDs, PrefailFailingIDs []int
}

type Snapshot struct {
	DeviceID, Firmware string
	TakenAt            time.Time
	Status             ReadStatus
	Metrics            Metrics
}

type ATAAttribute struct {
	ID, Value, Worst, Thresh int
	Name, WhenFailed         string
	Raw                      uint64
	Prefail                  bool
}

// Ptr returns a pointer to a copy of v.
func Ptr[T any](v T) *T { return &v }
