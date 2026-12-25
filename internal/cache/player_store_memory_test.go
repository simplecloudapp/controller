package cache

import "testing"

func TestMemoryPlayerStoreConformance(t *testing.T) {
	runPlayerStoreConformanceTests(t, func(*testing.T) PlayerStore {
		return NewMemoryPlayerStore()
	})
}
