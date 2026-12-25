package web

func fitsInt32(value int) bool {
	const (
		minInt32 = -1 << 31
		maxInt32 = 1<<31 - 1
	)
	return value >= minInt32 && value <= maxInt32
}
