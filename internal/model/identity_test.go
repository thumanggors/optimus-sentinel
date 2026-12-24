package model

import (
	"slices"
	"testing"
)

func TestIdentityKeys(t *testing.T) {
	keys, weak := IdentityKeys([]Device{
		{Model: "A", Serial: "1", Path: "/dev/sda"},
		{Model: "B", Serial: "X", Path: "/dev/sdb"},
		{Model: "B", Serial: "X", Path: "/dev/sdc"},
		{Model: "C", Serial: "", WWN: "w9", Path: "/dev/sdd"},
		{Model: "D", Serial: "", Path: "/dev/sde"},
	})
	want := []string{"A|1", "B|X|/dev/sdb", "B|X|/dev/sdc", "C|wwn:w9", "D|path:/dev/sde"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys = %v", keys)
	}
	if !slices.Equal(weak, []bool{false, true, true, true, true}) {
		t.Fatalf("weak = %v", weak)
	}
}

func TestIdentityKeysDuplicateWWN(t *testing.T) {
	keys, weak := IdentityKeys([]Device{
		{Model: "C", WWN: "w9", Path: "/dev/sda"},
		{Model: "C", WWN: "w9", Path: "/dev/sdb"},
	})
	if !slices.Equal(keys, []string{"C|wwn:w9|/dev/sda", "C|wwn:w9|/dev/sdb"}) {
		t.Fatalf("keys = %v", keys)
	}
	if !slices.Equal(weak, []bool{true, true}) {
		t.Fatalf("weak = %v", weak)
	}
}

func TestIdentityKeysDuplicateSerialFollowsWWN(t *testing.T) {
	for _, paths := range [][2]string{{"/dev/sda", "/dev/sdb"}, {"/dev/sdb", "/dev/sda"}} {
		keys, weak := IdentityKeys([]Device{
			{Model: "B", Serial: "X", WWN: "w1", Path: paths[0]},
			{Model: "B", Serial: "X", WWN: "w2", Path: paths[1]},
		})
		if !slices.Equal(keys, []string{"B|X|wwn:w1", "B|X|wwn:w2"}) {
			t.Fatalf("paths %v: keys = %v", paths, keys)
		}
		if !slices.Equal(weak, []bool{true, true}) {
			t.Fatalf("paths %v: weak = %v", paths, weak)
		}
	}
}

func TestIdentityKeysTrimsSpace(t *testing.T) {
	keys, weak := IdentityKeys([]Device{
		{Model: "A", Serial: " 1 ", Path: "/dev/sda"},
		{Model: "C", Serial: "   ", WWN: " w9 ", Path: "/dev/sdb"},
		{Model: "D", Serial: " ", WWN: "\t", Path: "/dev/sdc"},
	})
	if !slices.Equal(keys, []string{"A|1", "C|wwn:w9", "D|path:/dev/sdc"}) {
		t.Fatalf("keys = %v", keys)
	}
	if !slices.Equal(weak, []bool{false, true, true}) {
		t.Fatalf("weak = %v", weak)
	}
}
