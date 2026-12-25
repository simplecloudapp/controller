package allocation

import (
	"controller-v2/internal/network/util"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allocationTimeBudget is far above what these networks need, so the tests don't flake on a slow
// machine, and far below what allocation took before it was bounded: minutes for 20 hosts.
const allocationTimeBudget = 10 * time.Second

func newScaleTestHosts(count int, maxMemory int32) []testHost {
	hosts := make([]testHost, 0, count)
	for i := range count {
		hostID := fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
		hosts = append(hosts, newTestHost(hostID, maxMemory))
	}
	return hosts
}

// newCandidatesPreferringEveryHost builds candidates that may run on every host, like those of a
// group with the blacklist strategy, with three priorities and the given memory sizes in turn.
func newCandidatesPreferringEveryHost(count int, hosts []testHost, memorySizes []int32) []*ServerStartCandidate {
	candidates := make([]*ServerStartCandidate, 0, count)
	for i := range count {
		memory := memorySizes[i%len(memorySizes)]
		candidate := newTestCandidate("", i%3, memory)
		for preference, host := range hosts {
			candidate = candidate.withHostPreference(host.id, 100-preference)
		}
		candidates = append(candidates, candidate.toServerStartCandidate())
	}
	return candidates
}

func allocateWithinBudget(t *testing.T, allocator *ServerAllocator, candidates []*ServerStartCandidate) ([]ServerAllocation, *Result) {
	t.Helper()
	type outcome struct {
		allocations []ServerAllocation
		result      *Result
	}
	done := make(chan outcome, 1)
	go func() {
		allocations, result := allocator.AllocateServers(candidates)
		done <- outcome{allocations: allocations, result: result}
	}()

	select {
	case finished := <-done:
		return finished.allocations, finished.result
	case <-time.After(allocationTimeBudget):
		require.FailNow(t, "allocation did not finish within the time budget")
		return nil, nil
	}
}

func TestAllocateServersFillsEveryHostOfALargeNetworkWithinBudget(t *testing.T) {
	hosts := newScaleTestHosts(50, 1<<30)
	allocator := testSetup{hosts: hosts}.createAllocator()
	candidates := newCandidatesPreferringEveryHost(1000, hosts, []int32{1024})

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	freeStartSlots := len(hosts) * MaxConcurrentStartsPerHost
	assert.Len(t, allocations, freeStartSlots)
	assert.Equal(t, len(candidates)-freeStartSlots, result.FailedCount)
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersHandlesALargeBacklogWithinBudget(t *testing.T) {
	hosts := newScaleTestHosts(3, 1<<30)
	allocator := testSetup{hosts: hosts}.createAllocator()
	candidates := newCandidatesPreferringEveryHost(50_000, hosts, []int32{1024})

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.Len(t, allocations, len(hosts)*MaxConcurrentStartsPerHost)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
	for _, serverAllocation := range allocations {
		assert.Equal(t, 2, serverAllocation.Candidate.Priority, "the highest priority starts first")
	}
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersHandlesHostsWithLittleMemoryWithinBudget(t *testing.T) {
	// Each host has memory for one or two candidates, so most hosts run out of memory before
	// they run out of start slots, and allocation keeps looking for servers to move.
	hosts := newScaleTestHosts(20, 1536)
	allocator := testSetup{hosts: hosts}.createAllocator()
	candidates := newCandidatesPreferringEveryHost(1000, hosts, []int32{512, 1024})

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.NotEmpty(t, allocations)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
	assert.Empty(t, overcommittedHosts(allocator, allocations))
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersHandlesAHostWithStartSlotsButNoMemoryWithinBudget(t *testing.T) {
	// The first host has free start slots, but its memory is used up, so no candidate can move
	// there and every candidate past the free slots fails.
	hosts := newScaleTestHosts(50, 1<<20)
	hosts[0].maxMemory = 1024
	usedUp := newTestServer2(hosts[0].id, 1024, util.ServerStateAvailable)
	allocator := testSetup{hosts: hosts, servers: []testServer{usedUp}}.createAllocator()
	candidates := newCandidatesPreferringEveryHost(50_000, hosts, []int32{1024})

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.Len(t, allocations, (len(hosts)-1)*MaxConcurrentStartsPerHost)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersSearchesEachHostOnceWithinBudget(t *testing.T) {
	// The ring hosts fill up, and each ring candidate may use three neighbouring ring hosts. One
	// server on a separate pair of hosts could move, so the search for room runs for every
	// ring candidate that doesn't fit, and walks the whole ring without finding a way out.
	ring := newScaleTestHosts(10, 2048)
	separate := newTestHost("00000000-0000-0000-0000-100000000001", 1<<20)
	spare := newTestHost("00000000-0000-0000-0000-100000000002", 1<<20)
	hosts := append(slices.Clone(ring), separate, spare)
	allocator := testSetup{hosts: hosts}.createAllocator()
	movable := newTestCandidate("", 0, 1024).
		withHostPreference(separate.id, 100).
		withHostPreference(spare.id, 90).
		toServerStartCandidate()
	candidates := []*ServerStartCandidate{movable}
	for i := range 5000 {
		candidate := newTestCandidate("", 0, 1024)
		for offset := range 3 {
			host := ring[(i+offset)%len(ring)]
			candidate = candidate.withHostPreference(host.id, 100-offset)
		}
		candidates = append(candidates, candidate.toServerStartCandidate())
	}

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.Len(t, allocations, len(ring)*MaxConcurrentStartsPerHost+1)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersHandlesABacklogNextToAMovableServerWithinBudget(t *testing.T) {
	// One server of another group could move between two hosts the backlog may not use. The
	// backlog fills the other hosts, and every backlog candidate after that looks for room on
	// each of its hosts in turn.
	backlogHosts := newScaleTestHosts(50, 1<<20)
	separate := newTestHost("00000000-0000-0000-0000-100000000001", 1<<20)
	spare := newTestHost("00000000-0000-0000-0000-100000000002", 1<<20)
	hosts := append(slices.Clone(backlogHosts), separate, spare)
	allocator := testSetup{hosts: hosts}.createAllocator()
	movable := newTestCandidate("", 0, 1024).
		withHostPreference(separate.id, 100).
		withHostPreference(spare.id, 90).
		toServerStartCandidate()
	backlog := newCandidatesPreferringEveryHost(5000, backlogHosts, []int32{1024})
	candidates := append([]*ServerStartCandidate{movable}, backlog...)

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.Len(t, allocations, len(backlogHosts)*MaxConcurrentStartsPerHost+1)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
	assert.False(t, result.RelocationLimitReached, "the checks that skip searches keep this shape below the limit")
}

func TestAllocateServersGivesFullHostsToHigherPriorityWithinBudget(t *testing.T) {
	// Allocation places the large low-priority candidates first, because their memory makes them
	// count as more constrained, and they take every start slot. Each small high-priority
	// candidate then takes a large one's place, and taking one off a host makes searches for room
	// worth running again.
	hosts := newScaleTestHosts(100, 1<<20)
	allocator := testSetup{hosts: hosts}.createAllocator()
	freeStartSlots := len(hosts) * MaxConcurrentStartsPerHost
	large := newCandidatesPreferringEveryHost(freeStartSlots, hosts, []int32{8192})
	for _, candidate := range large {
		candidate.Priority = 0
	}
	small := newCandidatesPreferringEveryHost(freeStartSlots, hosts, []int32{1024})
	// One priority step is too small to outweigh the memory in allocation's order.
	for _, candidate := range small {
		candidate.Priority = 1
	}
	candidates := slices.Concat(large, small)

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.ElementsMatch(t, small, allocated)
	// Every server that makes way frees room, so the searches start over each time, and the
	// run reaches the limit. The higher-priority servers still get every place.
	assert.True(t, result.RelocationLimitReached)
}

func TestAllocateServersGivesFullHostsToHigherPriorityNextToAMovableServerWithinBudget(t *testing.T) {
	// As above, but a proxy server could move between two proxy hosts, so placed servers can
	// move and searches for room don't stop when every backlog host is full.
	hosts := newScaleTestHosts(100, 1<<20)
	proxyHost := newTestHost("00000000-0000-0000-0000-100000000001", 1<<20)
	spareProxyHost := newTestHost("00000000-0000-0000-0000-100000000002", 1<<20)
	allocator := testSetup{hosts: append(slices.Clone(hosts), proxyHost, spareProxyHost)}.createAllocator()
	freeStartSlots := len(hosts) * MaxConcurrentStartsPerHost
	large := newCandidatesPreferringEveryHost(freeStartSlots, hosts, []int32{8192})
	for _, candidate := range large {
		candidate.Priority = 0
	}
	small := newCandidatesPreferringEveryHost(freeStartSlots, hosts, []int32{1024})
	for _, candidate := range small {
		candidate.Priority = 1
	}
	proxy := newTestCandidate("", 5, 1024).
		withHostPreference(proxyHost.id, 100).
		withHostPreference(spareProxyHost.id, 90).
		toServerStartCandidate()
	candidates := slices.Concat([]*ServerStartCandidate{proxy}, large, small)

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.ElementsMatch(t, append([]*ServerStartCandidate{proxy}, small...), allocated)
	// Every server that makes way frees room, so the searches start over each time, and the
	// run reaches the limit. The higher-priority servers still get every place.
	assert.True(t, result.RelocationLimitReached)
}

func TestAllocateServersHandlesManyMemorySizesNextToAMovableServerWithinBudget(t *testing.T) {
	// Each memory size gets its own remembered searches, so a backlog of many sizes searches,
	// and tries to clear hosts, again for every size.
	hosts := newScaleTestHosts(100, 1<<20)
	proxyHost := newTestHost("00000000-0000-0000-0000-100000000001", 1<<20)
	spareProxyHost := newTestHost("00000000-0000-0000-0000-100000000002", 1<<20)
	allocator := testSetup{hosts: append(slices.Clone(hosts), proxyHost, spareProxyHost)}.createAllocator()
	proxy := newTestCandidate("", 5, 1024).
		withHostPreference(proxyHost.id, 100).
		withHostPreference(spareProxyHost.id, 90).
		toServerStartCandidate()
	memorySizes := make([]int32, 0, 5000)
	for i := range 5000 {
		memorySizes = append(memorySizes, int32(512+i))
	}
	backlog := newCandidatesPreferringEveryHost(len(memorySizes), hosts, memorySizes)
	candidates := append([]*ServerStartCandidate{proxy}, backlog...)

	allocations, result := allocateWithinBudget(t, allocator, candidates)

	assert.Len(t, allocations, len(hosts)*MaxConcurrentStartsPerHost+1)
	assert.Equal(t, len(candidates)-len(allocations), result.FailedCount)
}

// overcommittedHosts returns the hosts that got more starts or more memory than they had free.
func overcommittedHosts(allocator *ServerAllocator, allocations []ServerAllocation) []string {
	capacities := allocator.buildHostCapacities()
	startsByHost := make(map[string]int)
	memoryByHost := make(map[string]int64)
	for _, serverAllocation := range allocations {
		hostID := serverAllocation.Serverhost.ID.String()
		startsByHost[hostID]++
		memoryByHost[hostID] += int64(serverAllocation.Candidate.MaxMemory)
	}

	var overcommitted []string
	for hostID, starts := range startsByHost {
		capacity := capacities[hostID]
		freeSlots := capacity.MaxConcurrentStart - capacity.StartingServers
		freeMemory := int64(capacity.MaxMemory) - int64(capacity.UsedMemory)
		if starts > freeSlots || memoryByHost[hostID] > freeMemory {
			overcommitted = append(overcommitted, hostID)
		}
	}
	return overcommitted
}
