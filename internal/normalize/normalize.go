// Package normalize turns `smartctl --json -a` output into model types.
// A value that is absent, or a number that is malformed or out of range, stays
// nil. A value of the wrong JSON type fails the whole report.
package normalize

import (
	"encoding/json"
	"fmt"
	"strconv"

	"optimus-sentinel/internal/model"
)

// Result is what one smartctl report says about one drive.
type Result struct {
	Device     model.Device
	Metrics    model.Metrics
	Attributes []model.ATAAttribute
}

// report holds the smartctl keys that are read. Numbers are json.Number so that
// a counter too large for its type does not fail the whole report.
type report struct {
	Device struct {
		Protocol string `json:"protocol"`
	} `json:"device"`
	ModelName    string `json:"model_name"`
	SerialNumber string `json:"serial_number"`
	Firmware     string `json:"firmware_version"`
	WWN          struct {
		NAA json.Number `json:"naa"`
		OUI json.Number `json:"oui"`
		ID  json.Number `json:"id"`
	} `json:"wwn"`
	UserCapacity struct {
		Bytes json.Number `json:"bytes"`
	} `json:"user_capacity"`
	SmartStatus struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	Temperature struct {
		Current json.Number `json:"current"`
	} `json:"temperature"`

	RotationRate json.Number `json:"rotation_rate"`
	PowerOnTime  struct {
		Hours json.Number `json:"hours"`
	} `json:"power_on_time"`
	PowerCycleCount json.Number   `json:"power_cycle_count"`
	ATAAttributes   ataAttributes `json:"ata_smart_attributes"`

	NVMeThresholds nvmeThresholds `json:"nvme_composite_temperature_threshold"`
	NVMeHealth     nvmeHealth     `json:"nvme_smart_health_information_log"`
}

// Parse reads one smartctl JSON report. For a protocol without its own branch,
// only the fields common to all protocols are filled.
func Parse(raw []byte) (Result, error) {
	var rep report
	if err := json.Unmarshal(raw, &rep); err != nil {
		return Result{}, fmt.Errorf("parse smartctl JSON: %w", err)
	}

	res := Result{
		Device: model.Device{
			Model:         rep.ModelName,
			Serial:        rep.SerialNumber,
			Firmware:      rep.Firmware,
			WWN:           wwn(rep.WWN.NAA, rep.WWN.OUI, rep.WWN.ID),
			Protocol:      model.Protocol(rep.Device.Protocol),
			Kind:          "unknown",
			CapacityBytes: counter(rep.UserCapacity.Bytes),
		},
		Metrics: model.Metrics{
			SmartPassed:  rep.SmartStatus.Passed,
			TemperatureC: integer(rep.Temperature.Current),
		},
	}
	switch res.Device.Protocol {
	case "NVMe":
		parseNVMe(&rep, &res)
	case "ATA":
		parseATA(&rep, &res)
	}
	return res, nil
}

// wwn formats a World Wide Name the way smartctl prints it, or returns "" if a
// part is missing.
func wwn(naa, oui, id json.Number) string {
	n, o, i := counter(naa), counter(oui), counter(id)
	if n == nil || o == nil || i == nil {
		return ""
	}
	return fmt.Sprintf("%x %06x %09x", *n, *o, *i)
}

func counter(n json.Number) *uint64 {
	v, err := strconv.ParseUint(n.String(), 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func integer(n json.Number) *int {
	v, err := strconv.Atoi(n.String())
	if err != nil {
		return nil
	}
	return &v
}

// byteValue reads a number that must fit in one byte.
func byteValue(n json.Number) *uint8 {
	v, err := strconv.ParseUint(n.String(), 10, 8)
	if err != nil {
		return nil
	}
	return model.Ptr(uint8(v))
}
