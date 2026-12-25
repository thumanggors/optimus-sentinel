//go:build amd64

package window

import (
	"slices"
	"testing"
)

func TestRaise(t *testing.T) {
	var log []string
	found, minimised := uintptr(0), false
	defer func(a func() uintptr, b func(uintptr) bool, c, d func(uintptr)) {
		findWindow, isMinimised, restoreWindow, setForeground = a, b, c, d
	}(findWindow, isMinimised, restoreWindow, setForeground)
	findWindow = func() uintptr { return found }
	isMinimised = func(uintptr) bool { return minimised }
	restoreWindow = func(uintptr) { log = append(log, "restore") }
	setForeground = func(uintptr) { log = append(log, "front") }

	if Raise() || log != nil {
		t.Error("raised a window that is not there")
	}
	found = 4
	if !Raise() || !slices.Equal(log, []string{"front"}) { // a maximised one stays so
		t.Error(log)
	}
	log, minimised = nil, true
	if !Raise() || !slices.Equal(log, []string{"restore", "front"}) {
		t.Error(log)
	}
}

func TestIsReload(t *testing.T) {
	for _, tc := range []struct {
		key           uint32
		control, want bool
	}{{0x74, false, true}, {0x74, true, true}, {0xA8, false, true}, {'R', true, true}, {'R', false, false}, {'P', true, false}, {0x73, false, false}} {
		if isReload(tc.key, tc.control) != tc.want {
			t.Errorf("%#x, control %v", tc.key, tc.control)
		}
	}
}

func TestPlaced(t *testing.T) {
	for _, tc := range []struct{ area, want rect }{
		{rect{0, 0, 1920, 1040}, rect{370, 120, 1550, 920}},
		{rect{-1920, 0, 0, 1040}, rect{-1550, 120, -370, 920}},
		{rect{0, 40, 1000, 640}, rect{0, 40, 1000, 640}}, // a small display
	} {
		if got := placed(1180, 800, tc.area); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.area, got, tc.want)
		}
	}
	if got := scale(480, 144); got != 720 {
		t.Error(got)
	}
}
