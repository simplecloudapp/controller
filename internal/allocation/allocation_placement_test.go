package allocation

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newChainState builds hosts that each hold one assigned candidate filling their memory. Each of
// those candidates may also run on the next host, and the last host is empty, so placing a
// candidate on the first host needs one move per assigned candidate.
func newChainState(moves int) (*ServerAllocator, *State, []string) {
	allocator := &ServerAllocator{}
	hostIDs := make([]string, 0, moves+1)
	capacities := make(map[string]*HostCapacity, moves+1)
	for i := range moves + 1 {
		hostID := fmt.Sprintf("host-%d", i)
		hostIDs = append(hostIDs, hostID)
		capacities[hostID] = &HostCapacity{HostID: hostID, MaxMemory: 200, MaxConcurrentStart: 2}
	}
	state := allocator.newState(capacities)
	for i := range moves {
		assigned := &ServerStartCandidate{
			MaxMemory: 200,
			HostPreferences: []HostPreference{
				{HostID: hostIDs[i], Priority: 100},
				{HostID: hostIDs[i+1], Priority: 90},
			},
		}
		allocator.assign(assigned, hostIDs[i], state)
	}
	return allocator, state, hostIDs
}

func TestPlaceMovesCandidatesAlongAChainOfMaxCascadeDepthMoves(t *testing.T) {
	allocator, state, hostIDs := newChainState(MaxCascadeDepth)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}

	placed := allocator.placeWithRelocation(candidate, state)

	require.True(t, placed)
	assert.Equal(t, hostIDs[0], state.assignments[candidate])
	for _, hostID := range hostIDs {
		assert.Len(t, state.onHost[hostID], 1, "every host holds one candidate after the moves")
	}
}

func TestPlaceDoesNotRelocateBeyondMaxCascadeDepth(t *testing.T) {
	allocator, state, hostIDs := newChainState(MaxCascadeDepth + 1)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}
	assignmentsBefore := len(state.assignments)

	placed := allocator.placeWithRelocation(candidate, state)

	assert.False(t, placed)
	assert.NotContains(t, state.assignments, candidate)
	assert.Len(t, state.assignments, assignmentsBefore)
	assert.Empty(t, state.onHost[hostIDs[len(hostIDs)-1]], "nothing moved")
}

func TestPlaceMakesRoomOnThePreferredHostBeforeUsingTheNextOne(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"preferred": {HostID: "preferred", MaxMemory: 200, MaxConcurrentStart: 2},
		"fallback":  {HostID: "fallback", MaxMemory: 200, MaxConcurrentStart: 2},
		"spare":     {HostID: "spare", MaxMemory: 200, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	movable := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{
		{HostID: "preferred", Priority: 100},
		{HostID: "spare", Priority: 90},
	}}
	allocator.assign(movable, "preferred", state)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{
		{HostID: "preferred", Priority: 100},
		{HostID: "fallback", Priority: 90},
	}}

	placed := allocator.placeWithRelocation(candidate, state)

	require.True(t, placed)
	assert.Equal(t, "preferred", state.assignments[candidate])
	assert.Equal(t, "spare", state.assignments[movable])
}

func TestAllocateServersGivesSlotsOfSingleHostBacklogToHigherPriority(t *testing.T) {
	host1 := newTestHost("00000000-0000-0000-0000-000000000001", 1<<30)
	host2 := newTestHost("00000000-0000-0000-0000-000000000002", 1<<30)
	allocator := testSetup{hosts: []testHost{host1, host2}}.createAllocator()
	var candidates []*ServerStartCandidate
	for _, host := range []testHost{host1, host2} {
		for range 50 {
			backlogCandidate := newTestCandidate("", 0, 1024).withHostPreference(host.id, 100).toServerStartCandidate()
			candidates = append(candidates, backlogCandidate)
		}
	}
	urgent := make([]*ServerStartCandidate, 0, 4)
	for range 4 {
		urgentCandidate := newTestCandidate("", 10, 1024).
			withHostPreference(host1.id, 100).
			withHostPreference(host2.id, 90).
			toServerStartCandidate()
		urgent = append(urgent, urgentCandidate)
	}
	candidates = append(candidates, urgent...)

	allocations, _ := allocator.AllocateServers(candidates)

	// Allocation places candidates with a single valid host first, whatever their priority, so the
	// backlog fills both hosts before the urgent candidates come up and has to make way for them.
	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.ElementsMatch(t, urgent, allocated)
}

func TestPlaceNeverMovesACandidateOntoAHostOfItsOwnChain(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: 300, MaxConcurrentStart: 2},
		"second": {HostID: "second", MaxMemory: 200, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	onFirst := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	allocator.assign(onFirst, "first", state)
	onSecond := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "second", Priority: 100},
		{HostID: "first", Priority: 90},
	}}
	allocator.assign(onSecond, "second", state)
	candidate := &ServerStartCandidate{MaxMemory: 300, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeWithRelocation(candidate, state)

	// Moving onSecond to the first host only looks possible before the candidate takes the
	// memory onFirst leaves there.
	assert.False(t, placed)
	assert.Equal(t, "first", state.assignments[onFirst])
	assert.Equal(t, "second", state.assignments[onSecond])
}

func TestPlaceMovesNothingForACandidateThatDoesNotFitInPlaceOfAnother(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"small": {HostID: "small", MaxMemory: 300, MaxConcurrentStart: 2},
		"spare": {HostID: "spare", MaxMemory: 1000, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	movable := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "small", Priority: 100},
		{HostID: "spare", Priority: 90},
	}}
	allocator.assign(movable, "small", state)
	candidate := &ServerStartCandidate{MaxMemory: 400, HostPreferences: []HostPreference{{HostID: "small", Priority: 100}}}

	placed := allocator.placeWithRelocation(candidate, state)

	assert.False(t, placed)
	assert.Equal(t, "small", state.assignments[movable])
}

func TestPlaceRelocatesIntoRoomFreedAfterAFailedPlacement(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: 100, MaxConcurrentStart: 2},
		"second": {HostID: "second", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	movable := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	allocator.assign(movable, "first", state)
	blocker := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "second", Priority: 100}}}
	allocator.assign(blocker, "second", state)
	pinned := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	// The failed search for room is remembered, and taking the blocker off its host makes it stale.
	require.False(t, allocator.placeWithRelocation(pinned, state))
	allocator.unassign(blocker, state)
	placed := allocator.placeWithRelocation(pinned, state)

	require.True(t, placed)
	assert.Equal(t, "first", state.assignments[pinned])
	assert.Equal(t, "second", state.assignments[movable])
}

func TestPlaceMovesAlongAChainThroughAnotherHostOfTheCandidate(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: 100, MaxConcurrentStart: 2},
		"second": {HostID: "second", MaxMemory: 100, MaxConcurrentStart: 2},
		"spare":  {HostID: "spare", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	onFirst := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	allocator.assign(onFirst, "first", state)
	onSecond := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "second", Priority: 100},
		{HostID: "spare", Priority: 90},
	}}
	allocator.assign(onSecond, "second", state)
	candidate := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}

	placed := allocator.placeWithRelocation(candidate, state)

	require.True(t, placed)
	assert.Equal(t, "first", state.assignments[candidate])
	assert.Equal(t, "second", state.assignments[onFirst])
	assert.Equal(t, "spare", state.assignments[onSecond])
}

func TestPlaceSearchesAHostAgainWhenTheFirstArrivalCannotFitThere(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: 300, MaxConcurrentStart: 2},
		"second": {HostID: "second", MaxMemory: 150, MaxConcurrentStart: 2},
		"spare":  {HostID: "spare", MaxMemory: 1000, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	large := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	allocator.assign(large, "first", state)
	small := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	allocator.assign(small, "first", state)
	onSecond := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "second", Priority: 100},
		{HostID: "spare", Priority: 90},
	}}
	allocator.assign(onSecond, "second", state)
	candidate := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeWithRelocation(candidate, state)

	// The large candidate is looked at first but can't fit on the second host in place of
	// anything, so the second host stays open for the small one.
	require.True(t, placed)
	assert.Equal(t, "first", state.assignments[candidate])
	assert.Equal(t, "second", state.assignments[small])
	assert.Equal(t, "spare", state.assignments[onSecond])
}

func TestAllocateServersKeepsLowerPriorityCandidatesThatBlockNothing(t *testing.T) {
	host := newTestHost("00000000-0000-0000-0000-000000000001", 4096)
	allocator := testSetup{hosts: []testHost{host}}.createAllocator()
	tooLarge := newTestCandidate("", 10, 8192).withHostPreference(host.id, 100).toServerStartCandidate()
	lowerPriority := []*ServerStartCandidate{
		newTestCandidate("", 0, 1024).withHostPreference(host.id, 100).toServerStartCandidate(),
		newTestCandidate("", 0, 1024).withHostPreference(host.id, 100).toServerStartCandidate(),
	}
	candidates := append([]*ServerStartCandidate{tooLarge}, lowerPriority...)

	allocations, _ := allocator.AllocateServers(candidates)

	// The high-priority candidate doesn't fit even on an empty host, so taking the others off
	// it would only start nothing.
	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.ElementsMatch(t, lowerPriority, allocated)
}

func TestAllocateServersReturnsAllocationsByPriorityInInputOrder(t *testing.T) {
	// More than 12, so an unstable sort would reorder candidates that compare equal.
	hosts := newScaleTestHosts(20, 1<<30)
	allocator := testSetup{hosts: hosts}.createAllocator()
	var higher, lower []*ServerStartCandidate
	var candidates []*ServerStartCandidate
	for i, host := range hosts {
		priority := i % 2
		candidate := newTestCandidate("", priority, 1024).withHostPreference(host.id, 100)
		if priority == 1 {
			// A second host puts the higher-priority candidates in a later placement class, so
			// they are placed after the lower ones and the result has to reorder them.
			nextHost := hosts[(i+1)%len(hosts)]
			candidate = candidate.withHostPreference(nextHost.id, 90)
		}
		startCandidate := candidate.toServerStartCandidate()
		candidates = append(candidates, startCandidate)
		if priority == 1 {
			higher = append(higher, startCandidate)
		} else {
			lower = append(lower, startCandidate)
		}
	}
	expected := slices.Concat(higher, lower)

	allocations, _ := allocator.AllocateServers(candidates)

	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.Equal(t, expected, allocated)
}

func TestAllocateServersMovesSeveralCandidatesOffAHostToMakeRoom(t *testing.T) {
	first := newTestHost("00000000-0000-0000-0000-000000000001", 2048)
	second := newTestHost("00000000-0000-0000-0000-000000000002", 2048)
	large := newTestHost("00000000-0000-0000-0000-000000000003", 4096)
	allocator := testSetup{hosts: []testHost{first, second, large}}.createAllocator()
	filler := newTestCandidate("", 0, 2048).withHostPreference(second.id, 100).toServerStartCandidate()
	movable := make([]*ServerStartCandidate, 0, 2)
	for range 2 {
		candidate := newTestCandidate("", 1, 1024).
			withHostPreference(first.id, 100).
			withHostPreference(large.id, 90).
			toServerStartCandidate()
		movable = append(movable, candidate)
	}
	needsFirst := newTestCandidate("", 0, 2048).
		withHostPreference(first.id, 100).
		withHostPreference(second.id, 90).
		toServerStartCandidate()
	candidates := append([]*ServerStartCandidate{filler, needsFirst}, movable...)

	allocations, _ := allocator.AllocateServers(candidates)

	// The two movable candidates take the first host before needsFirst comes up, and only moving
	// both of them to the large host makes room for it.
	require.Len(t, allocations, len(candidates))
	assert.Equal(t, first.id, getHostIDString(findAllocation(allocations, needsFirst).Serverhost.ID))
	for _, candidate := range movable {
		assert.Equal(t, large.id, getHostIDString(findAllocation(allocations, candidate).Serverhost.ID))
	}
}

func findAllocation(allocations []ServerAllocation, candidate *ServerStartCandidate) *ServerAllocation {
	for i := range allocations {
		if allocations[i].Candidate == candidate {
			return &allocations[i]
		}
	}
	return nil
}

func TestPlaceRelocatesACandidateAssignedAfterAFailedPlacement(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: 100, MaxConcurrentStart: 2},
		"second": {HostID: "second", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	tooLarge := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}
	movable := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "first", Priority: 100},
		{HostID: "second", Priority: 90},
	}}
	pinned := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	// The failed placement finds no placed candidate that could move, and the next assignment
	// changes that.
	require.False(t, allocator.placeWithRelocation(tooLarge, state))
	require.True(t, allocator.placeWithRelocation(movable, state))
	placed := allocator.placeWithRelocation(pinned, state)

	require.True(t, placed)
	assert.Equal(t, "first", state.assignments[pinned])
	assert.Equal(t, "second", state.assignments[movable])
}

// newClearingState builds a full first host with two candidates that may also run on the target
// hosts, each of which has room for one of them.
func newClearingState(firstHostMemory int32) (*ServerAllocator, *State, []*ServerStartCandidate) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first":  {HostID: "first", MaxMemory: firstHostMemory, MaxConcurrentStart: 2},
		"target": {HostID: "target", MaxMemory: 100, MaxConcurrentStart: 2},
		"spare":  {HostID: "spare", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	leaving := make([]*ServerStartCandidate, 0, 2)
	for range 2 {
		candidate := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{
			{HostID: "first", Priority: 100},
			{HostID: "target", Priority: 90},
			{HostID: "spare", Priority: 80},
		}}
		allocator.assign(candidate, "first", state)
		leaving = append(leaving, candidate)
	}
	return allocator, state, leaving
}

func TestPlaceByClearingHostSpreadsTheMovesOverHostsWithRoom(t *testing.T) {
	allocator, state, leaving := newClearingState(200)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeByClearingHost(candidate, "first", state)

	require.True(t, placed)
	assert.Equal(t, "first", state.assignments[candidate])
	assert.Equal(t, "target", state.assignments[leaving[0]])
	assert.Equal(t, "spare", state.assignments[leaving[1]], "the target host has room for only one")
}

func TestPlaceByClearingHostMovesNothingForACandidateThatWouldNotFit(t *testing.T) {
	allocator, state, leaving := newClearingState(200)
	candidate := &ServerStartCandidate{MaxMemory: 300, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeByClearingHost(candidate, "first", state)

	assert.False(t, placed)
	for _, candidate := range leaving {
		assert.Equal(t, "first", state.assignments[candidate])
	}
}

func TestPlaceByClearingHostCountsTheStartSlotsOfPlannedMoves(t *testing.T) {
	allocator, state, leaving := newClearingState(200)
	// The target host now has memory for both, but only one start slot.
	state.capacities["target"].MaxMemory = 1000
	state.capacities["target"].MaxConcurrentStart = 1
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeByClearingHost(candidate, "first", state)

	require.True(t, placed)
	assert.Equal(t, "target", state.assignments[leaving[0]])
	assert.Equal(t, "spare", state.assignments[leaving[1]])
}

func TestAllocateServersTakesSeveralLowerPriorityCandidatesOffForOne(t *testing.T) {
	shared := newTestHost("00000000-0000-0000-0000-000000000001", 2048)
	reserved := newTestHost("00000000-0000-0000-0000-000000000002", 2048)
	allocator := testSetup{hosts: []testHost{shared, reserved}}.createAllocator()
	lowerPriority := []*ServerStartCandidate{
		newTestCandidate("", 0, 1024).withHostPreference(shared.id, 100).toServerStartCandidate(),
		newTestCandidate("", 0, 1024).withHostPreference(shared.id, 100).toServerStartCandidate(),
	}
	onReserved := newTestCandidate("", 9, 2048).withHostPreference(reserved.id, 100).toServerStartCandidate()
	needsShared := newTestCandidate("", 5, 2048).
		withHostPreference(shared.id, 100).
		withHostPreference(reserved.id, 90).
		toServerStartCandidate()
	candidates := append(slices.Clone(lowerPriority), onReserved, needsShared)

	allocations, result := allocator.AllocateServers(candidates)

	// The reserved host is taken, so needsShared only fits on the shared host once both
	// lower-priority candidates left it.
	allocated := make([]*ServerStartCandidate, 0, len(allocations))
	for _, serverAllocation := range allocations {
		allocated = append(allocated, serverAllocation.Candidate)
	}
	assert.ElementsMatch(t, []*ServerStartCandidate{onReserved, needsShared}, allocated)
	assert.Equal(t, 2, result.FailedCount)
	assert.Len(t, result.Decisions, len(candidates))
}

func TestPlaceByRelocatingSkipsTheSearchWhileNothingCouldMove(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"first": {HostID: "first", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	pinned := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}
	allocator.assign(pinned, "first", state)
	candidate := &ServerStartCandidate{MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}
	require.False(t, allocator.placeByRelocating(candidate, "first", state))
	stepsAfterFirstCheck := state.relocationSteps
	// A different memory size, so no remembered failed search applies to it.
	smaller := &ServerStartCandidate{MaxMemory: 50, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	placed := allocator.placeByRelocating(smaller, "first", state)

	assert.False(t, placed)
	assert.Equal(t, stepsAfterFirstCheck, state.relocationSteps, "the cached check costs no steps")
}

func TestPlaceByRelocatingStopsOnceTheStepsAreUsedUp(t *testing.T) {
	allocator, state, hostIDs := newChainState(1)
	state.relocationSteps = MaxRelocationSteps
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}

	placed := allocator.placeByRelocating(candidate, hostIDs[0], state)

	// A one-move chain would make room, but the run has no steps left to find it.
	assert.False(t, placed)
	assert.Equal(t, MaxRelocationSteps, state.relocationSteps)
}

func TestCanAnyAssignedCandidateMoveCountsTheHostsItLooksAt(t *testing.T) {
	allocator, state, _ := newChainState(3)

	allocator.canAnyAssignedCandidateMove(state)

	assert.Positive(t, state.relocationSteps)
}

func TestPlaceByRelocatingRemembersAFailedSearch(t *testing.T) {
	allocator, state, hostIDs := newChainState(MaxCascadeDepth + 1)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}
	require.False(t, allocator.placeByRelocating(candidate, hostIDs[0], state))
	stepsAfterFirstSearch := state.relocationSteps
	sameMemory := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}

	placed := allocator.placeByRelocating(sameMemory, hostIDs[0], state)

	assert.False(t, placed)
	assert.Equal(t, stepsAfterFirstSearch, state.relocationSteps, "the remembered failure costs no steps")
}

func TestFindRelocationChainCountsTheHostsItLooksAt(t *testing.T) {
	allocator, state, hostIDs := newChainState(3)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: hostIDs[0], Priority: 100}}}

	_, found := allocator.findRelocationChain(candidate, hostIDs[0], state)

	require.True(t, found)
	assert.Positive(t, state.relocationSteps)
}

func TestPlaceByClearingHostCountsTheHostsItLooksAt(t *testing.T) {
	allocator, state, _ := newClearingState(200)
	candidate := &ServerStartCandidate{MaxMemory: 200, HostPreferences: []HostPreference{{HostID: "first", Priority: 100}}}

	require.True(t, allocator.placeByClearingHost(candidate, "first", state))

	assert.Positive(t, state.relocationSteps)
}

func TestAllocateServersCountsTheSameStepsOnEveryRun(t *testing.T) {
	hosts := newScaleTestHosts(20, 1<<20)
	proxyHost := newTestHost("00000000-0000-0000-0000-100000000001", 1<<20)
	spareProxyHost := newTestHost("00000000-0000-0000-0000-100000000002", 1<<20)
	allocator := testSetup{hosts: append(slices.Clone(hosts), proxyHost, spareProxyHost)}.createAllocator()
	proxy := newTestCandidate("", 0, 1024).
		withHostPreference(proxyHost.id, 100).
		withHostPreference(spareProxyHost.id, 90).
		toServerStartCandidate()
	backlog := newCandidatesPreferringEveryHost(200, hosts, []int32{1024, 2048, 4096})
	candidates := append([]*ServerStartCandidate{proxy}, backlog...)
	_, first := allocator.AllocateServers(candidates)

	// Map iteration order changes from run to run, so one repeat could match by chance.
	for range 20 {
		_, again := allocator.AllocateServers(candidates)
		require.Equal(t, first.RelocationSteps, again.RelocationSteps)
	}
}

func TestFindCandidateToRemoveIgnoresAPreferredHostThatIsNotActive(t *testing.T) {
	allocator := &ServerAllocator{}
	capacities := map[string]*HostCapacity{
		"active": {HostID: "active", MaxMemory: 100, MaxConcurrentStart: 2},
	}
	state := allocator.newState(capacities)
	lowerPriority := &ServerStartCandidate{Priority: 0, MaxMemory: 100, HostPreferences: []HostPreference{{HostID: "active", Priority: 100}}}
	allocator.assign(lowerPriority, "active", state)
	failed := &ServerStartCandidate{Priority: 5, MaxMemory: 100, HostPreferences: []HostPreference{
		{HostID: "inactive", Priority: 100},
		{HostID: "active", Priority: 90},
	}}

	toRemove := allocator.findCandidateToRemove(failed, state)

	assert.Same(t, lowerPriority, toRemove)
}
