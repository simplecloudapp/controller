package allocation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAllocateServersRecordsAtMostMaxRecordedFailures(t *testing.T) {
	host := newTestHost("00000000-0000-0000-0000-000000000001", 1<<30)
	allocator := testSetup{hosts: []testHost{host}}.createAllocator()
	candidates := make([]*ServerStartCandidate, 0, MaxRecordedFailures+10)
	for range MaxRecordedFailures + 10 {
		candidate := newTestCandidate("", 1, 1024).withHostPreference(host.id, 100).toServerStartCandidate()
		candidates = append(candidates, candidate)
	}

	allocations, result := allocator.AllocateServers(candidates)

	failed := len(candidates) - len(allocations)
	assert.Equal(t, failed, result.FailedCount)
	assert.Len(t, result.Decisions, len(allocations)+MaxRecordedFailures)
	assert.Equal(t, failed-MaxRecordedFailures, result.OmittedFailures)
}
