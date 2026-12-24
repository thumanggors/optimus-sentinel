package normalize

import (
	"encoding/json"

	"optimus-sentinel/internal/model"
)

type ataAttributes struct {
	Table []ataAttribute `json:"table"`
}

type ataAttribute struct {
	ID         json.Number `json:"id"`
	Name       string      `json:"name"`
	Value      json.Number `json:"value"`
	Worst      json.Number `json:"worst"`
	Thresh     json.Number `json:"thresh"`
	WhenFailed string      `json:"when_failed"`
	Flags      struct {
		Prefailure bool `json:"prefailure"`
	} `json:"flags"`
	Raw struct {
		Value json.Number `json:"value"`
	} `json:"raw"`
}

// parseATA maps only the attributes whose meaning is the same across vendors.
// Written bytes and wear are vendor specific and stay nil.
func parseATA(rep *report, res *Result) {
	if rate := counter(rep.RotationRate); rate != nil {
		if *rate == 0 {
			res.Device.Kind = "SSD"
		} else {
			res.Device.Kind = "HDD"
		}
	}

	m := &res.Metrics
	m.PowerOnHours = counter(rep.PowerOnTime.Hours)
	m.PowerCycles = counter(rep.PowerCycleCount)

	if rep.ATAAttributes.Table == nil {
		return
	}
	failing := false
	for _, a := range rep.ATAAttributes.Table {
		if a.Flags.Prefailure && a.WhenFailed == "now" {
			failing = true
		}

		id, raw := integer(a.ID), counter(a.Raw.Value)
		if id == nil || raw == nil {
			continue
		}
		switch *id {
		case 5:
			m.ReallocatedSectors = raw
		case 187:
			m.ReportedUncorrect = raw
		case 197:
			m.PendingSectors = raw
		case 198:
			m.OfflineUncorrectable = raw
		case 199:
			m.CRCErrors = raw
		}
		res.Attributes = append(res.Attributes, model.ATAAttribute{
			ID:         *id,
			Name:       a.Name,
			Value:      orZero(integer(a.Value)),
			Worst:      orZero(integer(a.Worst)),
			Thresh:     orZero(integer(a.Thresh)),
			WhenFailed: a.WhenFailed,
			Raw:        *raw,
			Prefail:    a.Flags.Prefailure,
		})
	}
	m.PrefailBelowThreshold = &failing
}

// orZero is for the normalized columns, which model.ATAAttribute cannot mark as
// unavailable.
func orZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
