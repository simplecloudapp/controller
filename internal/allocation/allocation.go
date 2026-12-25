// Package allocation assigns pending server starts to available server hosts.
package allocation

import (
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/network/util"
	"math"
	"slices"
	"sort"
	"time"

	"go.uber.org/zap"
)

// ServerAllocator selects server hosts for pending server start candidates.
type ServerAllocator struct {
	networkInfo *util.NetworkInfo
}

// NewServerAllocator creates an allocator from the current network snapshot.
func NewServerAllocator(info *util.NetworkInfo) *ServerAllocator {
	return &ServerAllocator{
		networkInfo: info,
	}
}

// ServerAllocation pairs a start candidate with its assigned server host.
type ServerAllocation struct {
	Candidate  *ServerStartCandidate
	Serverhost *db.Serverhost
}

// HostCapacity describes the memory and start capacity available on a server host.
type HostCapacity struct {
	HostID             string
	MaxMemory          int32
	UsedMemory         int32
	StartingServers    int
	MaxConcurrentStart int
}

// State tracks assignments and capacities while candidates are placed.
type State struct {
	assignments map[*ServerStartCandidate]string
	capacities  map[string]*HostCapacity
	// onHost lists the candidates assigned to each host, in the order they were assigned, so
	// relocation looks at them in a fixed order.
	onHost map[string][]*ServerStartCandidate
	// changes counts assignments and unassignments, and movableCheckedAt is its value when
	// anyMovable was last computed, or -1.
	changes          int
	movableCheckedAt int
	// anyMovable reports whether some assigned candidate fits as it is on another of its hosts.
	anyMovable bool
	// unassignments counts the candidates taken off a host. An assignment only takes room, so it
	// can't make a failed search for room succeed; only an unassignment can.
	unassignments int
	// failedSearches holds, for each host and candidate memory size a search for room failed
	// for, the value of unassignments at that time.
	failedSearches map[relocationSearchKey]int
	// relocationSteps counts the hosts searches for room, and the checks before them, have looked
	// at in this pass. Once it reaches MaxRelocationSteps, allocation stops searching.
	relocationSteps int
	// sortedPreferences caches the host preferences of the candidates searches look at, most
	// preferred first.
	sortedPreferences map[*ServerStartCandidate][]HostPreference
	// hostOrder lists the active hosts in a fixed order, so checks that stop at the first match
	// count the same steps on every run.
	hostOrder []string
}

// relocationSearchKey identifies a search for room: whether one succeeds depends only on the host,
// the memory of the candidate that needs the room and the assignments.
type relocationSearchKey struct {
	hostID string
	memory int32
}

// CandidateConstraint describes how restricted a candidate's host choices are.
type CandidateConstraint struct {
	Candidate       *ServerStartCandidate
	ValidHostCount  int
	ConstraintScore float64 // Lower score = more constrained
}

const (
	// MaxConcurrentStartsPerHost limits simultaneous server starts assigned to one host.
	MaxConcurrentStartsPerHost = 2
	// HostKeepAliveThreshold is the maximum age of a host heartbeat used for allocation.
	HostKeepAliveThreshold = 20 * time.Second
	// MaxCascadeDepth limits how many moves a relocation chain may need during allocation.
	MaxCascadeDepth = 8
	// MaxRelocationSteps limits how many hosts the searches for room of one allocation run, and
	// the checks around them, may look at, so no shape of network can stall a reconcile tick.
	// Networks with many hosts and many lower-priority servers making way for higher-priority
	// ones can reach it. The rest of the run then still places candidates on hosts with room as
	// they are and in the places of lower-priority ones, and the next tick searches again.
	MaxRelocationSteps = 1_000_000
	// MaxRecordedFailures limits the failed decisions an allocation run records. A large backlog
	// would otherwise build a decision for every candidate it can't place, and the reconcile
	// event would log all of them.
	MaxRecordedFailures = 100
)

// AllocateServers assigns candidates to viable hosts and records each decision.
func (r *ServerAllocator) AllocateServers(candidates []*ServerStartCandidate) ([]ServerAllocation, *Result) {
	result := &Result{
		TotalCandidates: len(candidates),
		Decisions:       make([]Decision, 0),
	}

	if len(candidates) == 0 {
		return []ServerAllocation{}, result
	}

	result.TotalRequestedMemory = r.sumRequestedMemory(candidates)

	hostCapacities := r.buildHostCapacities()
	if len(hostCapacities) == 0 {
		r.recordNoActiveHostsDecisions(candidates, result)
		return []ServerAllocation{}, result
	}

	r.recordHostCapacityStats(hostCapacities, result)

	// Filter out candidates with no viable hosts first
	// A candidate that can never be allocated shouldn't affect others
	candidates = r.filterViableCandidates(candidates, hostCapacities, result)
	if len(candidates) == 0 {
		result.FailedCount = result.TotalCandidates
		return []ServerAllocation{}, result
	}

	allocations := r.placeCandidates(candidates, hostCapacities, result)
	result.AllocatedCount = len(allocations)
	result.FailedCount = result.TotalCandidates - result.AllocatedCount

	return allocations, result
}

func (r *ServerAllocator) sumRequestedMemory(candidates []*ServerStartCandidate) int64 {
	var total int64
	for _, c := range candidates {
		total += int64(c.MaxMemory)
	}
	return total
}

func (r *ServerAllocator) recordNoActiveHostsDecisions(candidates []*ServerStartCandidate, result *Result) {
	for _, c := range candidates {
		r.recordFailure(c, ReasonNoActiveHosts, result)
	}
	result.FailedCount = len(candidates)
}

func (r *ServerAllocator) recordHostCapacityStats(hostCapacities map[string]*HostCapacity, result *Result) {
	result.AvailableHosts = len(hostCapacities)
	result.Hosts = make([]HostInfo, 0, len(hostCapacities))
	for _, hostID := range sortedHostCapacityKeys(hostCapacities) {
		capacity := hostCapacities[hostID]
		result.AvailableHostMemory += int64(capacity.MaxMemory - capacity.UsedMemory)
		hostInfo := HostInfo{
			HostID:     capacity.HostID,
			MaxMemory:  capacity.MaxMemory,
			UsedMemory: capacity.UsedMemory,
		}
		if host := r.getServerHostByID(capacity.HostID); host != nil {
			hostInfo.HostName = host.HostName
		}
		result.Hosts = append(result.Hosts, hostInfo)
	}
}

func sortedHostCapacityKeys(hostCapacities map[string]*HostCapacity) []string {
	hostIDs := make([]string, 0, len(hostCapacities))
	for hostID := range hostCapacities {
		hostIDs = append(hostIDs, hostID)
	}
	sort.Strings(hostIDs)
	return hostIDs
}

func (r *ServerAllocator) buildHostCapacities() map[string]*HostCapacity {
	capacities := make(map[string]*HostCapacity)

	for _, host := range r.networkInfo.GetHosts() {
		if !r.isHostActive(host) {
			continue
		}

		capacity := &HostCapacity{
			HostID:             host.ID.String(),
			MaxMemory:          host.MaximumMemory,
			UsedMemory:         0,
			StartingServers:    0,
			MaxConcurrentStart: MaxConcurrentStartsPerHost,
		}

		r.calculateCurrentUsage(capacity)
		capacities[host.ID.String()] = capacity
	}

	return capacities
}

func (r *ServerAllocator) isHostActive(host db.Serverhost) bool {
	if host.DeactivatedAt.Valid {
		return false
	}

	if !host.LastKeepAlive.Valid {
		return false
	}

	return host.LastKeepAlive.Time.After(time.Now().Add(-HostKeepAliveThreshold))
}

func (r *ServerAllocator) calculateCurrentUsage(capacity *HostCapacity) {
	usedMemory := int64(capacity.UsedMemory)
	for _, server := range r.networkInfo.GetServers() {
		if server.ServerhostID.String() != capacity.HostID {
			continue
		}

		memoryToAdd := server.MaxMemory
		if memoryToAdd > math.MaxInt32 {
			memoryToAdd = math.MaxInt32
		}
		usedMemory += memoryToAdd
		if usedMemory > math.MaxInt32 {
			usedMemory = math.MaxInt32
		}

		if server.State == util.ServerStatePreparing || server.State == util.ServerStateStarting || server.State == util.ServerStateQueued {
			capacity.StartingServers++
		}
	}
	capacity.UsedMemory = int32(usedMemory)
}

// filterViableCandidates returns candidates that have at least one valid host preference
func (r *ServerAllocator) filterViableCandidates(candidates []*ServerStartCandidate, hostCapacities map[string]*HostCapacity, result *Result) []*ServerStartCandidate {
	viableCandidates := make([]*ServerStartCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if r.hasValidHostPreference(candidate, hostCapacities) {
			viableCandidates = append(viableCandidates, candidate)
		} else {
			r.recordFailure(candidate, ReasonNoViableHosts, result)
		}
	}
	return viableCandidates
}

// hasValidHostPreference checks if a candidate has at least one preference for an active host
func (r *ServerAllocator) hasValidHostPreference(candidate *ServerStartCandidate, hostCapacities map[string]*HostCapacity) bool {
	for _, pref := range candidate.HostPreferences {
		if _, exists := hostCapacities[pref.HostID]; exists {
			return true
		}
	}
	return false
}

// placeCandidates places the candidates one at a time in allocation's order, in a single pass.
func (r *ServerAllocator) placeCandidates(candidates []*ServerStartCandidate, hostCapacities map[string]*HostCapacity, result *Result) []ServerAllocation {
	state := r.newState(hostCapacities)
	constraints := r.analyzeConstraints(candidates, state.capacities)
	sorted := r.sortByConstraintsAndPriority(constraints)
	for _, candidate := range sorted {
		r.placeDisplacingLowerPriority(candidate, state, result)
	}
	result.RelocationSteps = state.relocationSteps
	result.RelocationLimitReached = state.relocationSteps >= MaxRelocationSteps
	return r.toServerAllocationsWithDecisions(sorted, state.assignments, result)
}

// placeDisplacingLowerPriority places the candidate. While it doesn't fit, it unassigns a
// lower-priority candidate that blocks it, records that one as failed and tries again, so higher
// priority wins. When nothing blocks it, it records the candidate itself as failed.
func (r *ServerAllocator) placeDisplacingLowerPriority(candidate *ServerStartCandidate, state *State, result *Result) {
	for {
		placed := r.placeWithRelocation(candidate, state)
		if placed {
			return
		}
		toRemove := r.findCandidateToRemove(candidate, state)
		reason := r.determineFailureReason(toRemove, state)
		r.recordFailure(toRemove, reason, result)
		if toRemove == candidate {
			return
		}
		r.unassign(toRemove, state)
	}
}

// newState creates a fresh allocation state with copied capacities.
func (r *ServerAllocator) newState(hostCapacities map[string]*HostCapacity) *State {
	return &State{
		assignments:       make(map[*ServerStartCandidate]string),
		capacities:        r.copyCapacities(hostCapacities),
		onHost:            make(map[string][]*ServerStartCandidate),
		movableCheckedAt:  -1,
		failedSearches:    make(map[relocationSearchKey]int),
		sortedPreferences: make(map[*ServerStartCandidate][]HostPreference),
		hostOrder:         sortedHostCapacityKeys(hostCapacities),
	}
}

// findCandidateToRemove returns the candidate to unassign for the failed one: the lowest-priority
// candidate below its priority on a host that has memory for it once all such candidates left,
// or the failed candidate itself when there is none. Unassigning from any other host can't make
// room.
func (r *ServerAllocator) findCandidateToRemove(failed *ServerStartCandidate, state *State) *ServerStartCandidate {
	var lowestPriorityBlocker *ServerStartCandidate
	for _, pref := range failed.HostPreferences {
		if !r.hasMemoryWithoutLowerPriority(failed, pref.HostID, state) {
			continue
		}
		blocker := lowestPriorityBelow(state.onHost[pref.HostID], failed.Priority)
		if blocker == nil {
			continue
		}
		if lowestPriorityBlocker == nil || blocker.Priority < lowestPriorityBlocker.Priority {
			lowestPriorityBlocker = blocker
		}
	}

	if lowestPriorityBlocker != nil {
		return lowestPriorityBlocker
	}
	return failed
}

// hasMemoryWithoutLowerPriority reports whether the host has memory for the candidate once every
// assigned candidate below its priority left. Each of those holds a start slot, so taking one
// off always frees a slot, and only memory decides.
func (r *ServerAllocator) hasMemoryWithoutLowerPriority(candidate *ServerStartCandidate, hostID string, state *State) bool {
	capacity, active := state.capacities[hostID]
	if !active {
		return false
	}
	usedMemory := int64(capacity.UsedMemory)
	for _, assigned := range state.onHost[hostID] {
		if assigned.Priority < candidate.Priority {
			usedMemory -= int64(assigned.MaxMemory)
		}
	}
	return usedMemory+int64(candidate.MaxMemory) <= int64(capacity.MaxMemory)
}

func lowestPriorityBelow(candidates []*ServerStartCandidate, priority int) *ServerStartCandidate {
	var lowest *ServerStartCandidate
	for _, candidate := range candidates {
		if candidate.Priority >= priority {
			continue
		}
		if lowest == nil || candidate.Priority < lowest.Priority {
			lowest = candidate
		}
	}
	return lowest
}

// placeWithRelocation assigns the candidate to its most preferred host where it fits, either as
// the host is or after moving candidates placed earlier in this pass to other hosts.
func (r *ServerAllocator) placeWithRelocation(candidate *ServerStartCandidate, state *State) bool {
	for _, pref := range sortHostPreferences(candidate) {
		if r.canFit(candidate, pref.HostID, state) {
			r.assign(candidate, pref.HostID, state)
			return true
		}
		if r.placeByRelocating(candidate, pref.HostID, state) {
			return true
		}
	}
	return false
}

// placeByRelocating makes room for the candidate on the host by moving candidates placed earlier
// in this pass to other hosts, and assigns it there. Two checks keep a large backlog from paying
// for a search with every candidate that doesn't fit: while no placed candidate could move
// anywhere, nothing can make room, and a failed search is remembered until a candidate is taken
// off a host. MaxRelocationSteps bounds what is left.
func (r *ServerAllocator) placeByRelocating(candidate *ServerStartCandidate, hostID string, state *State) bool {
	if state.relocationSteps >= MaxRelocationSteps || !r.canAnyAssignedCandidateMove(state) {
		return false
	}
	key := relocationSearchKey{hostID: hostID, memory: candidate.MaxMemory}
	failedAt, failedBefore := state.failedSearches[key]
	if failedBefore && failedAt == state.unassignments {
		return false
	}

	chain, found := r.findRelocationChain(candidate, hostID, state)
	if found {
		r.applyRelocationChain(candidate, chain, state)
		return true
	}
	if r.placeByClearingHost(candidate, hostID, state) {
		return true
	}
	state.failedSearches[key] = state.unassignments
	return false
}

// canAnyAssignedCandidateMove reports whether some assigned candidate fits as it is on another of
// its hosts. Every way to make room ends with such a move. The answer is cached until the
// assignments change.
func (r *ServerAllocator) canAnyAssignedCandidateMove(state *State) bool {
	if state.movableCheckedAt == state.changes {
		return state.anyMovable
	}
	state.movableCheckedAt = state.changes
	state.anyMovable = r.hasMovableCandidate(state)
	return state.anyMovable
}

func (r *ServerAllocator) hasMovableCandidate(state *State) bool {
	for _, hostID := range state.hostOrder {
		for _, candidate := range state.onHost[hostID] {
			if r.fitsOnAnotherHost(candidate, hostID, state) {
				return true
			}
		}
	}
	return false
}

func (r *ServerAllocator) fitsOnAnotherHost(candidate *ServerStartCandidate, hostID string, state *State) bool {
	for _, pref := range candidate.HostPreferences {
		state.relocationSteps++
		if pref.HostID != hostID && r.canFit(candidate, pref.HostID, state) {
			return true
		}
	}
	return false
}

// placeByClearingHost moves every candidate placed on the host in this pass to another of its
// hosts that has room for it as it is, and assigns the candidate to the host. A relocation chain
// takes only one candidate off each host, so this covers a candidate that needs the room of
// several. It plans every move before making one, so a failed attempt changes nothing.
func (r *ServerAllocator) placeByClearingHost(candidate *ServerStartCandidate, hostID string, state *State) bool {
	leaving := slices.Clone(state.onHost[hostID])
	if len(leaving) < 2 || !r.fitsWithout(candidate, hostID, leaving, state) {
		return false
	}

	plannedByHost := make(map[string]plannedRoom)
	targets := make([]string, 0, len(leaving))
	for _, moved := range leaving {
		target, found := r.findRoomElsewhere(moved, hostID, plannedByHost, state)
		if !found {
			return false
		}
		planned := plannedByHost[target]
		planned.memory += int64(moved.MaxMemory)
		planned.starts++
		plannedByHost[target] = planned
		targets = append(targets, target)
	}

	for i, moved := range leaving {
		r.unassign(moved, state)
		r.assign(moved, targets[i], state)
	}
	r.assign(candidate, hostID, state)
	return true
}

// plannedRoom is the memory and the start slots placeByClearingHost has planned to use on a host.
type plannedRoom struct {
	memory int64
	starts int
}

// fitsWithout reports whether the candidate fits on the host once the leaving candidates left it.
func (r *ServerAllocator) fitsWithout(candidate *ServerStartCandidate, hostID string, leaving []*ServerStartCandidate, state *State) bool {
	capacity := state.capacities[hostID]
	usedMemory := int64(capacity.UsedMemory)
	for _, moved := range leaving {
		usedMemory -= int64(moved.MaxMemory)
	}
	hasMemory := usedMemory+int64(candidate.MaxMemory) <= int64(capacity.MaxMemory)
	hasStartSlot := capacity.StartingServers-len(leaving) < capacity.MaxConcurrentStart
	return hasMemory && hasStartSlot
}

// findRoomElsewhere returns the candidate's most preferred host other than the excluded one that
// has room for it next to what is already planned there.
func (r *ServerAllocator) findRoomElsewhere(
	candidate *ServerStartCandidate,
	excludedHostID string,
	plannedByHost map[string]plannedRoom,
	state *State,
) (string, bool) {
	for _, pref := range state.preferencesOf(candidate) {
		state.relocationSteps++
		capacity, active := state.capacities[pref.HostID]
		if pref.HostID == excludedHostID || !active {
			continue
		}
		planned := plannedByHost[pref.HostID]
		usedMemory := int64(capacity.UsedMemory) + planned.memory
		hasMemory := usedMemory+int64(candidate.MaxMemory) <= int64(capacity.MaxMemory)
		hasStartSlot := capacity.StartingServers+planned.starts < capacity.MaxConcurrentStart
		if hasMemory && hasStartSlot {
			return pref.HostID, true
		}
	}
	return "", false
}

// preferencesOf returns the candidate's host preferences, most preferred first. Searches for room
// look up those of the candidates they move again and again, so each one's are sorted once.
func (s *State) preferencesOf(candidate *ServerStartCandidate) []HostPreference {
	sorted, cached := s.sortedPreferences[candidate]
	if !cached {
		sorted = sortHostPreferences(candidate)
		s.sortedPreferences[candidate] = sorted
	}
	return sorted
}

// sortHostPreferences returns a copy of the candidate's host preferences sorted by priority,
// highest first. Equal priorities keep their configured order.
func sortHostPreferences(candidate *ServerStartCandidate) []HostPreference {
	sorted := make([]HostPreference, len(candidate.HostPreferences))
	copy(sorted, candidate.HostPreferences)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority > sorted[j].Priority
	})
	return sorted
}

// analyzeConstraints calculates how constrained each candidate is
func (r *ServerAllocator) analyzeConstraints(candidates []*ServerStartCandidate, hostCapacities map[string]*HostCapacity) []CandidateConstraint {
	constraints := make([]CandidateConstraint, len(candidates))
	for i, candidate := range candidates {
		constraints[i] = r.calculateCandidateConstraint(candidate, hostCapacities)
	}
	return constraints
}

// calculateCandidateConstraint computes the constraint metrics for a single candidate
func (r *ServerAllocator) calculateCandidateConstraint(candidate *ServerStartCandidate, hostCapacities map[string]*HostCapacity) CandidateConstraint {
	validHosts, totalAvailableSlots := r.countValidHostsAndSlots(candidate, hostCapacities)

	return CandidateConstraint{
		Candidate:       candidate,
		ValidHostCount:  validHosts,
		ConstraintScore: r.computeConstraintScore(validHosts, totalAvailableSlots, candidate.MaxMemory),
	}
}

// countValidHostsAndSlots counts hosts that can fit the candidate and their available slots
func (r *ServerAllocator) countValidHostsAndSlots(candidate *ServerStartCandidate, hostCapacities map[string]*HostCapacity) (validHosts int, totalSlots int) {
	for _, pref := range candidate.HostPreferences {
		if capacity, exists := hostCapacities[pref.HostID]; exists {
			availableSlots := capacity.MaxConcurrentStart - capacity.StartingServers

			if hasMemoryCapacity(capacity, candidate.MaxMemory) && availableSlots > 0 {
				validHosts++
				totalSlots += availableSlots
			}
		}
	}
	return validHosts, totalSlots
}

// computeConstraintScore calculates a score representing how constrained a candidate is
// Lower score = more constrained (fewer options relative to memory requirements)
func (r *ServerAllocator) computeConstraintScore(validHosts, totalAvailableSlots int, maxMemory int32) float64 {
	if validHosts == 0 {
		return 0
	}

	memoryFactor := float64(maxMemory)
	if memoryFactor == 0 {
		memoryFactor = 1
	}

	return float64(validHosts) * float64(totalAvailableSlots) / memoryFactor
}

// sortByConstraintsAndPriority sorts considering both constraints and priority. Candidates that
// compare equal keep their input order.
func (r *ServerAllocator) sortByConstraintsAndPriority(constraints []CandidateConstraint) []*ServerStartCandidate {
	sort.SliceStable(constraints, func(i, j int) bool {
		if constraints[i].ValidHostCount == 0 && constraints[j].ValidHostCount > 0 {
			return false
		}
		if constraints[j].ValidHostCount == 0 && constraints[i].ValidHostCount > 0 {
			return true
		}

		if constraints[i].ValidHostCount == 1 && constraints[j].ValidHostCount > 1 {
			return true
		}
		if constraints[j].ValidHostCount == 1 && constraints[i].ValidHostCount > 1 {
			return false
		}

		var weightPriority float64
		if constraints[i].ValidHostCount <= 2 || constraints[j].ValidHostCount <= 2 {
			weightPriority = 0.6
		} else {
			weightPriority = 0.8
		}
		weightConstraint := 1.0 - weightPriority

		scoreI := float64(constraints[i].Candidate.Priority)*weightPriority +
			(100.0/(1.0+constraints[i].ConstraintScore))*weightConstraint
		scoreJ := float64(constraints[j].Candidate.Priority)*weightPriority +
			(100.0/(1.0+constraints[j].ConstraintScore))*weightConstraint

		return scoreI > scoreJ
	})

	result := make([]*ServerStartCandidate, len(constraints))
	for i, c := range constraints {
		result[i] = c.Candidate
	}
	return result
}

// relocationNode is a host in a relocation chain that has to make room for the incoming
// candidate, by moving one of its assigned candidates on to the next host of the chain.
type relocationNode struct {
	hostID   string
	incoming *ServerStartCandidate
	// parent is the index of the node whose host the incoming candidate leaves, or -1 when the
	// incoming candidate is the one being placed.
	parent int
	// moves counts the moves the chain needs up to and including moving a candidate off this host.
	moves int
}

// relocationChain is a chain of moves that makes room for a candidate: each node's incoming
// candidate moves onto the node's host, and the chain ends with lastMoved moving to lastTarget,
// which has room for it.
type relocationChain struct {
	path       []relocationNode
	lastMoved  *ServerStartCandidate
	lastTarget string
}

// findRelocationChain searches breadth-first for a chain of at most MaxCascadeDepth moves that
// makes room for the candidate on the host. Only candidates assigned in this pass move. The search
// takes each other host into the chain at most once, and only when the arriving candidate fits
// there in place of one assigned to it, so its cost grows with the number of hosts and
// assignments, not exponentially. Because it keeps only the first way it reaches a host, it can
// miss a chain that reaches that host with a different candidate.
func (r *ServerAllocator) findRelocationChain(candidate *ServerStartCandidate, hostID string, state *State) (relocationChain, bool) {
	search := relocationSearch{
		allocator: r,
		state:     state,
		nodes:     []relocationNode{{hostID: hostID, incoming: candidate, parent: -1, moves: 1}},
		visited:   map[string]bool{hostID: true},
	}
	for index := 0; index < len(search.nodes); index++ {
		chain, found := search.searchFrom(index)
		if found {
			return chain, true
		}
	}
	return relocationChain{}, false
}

// relocationSearch holds the hosts findRelocationChain has reached so far.
type relocationSearch struct {
	allocator *ServerAllocator
	state     *State
	nodes     []relocationNode
	visited   map[string]bool
}

// searchFrom looks at each candidate assigned to the node's host whose leaving makes room for the
// node's incoming candidate. It returns a chain as soon as one ends, and adds the hosts the search
// can go on from.
func (s *relocationSearch) searchFrom(index int) (relocationChain, bool) {
	node := s.nodes[index]
	for _, leaving := range s.state.onHost[node.hostID] {
		if !s.allocator.canFitInPlaceOf(node.incoming, leaving, node.hostID, s.state) {
			continue
		}
		chain, found := s.searchTargetsOf(index, leaving)
		if found {
			return chain, true
		}
	}
	return relocationChain{}, false
}

// searchTargetsOf looks for a host the leaving candidate could move to from the node's host. A host
// with room ends the chain; a host where it fits in place of another candidate joins the search.
func (s *relocationSearch) searchTargetsOf(index int, leaving *ServerStartCandidate) (relocationChain, bool) {
	for _, pref := range s.state.preferencesOf(leaving) {
		s.state.relocationSteps++
		if s.state.relocationSteps > MaxRelocationSteps {
			return relocationChain{}, false
		}
		target := pref.HostID
		if isOnChain(s.nodes, index, target) {
			continue
		}
		if s.allocator.canFit(leaving, target, s.state) {
			chain := relocationChain{path: chainPath(s.nodes, index), lastMoved: leaving, lastTarget: target}
			return chain, true
		}
		if s.canContinueAt(index, leaving, target) {
			s.visited[target] = true
			next := relocationNode{hostID: target, incoming: leaving, parent: index, moves: s.nodes[index].moves + 1}
			s.nodes = append(s.nodes, next)
		}
	}
	return relocationChain{}, false
}

// canContinueAt reports whether the search should go on at the target host with the leaving
// candidate arriving there.
func (s *relocationSearch) canContinueAt(index int, leaving *ServerStartCandidate, target string) bool {
	withinDepth := s.nodes[index].moves < MaxCascadeDepth
	return withinDepth && !s.visited[target] && s.allocator.canMakeRoomFor(leaving, target, s.state)
}

// canMakeRoomFor reports whether the candidate fits on the host in place of one of the
// candidates assigned to it.
func (r *ServerAllocator) canMakeRoomFor(candidate *ServerStartCandidate, hostID string, state *State) bool {
	for _, assigned := range state.onHost[hostID] {
		if r.canFitInPlaceOf(candidate, assigned, hostID, state) {
			return true
		}
	}
	return false
}

// canFitInPlaceOf reports whether the incoming candidate fits on the host once the assigned
// candidate leaves it. The start slot the leaving candidate frees is the one the incoming takes.
func (r *ServerAllocator) canFitInPlaceOf(incoming, leaving *ServerStartCandidate, hostID string, state *State) bool {
	capacity := state.capacities[hostID]
	memoryAfterLeaving := int64(capacity.UsedMemory) - int64(leaving.MaxMemory)
	return memoryAfterLeaving+int64(incoming.MaxMemory) <= int64(capacity.MaxMemory)
}

// isOnChain reports whether the host is on the chain that ends at nodes[index].
func isOnChain(nodes []relocationNode, index int, hostID string) bool {
	for i := index; i != -1; i = nodes[i].parent {
		if nodes[i].hostID == hostID {
			return true
		}
	}
	return false
}

// chainPath returns the nodes of the chain that ends at nodes[index], from its first node on.
func chainPath(nodes []relocationNode, index int) []relocationNode {
	var path []relocationNode
	for i := index; i != -1; i = nodes[i].parent {
		path = append(path, nodes[i])
	}
	slices.Reverse(path)
	return path
}

// applyRelocationChain makes the chain's moves from its end, so each host has room before its
// incoming candidate arrives, and then assigns the candidate.
func (r *ServerAllocator) applyRelocationChain(candidate *ServerStartCandidate, chain relocationChain, state *State) {
	r.unassign(chain.lastMoved, state)
	r.assign(chain.lastMoved, chain.lastTarget, state)
	for i := len(chain.path) - 1; i > 0; i-- {
		node := chain.path[i]
		r.unassign(node.incoming, state)
		r.assign(node.incoming, node.hostID, state)
	}
	r.assign(candidate, chain.path[0].hostID, state)
}

func (r *ServerAllocator) assign(candidate *ServerStartCandidate, hostID string, state *State) {
	state.assignments[candidate] = hostID
	state.onHost[hostID] = append(state.onHost[hostID], candidate)
	state.changes++
	if capacity, exists := state.capacities[hostID]; exists {
		capacity.UsedMemory += candidate.MaxMemory
		capacity.StartingServers++
	}
}

func (r *ServerAllocator) unassign(candidate *ServerStartCandidate, state *State) {
	if hostID, exists := state.assignments[candidate]; exists {
		delete(state.assignments, candidate)
		state.changes++
		state.unassignments++
		state.onHost[hostID] = slices.DeleteFunc(state.onHost[hostID], func(assigned *ServerStartCandidate) bool {
			return assigned == candidate
		})
		if capacity, ok := state.capacities[hostID]; ok {
			capacity.UsedMemory -= candidate.MaxMemory
			capacity.StartingServers--
		}
	}
}

func (r *ServerAllocator) canFit(candidate *ServerStartCandidate, hostID string, state *State) bool {
	capacity, exists := state.capacities[hostID]
	if !exists {
		return false
	}

	hasMemory := hasMemoryCapacity(capacity, candidate.MaxMemory)
	hasStartSlot := capacity.StartingServers < capacity.MaxConcurrentStart

	return hasMemory && hasStartSlot
}

// determineFailureReason checks why a candidate couldn't be allocated
// Returns ReasonConcurrentStartLimit if any preferred host has memory but no start slots
// Returns ReasonNoCapacity otherwise
func (r *ServerAllocator) determineFailureReason(candidate *ServerStartCandidate, state *State) Reason {
	for _, pref := range candidate.HostPreferences {
		capacity, exists := state.capacities[pref.HostID]
		if !exists {
			continue
		}

		hasMemory := hasMemoryCapacity(capacity, candidate.MaxMemory)
		hasStartSlot := capacity.StartingServers < capacity.MaxConcurrentStart

		if hasMemory && !hasStartSlot {
			return ReasonConcurrentStartLimit
		}
	}
	return ReasonNoCapacity
}

func hasMemoryCapacity(capacity *HostCapacity, requestedMemory int32) bool {
	return int64(capacity.UsedMemory)+int64(requestedMemory) <= int64(capacity.MaxMemory)
}

func (r *ServerAllocator) copyCapacities(capacities map[string]*HostCapacity) map[string]*HostCapacity {
	copied := make(map[string]*HostCapacity)
	for k, v := range capacities {
		copied[k] = &HostCapacity{
			HostID:             v.HostID,
			MaxMemory:          v.MaxMemory,
			UsedMemory:         v.UsedMemory,
			StartingServers:    v.StartingServers,
			MaxConcurrentStart: v.MaxConcurrentStart,
		}
	}
	return copied
}

// toServerAllocationsWithDecisions returns the assigned candidates by priority, and in placement
// order within a priority, so callers that act on them one by one do so in a fixed order.
func (r *ServerAllocator) toServerAllocationsWithDecisions(
	placementOrder []*ServerStartCandidate,
	assignments map[*ServerStartCandidate]string,
	result *Result,
) []ServerAllocation {
	var allocations []ServerAllocation
	for _, candidate := range placementOrder {
		hostID, assigned := assignments[candidate]
		if !assigned {
			continue
		}
		serverHost := r.getServerHostByID(hostID)
		if serverHost == nil {
			logger.Warn("Server host not found during allocation", zap.String("serverhost_id", hostID))
			continue
		}
		allocations = append(allocations, ServerAllocation{
			Candidate:  candidate,
			Serverhost: serverHost,
		})

		// Record allocation decision
		decision := r.createSuccessDecision(candidate, hostID)
		result.Decisions = append(result.Decisions, decision)
	}

	sort.SliceStable(allocations, func(i, j int) bool {
		return allocations[i].Candidate.Priority > allocations[j].Candidate.Priority
	})

	return allocations
}

func (r *ServerAllocator) getServerHostByID(hostID string) *db.Serverhost {
	for _, host := range r.networkInfo.GetHosts() {
		if host.ID.String() == hostID {
			return &host
		}
	}
	return nil
}

// recordFailure records a failed decision for the candidate, or only counts it once
// MaxRecordedFailures are recorded. Candidates without an active preferred host fail first. The
// others fail when allocation reaches them, or, when taken off a host for a higher-priority
// candidate, when that candidate is placed.
func (r *ServerAllocator) recordFailure(candidate *ServerStartCandidate, reason Reason, result *Result) {
	if result.recordedFailures >= MaxRecordedFailures {
		result.OmittedFailures++
		return
	}
	result.recordedFailures++
	result.Decisions = append(result.Decisions, r.createFailedDecision(candidate, reason))
}

func (r *ServerAllocator) createFailedDecision(candidate *ServerStartCandidate, reason Reason) Decision {
	decision := Decision{
		IsPersistent:    candidate.IsPersistent,
		MaxMemory:       candidate.MaxMemory,
		Success:         false,
		FailureReason:   reason,
		HostPreferences: r.buildHostPreferenceInfos(candidate),
		Priority:        candidate.Priority,
	}

	if candidate.Group != nil {
		decision.ServerGroupID = candidate.Group.ID.String()
		decision.ServerGroupName = candidate.Group.Name
	}

	if candidate.PersistentServer != nil {
		decision.PersistentServerID = candidate.PersistentServer.ID.String()
	}

	return decision
}

func (r *ServerAllocator) createSuccessDecision(candidate *ServerStartCandidate, hostID string) Decision {
	decision := Decision{
		IsPersistent:    candidate.IsPersistent,
		MaxMemory:       candidate.MaxMemory,
		Success:         true,
		AssignedHostID:  hostID,
		HostPreferences: r.buildHostPreferenceInfos(candidate),
		Priority:        candidate.Priority,
	}

	if candidate.Group != nil {
		decision.ServerGroupID = candidate.Group.ID.String()
		decision.ServerGroupName = candidate.Group.Name
	}

	if candidate.PersistentServer != nil {
		decision.PersistentServerID = candidate.PersistentServer.ID.String()
	}

	if host := r.getServerHostByID(hostID); host != nil {
		decision.AssignedHostName = host.HostName
	}

	return decision
}

func (r *ServerAllocator) buildHostPreferenceInfos(candidate *ServerStartCandidate) []HostPreferenceInfo {
	infos := make([]HostPreferenceInfo, len(candidate.HostPreferences))
	for i, pref := range candidate.HostPreferences {
		infos[i] = HostPreferenceInfo{
			HostID:   pref.HostID,
			Priority: pref.Priority,
		}
		if host := r.getServerHostByID(pref.HostID); host != nil {
			infos[i].HostName = host.HostName
		}
	}
	return infos
}
