package normalize

import (
	"fmt"
	"testing"

	"optimus-sentinel/internal/model"
)

func TestParseATA(t *testing.T) {
	r, err := Parse(fixture(t, "synthetic-ata-hdd.json"))
	must(t, err)

	eq(t, r.Device, model.Device{
		Model:         "SYNTHETIC HDD",
		Serial:        "SYN0003",
		Firmware:      "SYNFW2",
		WWN:           "5 000c50 000123456",
		Protocol:      "ATA",
		Kind:          "HDD",
		CapacityBytes: model.Ptr(uint64(2000398934016)),
	})
	// Attribute 187 is absent, and 241 and the wear attributes are not mapped.
	eq(t, r.Metrics, model.Metrics{
		TemperatureC:          model.Ptr(34),
		PowerOnHours:          model.Ptr(uint64(12000)),
		PowerCycles:           model.Ptr(uint64(450)),
		ReallocatedSectors:    model.Ptr(uint64(0)),
		PendingSectors:        model.Ptr(uint64(8)),
		OfflineUncorrectable:  model.Ptr(uint64(0)),
		SmartPassed:           model.Ptr(true),
		PrefailBelowThreshold: model.Ptr(false),
	})
	eq(t, len(r.Attributes), 4)
	eq(t, r.Attributes[1], model.ATAAttribute{
		ID: 197, Name: "Current_Pending_Sector", Value: 100, Worst: 99, Raw: 8,
	})
	eq(t, r.Attributes[0].Thresh, 10)
	eq(t, r.Attributes[0].Prefail, true)
}

func TestParseATAErrorCounters(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"ATA"},"ata_smart_attributes":{"table":[
		{"id":187,"raw":{"value":3}},{"id":199,"raw":{"value":4}}]}}`))
	must(t, err)
	eq(t, r.Metrics.ReportedUncorrect, model.Ptr(uint64(3)))
	eq(t, r.Metrics.CRCErrors, model.Ptr(uint64(4)))
}

func TestParseATAKind(t *testing.T) {
	for raw, want := range map[string]model.Kind{
		`{"device":{"protocol":"ATA"},"rotation_rate":0}`:    "SSD",
		`{"device":{"protocol":"ATA"},"rotation_rate":5400}`: "HDD",
		`{"device":{"protocol":"ATA"},"rotation_rate":-1}`:   "unknown",
		`{"device":{"protocol":"ATA"}}`:                      "unknown",
	} {
		r, err := Parse([]byte(raw))
		must(t, err)
		eq(t, r.Device.Kind, want)
	}
}

func TestParseATAWithoutAttributeTable(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"ATA"}}`))
	must(t, err)
	eq(t, r.Metrics, model.Metrics{})
	eq(t, len(r.Attributes), 0)
}

func TestParseATAPrefailBelowThreshold(t *testing.T) {
	for _, tc := range []struct {
		prefail    bool
		whenFailed string
		want       bool
	}{
		{true, "now", true},
		{true, "past", false},
		{true, "", false},
		{false, "now", false},
	} {
		raw := fmt.Sprintf(`{"device":{"protocol":"ATA"},"ata_smart_attributes":{"table":[
			{"id":1,"when_failed":%q,"flags":{"prefailure":%t},"raw":{"value":0}},
			{"id":9,"when_failed":"","flags":{"prefailure":true},"raw":{"value":0}}]}}`,
			tc.whenFailed, tc.prefail)
		r, err := Parse([]byte(raw))
		must(t, err)
		eq(t, r.Metrics.PrefailBelowThreshold, model.Ptr(tc.want))
		eq(t, r.Attributes[0].WhenFailed, tc.whenFailed)
	}
}

// An attribute without a usable raw value is left out, not reported as zero,
// but it still counts as a failed prefail attribute.
func TestParseATAUnusableRawValue(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"ATA"},"ata_smart_attributes":{"table":[
		{"id":5},
		{"id":197,"raw":{"value":-1}},
		{"id":198,"raw":{"value":99999999999999999999999},"when_failed":"now","flags":{"prefailure":true}}]}}`))
	must(t, err)
	eq(t, r.Metrics, model.Metrics{PrefailBelowThreshold: model.Ptr(true)})
	eq(t, len(r.Attributes), 0)
}

func TestParseWWN(t *testing.T) {
	for raw, want := range map[string]string{
		`{"device":{"protocol":"NVMe"},"wwn":{"naa":5,"oui":9528,"id":68719476735}}`: "5 002538 fffffffff",
		`{"device":{"protocol":"SCSI"},"wwn":{"naa":5,"oui":0,"id":0}}`:              "5 000000 000000000",
		`{"device":{"protocol":"ATA"},"wwn":{"naa":5,"oui":3152}}`:                   "",
		`{"device":{"protocol":"ATA"},"wwn":{"naa":5,"oui":-1,"id":1}}`:              "",
		`{"device":{"protocol":"ATA"}}`:                                              "",
	} {
		r, err := Parse([]byte(raw))
		must(t, err)
		eq(t, r.Device.WWN, want)
	}
}
