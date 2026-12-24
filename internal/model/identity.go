package model

import "strings"

// IdentityKeys returns, for each device, the key its history is stored under and
// whether that identity is weak. The key is model and serial, falling back to the
// WWN and then the path; only a serial that no other device shares is strong.
// Devices whose key collides are told apart by WWN when it is unique among them,
// so that the key follows the drive across renames, and by path otherwise.
func IdentityKeys(devs []Device) (keys []string, weak []bool) {
	keys = make([]string, len(devs))
	weak = make([]bool, len(devs))
	wwns := make([]string, len(devs))
	count := make(map[string]int, len(devs))
	for i, d := range devs {
		serial := strings.TrimSpace(d.Serial)
		wwns[i] = strings.TrimSpace(d.WWN)
		switch {
		case serial != "":
			keys[i] = d.Model + "|" + serial
		case wwns[i] != "":
			keys[i] = d.Model + "|wwn:" + wwns[i]
			weak[i] = true
		default:
			keys[i] = d.Model + "|path:" + d.Path
			weak[i] = true
		}
		count[keys[i]]++
	}

	type member struct{ key, wwn string }
	wwnCount := make(map[member]int, len(devs))
	for i := range devs {
		wwnCount[member{keys[i], wwns[i]}]++
	}
	for i, d := range devs {
		base := keys[i]
		if count[base] < 2 {
			continue
		}
		weak[i] = true
		if wwns[i] != "" && wwnCount[member{base, wwns[i]}] == 1 {
			keys[i] = base + "|wwn:" + wwns[i]
		} else {
			keys[i] = base + "|" + d.Path
		}
	}
	return keys, weak
}
