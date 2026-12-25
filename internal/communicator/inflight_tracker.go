package communicator

import (
	"context"
	"controller-v2/internal/wideevent"
	"sync"
	"time"
)

const requestSlotAcquireTimeout = 5 * time.Second

// InFlightTracker coordinates duplicate suppression and per-network concurrency.
type InFlightTracker struct {
	mu              sync.RWMutex
	networkTrackers map[string]*NetworkTracker
	maxPerNetwork   int
}

// NetworkTracker tracks active requests and execution slots for one network.
type NetworkTracker struct {
	mu        sync.RWMutex
	inflight  map[string]struct{}
	semaphore chan struct{}
}

// TrackerStats summarizes in-flight work across tracked networks.
type TrackerStats struct {
	TotalInFlight   int
	NetworkCount    int
	PerNetworkStats map[string]int
}

// NewInFlightTracker creates a tracker with the given concurrency limit.
func NewInFlightTracker(maxConcurrentPerNetwork int) *InFlightTracker {
	return &InFlightTracker{
		networkTrackers: make(map[string]*NetworkTracker),
		maxPerNetwork:   maxConcurrentPerNetwork,
	}
}

// MarkInFlight records a server request unless one is already active.
// The request stays active until MarkComplete, however long it runs.
func (t *InFlightTracker) MarkInFlight(networkID, serverID string) bool {
	tracker := t.getOrCreateNetworkTracker(networkID)

	tracker.mu.Lock()
	defer tracker.mu.Unlock()

	if _, exists := tracker.inflight[serverID]; exists {
		return false
	}

	tracker.inflight[serverID] = struct{}{}
	return true
}

// TryAcquireSlot waits up to the timeout for a network execution slot.
func (t *InFlightTracker) TryAcquireSlot(networkID string, timeout time.Duration) bool {
	tracker := t.getOrCreateNetworkTracker(networkID)

	select {
	case tracker.semaphore <- struct{}{}:
		return true
	case <-time.After(timeout):
		return false
	}
}

// ReleaseSlot releases one execution slot for the network.
func (t *InFlightTracker) ReleaseSlot(networkID string) {
	tracker := t.getNetworkTracker(networkID)
	if tracker == nil {
		return
	}

	select {
	case <-tracker.semaphore:
	default:
	}
}

// MarkComplete removes a server request from the in-flight set.
func (t *InFlightTracker) MarkComplete(networkID, serverID string) {
	tracker := t.getNetworkTracker(networkID)
	if tracker == nil {
		return
	}

	tracker.mu.Lock()
	delete(tracker.inflight, serverID)
	tracker.mu.Unlock()
}

// DispatchWithSlot starts an action if the server is not already in flight.
func (t *InFlightTracker) DispatchWithSlot(
	ctx context.Context,
	networkID string,
	serverID string,
	action func(context.Context),
) {
	if networkID == "" || serverID == "" || action == nil {
		return
	}

	if !t.MarkInFlight(networkID, serverID) {
		return
	}

	go t.ExecuteWithSlot(ctx, networkID, serverID, requestSlotAcquireTimeout, action)
}

// ExecuteWithSlot runs an action after acquiring a network execution slot.
func (t *InFlightTracker) ExecuteWithSlot(
	ctx context.Context,
	networkID string,
	serverID string,
	timeout time.Duration,
	action func(context.Context),
) {
	if action == nil {
		t.MarkComplete(networkID, serverID)
		return
	}

	if !t.TryAcquireSlot(networkID, timeout) {
		emitSlotTimeoutEvent(networkID, serverID)
		t.MarkComplete(networkID, serverID)
		return
	}

	// Deferred calls run in reverse: release the slot while the marker
	// still keeps cleanup from dropping this network's tracker.
	defer t.MarkComplete(networkID, serverID)
	defer t.ReleaseSlot(networkID)

	action(ctx)
}

func emitSlotTimeoutEvent(networkID, serverID string) {
	event := wideevent.New("server_request")
	event.Operation = "slot_timeout"
	event.NetworkID = networkID
	event.ServerID = serverID
	event.SetError("slot_timeout", "couldn't acquire slot within timeout (network likely overloaded)")
	wideevent.Emit(event)
}

// GetStats returns a snapshot of tracked in-flight work.
func (t *InFlightTracker) GetStats() TrackerStats {
	t.mu.RLock()
	defer t.mu.RUnlock()

	stats := TrackerStats{
		NetworkCount:    len(t.networkTrackers),
		PerNetworkStats: make(map[string]int, len(t.networkTrackers)),
	}

	for networkID, tracker := range t.networkTrackers {
		tracker.mu.RLock()
		count := len(tracker.inflight)
		tracker.mu.RUnlock()

		stats.PerNetworkStats[networkID] = count
		stats.TotalInFlight += count
	}

	return stats
}

// RemoveIdleNetworkTrackers removes the trackers of networks without active requests.
func (t *InFlightTracker) RemoveIdleNetworkTrackers() {
	t.mu.Lock()
	defer t.mu.Unlock()

	for networkID, tracker := range t.networkTrackers {
		tracker.mu.RLock()
		isEmpty := len(tracker.inflight) == 0
		tracker.mu.RUnlock()

		if isEmpty {
			delete(t.networkTrackers, networkID)
		}
	}
}

// getNetworkTracker returns nil if the network doesn't exist (read-only lookup)
func (t *InFlightTracker) getNetworkTracker(networkID string) *NetworkTracker {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.networkTrackers[networkID]
}

// getOrCreateNetworkTracker uses double-checked locking for better read performance
func (t *InFlightTracker) getOrCreateNetworkTracker(networkID string) *NetworkTracker {
	// Fast path: read lock
	t.mu.RLock()
	tracker, exists := t.networkTrackers[networkID]
	t.mu.RUnlock()

	if exists {
		return tracker
	}

	// Slow path: write lock with double-check
	t.mu.Lock()
	defer t.mu.Unlock()

	if tracker, exists = t.networkTrackers[networkID]; exists {
		return tracker
	}

	tracker = &NetworkTracker{
		inflight:  make(map[string]struct{}),
		semaphore: make(chan struct{}, t.maxPerNetwork),
	}
	t.networkTrackers[networkID] = tracker
	return tracker
}
