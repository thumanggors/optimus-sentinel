package normalize

import (
	"encoding/json"
	"regexp"

	"optimus-sentinel/internal/model"
)

// rawCount matches a raw string that starts with a plain count, such as "8" or
// "0 (0 5)".
var rawCount = regexp.MustCompile(`^(\d+)(?: \(.*\))?$`)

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
	Raw ataRaw `json:"raw"`
}

type ataRaw struct {
	Value  json.Number `json:"value"`
	String *string     `json:"string"`
}

// count reads the printed form, because value is the whole 48-bit field and may
// pack several counters. value is used only when there is no string.
func (r ataRaw) count() *uint64 {
	if r.String == nil {
		return counter(r.Value)
	}
	m := rawCount.FindStringSubmatch(*r.String)
	if m == nil {
		return nil
	}
	return counter(json.Number(m[1]))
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

	if len(rep.ATAAttributes.Table) == 0 {
		return
	}
	prefail, failing := false, false
	ids, failingIDs := []int{}, []int{}
	for _, a := range rep.ATAAttributes.Table {
		id, raw := integer(a.ID), a.Raw.count()
		if a.Flags.Prefailure {
			now := a.WhenFailed == "now"
			prefail, failing = true, failing || now
			if id != nil {
				ids = append(ids, *id)
				if now {
					failingIDs = append(failingIDs, *id)
				}
			}
		}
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
	if prefail {
		m.PrefailBelowThreshold = &failing
		m.PrefailIDs, m.PrefailFailingIDs = ids, failingIDs
	}
}

// orZero is for the normalized columns, which model.ATAAttribute cannot mark as
// unavailable.
func orZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
