package normalize

import (
	"encoding/json"
	"math"

	"optimus-sentinel/internal/model"
)

// dataUnitBytes is the size of one NVMe data unit: 1000 blocks of 512 bytes.
const dataUnitBytes = 512_000

type nvmeThresholds struct {
	Warning  json.Number `json:"warning"`
	Critical json.Number `json:"critical"`
}

type nvmeHealth struct {
	CriticalWarning         json.Number `json:"critical_warning"`
	AvailableSpare          json.Number `json:"available_spare"`
	AvailableSpareThreshold json.Number `json:"available_spare_threshold"`
	PercentageUsed          json.Number `json:"percentage_used"`
	DataUnitsRead           json.Number `json:"data_units_read"`
	DataUnitsWritten        json.Number `json:"data_units_written"`
	PowerCycles             json.Number `json:"power_cycles"`
	PowerOnHours            json.Number `json:"power_on_hours"`
	UnsafeShutdowns         json.Number `json:"unsafe_shutdowns"`
	MediaErrors             json.Number `json:"media_errors"`
	ErrorLogEntries         json.Number `json:"num_err_log_entries"`
}

func parseNVMe(rep *report, res *Result) {
	res.Device.Kind = "SSD"

	h, m := rep.NVMeHealth, &res.Metrics
	m.TempWarnC = integer(rep.NVMeThresholds.Warning)
	m.TempCritC = integer(rep.NVMeThresholds.Critical)
	m.CriticalWarning = byteValue(h.CriticalWarning)
	m.PercentageUsed = percentage(h.PercentageUsed)
	m.AvailableSparePct = sparePercentage(h.AvailableSpare)
	m.SpareThreshold = sparePercentage(h.AvailableSpareThreshold)
	m.BytesRead = dataUnits(h.DataUnitsRead)
	m.BytesWritten = dataUnits(h.DataUnitsWritten)
	m.PowerCycles = counter(h.PowerCycles)
	m.PowerOnHours = counter(h.PowerOnHours)
	m.UnsafeShutdowns = counter(h.UnsafeShutdowns)
	m.MediaErrors = counter(h.MediaErrors)
	m.ErrorLogEntries = counter(h.ErrorLogEntries)
}

// percentage reads an NVMe percentage, which is a byte and may exceed 100.
func percentage(n json.Number) *int {
	v := byteValue(n)
	if v == nil {
		return nil
	}
	return model.Ptr(int(*v))
}

// sparePercentage reads an NVMe spare percentage, which cannot exceed 100.
func sparePercentage(n json.Number) *int {
	v := percentage(n)
	if v == nil || *v > 100 {
		return nil
	}
	return v
}

func dataUnits(n json.Number) *uint64 {
	units := counter(n)
	if units == nil || *units > math.MaxUint64/dataUnitBytes {
		return nil
	}
	return model.Ptr(*units * dataUnitBytes)
}
