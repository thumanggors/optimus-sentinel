package normalize

import (
	"os"
	"path/filepath"
	"testing"
)

// The fixtures are smartctl 7.5 readings from real drives on Windows, with
// serial numbers redacted. They pin the JSON key names smartctl actually emits.
func TestParseRealNVMeReadings(t *testing.T) {
	cases := []struct {
		file                           string
		temp, warn, crit, used         int
		powerOnHours, dataUnitsWritten uint64
	}{
		{"real-nvme-internal.json", 41, 77, 80, 19, 15537, 166481312},
		{"real-nvme-usb-realtek.json", 40, 90, 95, 0, 3, 325605},
	}
	for _, c := range cases {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "smartctl", c.file))
		if err != nil {
			t.Fatal(err)
		}
		r, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		m := r.Metrics
		if m.TemperatureC == nil || m.TempWarnC == nil || m.TempCritC == nil ||
			m.PercentageUsed == nil || m.PowerOnHours == nil || m.BytesWritten == nil {
			t.Fatalf("%s: a reported metric is missing: %+v", c.file, m)
		}
		if *m.TemperatureC != c.temp || *m.TempWarnC != c.warn || *m.TempCritC != c.crit ||
			*m.PercentageUsed != c.used || *m.PowerOnHours != c.powerOnHours ||
			*m.BytesWritten != c.dataUnitsWritten*512000 {
			t.Errorf("%s: unexpected values: %+v", c.file, m)
		}
	}
}
