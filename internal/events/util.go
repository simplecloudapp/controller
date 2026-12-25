package events

const (
	maxInt32 = int64(1<<31 - 1)
	minInt32 = -1 << 31
)

func int64ToInt32Clamped(value int64) int32 {
	if value > maxInt32 {
		return int32(maxInt32)
	}
	if value < minInt32 {
		return int32(minInt32)
	}
	return int32(value)
}
