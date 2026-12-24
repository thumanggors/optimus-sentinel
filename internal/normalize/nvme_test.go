package normalize

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"optimus-sentinel/internal/model"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "smartctl", name))
	must(t, err)
	return raw
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestParseNVMe(t *testing.T) {
	r, err := Parse(fixture(t, "synthetic-nvme.json"))
	must(t, err)

	eq(t, r.Device, model.Device{
		Model:         "SYNTHETIC NVME",
		Serial:        "SYN0001",
		Firmware:      "SYNFW1",
		Protocol:      "NVMe",
		Kind:          "SSD",
		CapacityBytes: model.Ptr(uint64(1000204886016)),
	})
	// TempWarnC, TempCritC and the ATA counters stay nil.
	eq(t, r.Metrics, model.Metrics{
		TemperatureC:      model.Ptr(41),
		PercentageUsed:    model.Ptr(3),
		AvailableSparePct: model.Ptr(100),
		SpareThreshold:    model.Ptr(10),
		PowerOnHours:      model.Ptr(uint64(3500)),
		PowerCycles:       model.Ptr(uint64(120)),
		BytesWritten:      model.Ptr(uint64(512_000_000)),
		BytesRead:         model.Ptr(uint64(1_024_000_000)),
		MediaErrors:       model.Ptr(uint64(0)),
		ErrorLogEntries:   model.Ptr(uint64(2)),
		UnsafeShutdowns:   model.Ptr(uint64(7)),
		CriticalWarning:   model.Ptr(uint8(0)),
		SmartPassed:       model.Ptr(true),
	})
	eq(t, len(r.Attributes), 0)
}

func TestParseNVMeTemperatureThresholds(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_composite_temperature_threshold":{"warning":82,"critical":85}}`))
	must(t, err)
	eq(t, r.Metrics.TempWarnC, model.Ptr(82))
	eq(t, r.Metrics.TempCritC, model.Ptr(85))
}

func TestParseMissingFieldsStayNil(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"}}`))
	must(t, err)
	eq(t, r.Device, model.Device{Protocol: "NVMe", Kind: "SSD"})
	eq(t, r.Metrics, model.Metrics{})
}

func TestParseOversizedCounterIsUnavailable(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"data_units_written":99999999999999999999999}}`))
	must(t, err)
	eq(t, r.Metrics.BytesWritten == nil, true)
}

// 36028797018963 units of 512000 bytes is the largest count that fits in uint64.
func TestParseDataUnitsOverflow(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"data_units_written":36028797018963,"data_units_read":36028797018964}}`))
	must(t, err)
	eq(t, r.Metrics.BytesWritten, model.Ptr(uint64(18446744073709056000)))
	eq(t, r.Metrics.BytesRead == nil, true)
}

func TestParseOutOfRangeValuesAreUnavailable(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},
		"temperature":{"current":99999999999999999999},
		"nvme_composite_temperature_threshold":{"warning":1.5,"critical":99999999999999999999},
		"nvme_smart_health_information_log":{"percentage_used":256,"available_spare":-1,
			"available_spare_threshold":1e3,"critical_warning":256,"media_errors":-1}}`))
	must(t, err)
	eq(t, r.Metrics, model.Metrics{})
}

// The NVMe health log allows percentage_used up to 255.
func TestParsePercentageUsedAbove100(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"percentage_used":255}}`))
	must(t, err)
	eq(t, r.Metrics.PercentageUsed, model.Ptr(255))
}

func TestParseOtherProtocolKeepsCommonFieldsOnly(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"SCSI"},"model_name":"SYNTHETIC USB","serial_number":"SYN0002",
		"smart_status":{"passed":false},"temperature":{"current":30},
		"nvme_smart_health_information_log":{"percentage_used":3}}`))
	must(t, err)
	eq(t, r.Device, model.Device{Model: "SYNTHETIC USB", Serial: "SYN0002", Protocol: "SCSI", Kind: "unknown"})
	eq(t, r.Metrics, model.Metrics{SmartPassed: model.Ptr(false), TemperatureC: model.Ptr(30)})
}

func TestParseRejectsBrokenJSON(t *testing.T) {
	if _, err := Parse([]byte(`{`)); err == nil {
		t.Fatal("want error")
	}
}

func TestParseAvailableSpareAbove100IsUnavailable(t *testing.T) {
	r, err := Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"available_spare":101,"available_spare_threshold":101}}`))
	must(t, err)
	eq(t, r.Metrics, model.Metrics{})

	r, err = Parse([]byte(`{"device":{"protocol":"NVMe"},"nvme_smart_health_information_log":{"available_spare":100,"available_spare_threshold":100}}`))
	must(t, err)
	eq(t, r.Metrics.AvailableSparePct, model.Ptr(100))
	eq(t, r.Metrics.SpareThreshold, model.Ptr(100))
}
