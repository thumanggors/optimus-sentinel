package model

// IdentityKeys returns, for each device, the key its history is stored under and
// whether that identity is weak. The key is model and serial, falling back to the
// WWN and then the path. Devices whose key collides are told apart by path so
// that their histories never mix.
func IdentityKeys(devs []Device) (keys []string, weak []bool) {
	keys = make([]string, len(devs))
	weak = make([]bool, len(devs))
	count := make(map[string]int, len(devs))
	for i, d := range devs {
		switch {
		case d.Serial != "":
			keys[i] = d.Model + "|" + d.Serial
		case d.WWN != "":
			keys[i] = d.Model + "|wwn:" + d.WWN
		default:
			keys[i] = d.Model + "|path:" + d.Path
			weak[i] = true
		}
		count[keys[i]]++
	}
	for i, d := range devs {
		if count[keys[i]] > 1 {
			keys[i] += "|" + d.Path
			weak[i] = true
		}
	}
	return keys, weak
}
