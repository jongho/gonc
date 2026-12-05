package nc

var sizeUnits = []string{"B", "KB", "MB", "GB", "TB", "PB", "EB"}

// human converts a byte count into a human-readable value and binary unit.
func human(n uint64) (float64, string) {
	v := float64(n)
	idx := 0
	for v >= 1024 && idx < len(sizeUnits)-1 {
		v /= 1024
		idx++
	}
	return v, sizeUnits[idx]
}
