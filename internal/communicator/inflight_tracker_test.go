package communicator

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMarkInFlight_Basic(t *testing.T) {
	tracker := NewInFlightTracker(10)

	// First mark should succeed
	if !tracker.MarkInFlight("network1", "server1") {
		t.Error("expected first MarkInFlight to succeed")
	}

	// Second mark for same server should fail (deduplication)
	if tracker.MarkInFlight("network1", "server1") {
		t.Error("expected duplicate MarkInFlight to fail")
	}

	// Same server on different network should succeed
	if !tracker.MarkInFlight("network2", "server1") {
		t.Error("expected MarkInFlight on different network to succeed")
	}

	// Different server on same network should succeed
	if !tracker.MarkInFlight("network1", "server2") {
		t.Error("expected MarkInFlight for different server to succeed")
	}
}

func TestMarkComplete(t *testing.T) {
	tracker := NewInFlightTracker(10)

	tracker.MarkInFlight("network1", "server1")

	if tracker.MarkInFlight("network1", "server1") {
		t.Error("expected a second mark to fail while the server is in flight")
	}

	tracker.MarkComplete("network1", "server1")

	if !tracker.MarkInFlight("network1", "server1") {
		t.Error("expected MarkInFlight to succeed after MarkComplete")
	}
}

func TestMarkComplete_NonExistent(_ *testing.T) {
	tracker := NewInFlightTracker(10)

	// Should not panic for non-existent network
	tracker.MarkComplete("nonexistent", "server1")
}

func TestTryAcquireSlot_Basic(t *testing.T) {
	tracker := NewInFlightTracker(2)

	// Should acquire first two slots
	if !tracker.TryAcquireSlot("network1", 100*time.Millisecond) {
		t.Error("expected first slot acquisition to succeed")
	}
	if !tracker.TryAcquireSlot("network1", 100*time.Millisecond) {
		t.Error("expected second slot acquisition to succeed")
	}

	// Third should timeout (only 2 slots available)
	start := time.Now()
	if tracker.TryAcquireSlot("network1", 50*time.Millisecond) {
		t.Error("expected third slot acquisition to timeout")
	}
	elapsed := time.Since(start)

	if elapsed < 50*time.Millisecond {
		t.Errorf("expected timeout to take at least 50ms, took %v", elapsed)
	}
}

func TestReleaseSlot(t *testing.T) {
	tracker := NewInFlightTracker(1)

	// Acquire the only slot
	if !tracker.TryAcquireSlot("network1", 100*time.Millisecond) {
		t.Error("expected slot acquisition to succeed")
	}

	// Next acquire should fail
	if tracker.TryAcquireSlot("network1", 10*time.Millisecond) {
		t.Error("expected slot acquisition to fail when full")
	}

	// Release and try again
	tracker.ReleaseSlot("network1")

	if !tracker.TryAcquireSlot("network1", 100*time.Millisecond) {
		t.Error("expected slot acquisition to succeed after release")
	}
}

func TestReleaseSlot_NonExistent(_ *testing.T) {
	tracker := NewInFlightTracker(10)

	// Should not panic for non-existent network
	tracker.ReleaseSlot("nonexistent")
}

func TestReleaseSlot_EmptyChannel(_ *testing.T) {
	tracker := NewInFlightTracker(10)

	// Create the network tracker
	tracker.MarkInFlight("network1", "server1")

	// Release without acquiring should not panic
	tracker.ReleaseSlot("network1")
}

func TestGetStats(t *testing.T) {
	tracker := NewInFlightTracker(10)

	stats := tracker.GetStats()
	if stats.TotalInFlight != 0 || stats.NetworkCount != 0 {
		t.Error("expected empty stats initially")
	}

	tracker.MarkInFlight("network1", "server1")
	tracker.MarkInFlight("network1", "server2")
	tracker.MarkInFlight("network2", "server1")

	stats = tracker.GetStats()

	if stats.TotalInFlight != 3 {
		t.Errorf("expected TotalInFlight=3, got %d", stats.TotalInFlight)
	}
	if stats.NetworkCount != 2 {
		t.Errorf("expected NetworkCount=2, got %d", stats.NetworkCount)
	}
	if stats.PerNetworkStats["network1"] != 2 {
		t.Errorf("expected network1 count=2, got %d", stats.PerNetworkStats["network1"])
	}
	if stats.PerNetworkStats["network2"] != 1 {
		t.Errorf("expected network2 count=1, got %d", stats.PerNetworkStats["network2"])
	}
}

func TestRemoveIdleNetworkTrackers(t *testing.T) {
	tracker := NewInFlightTracker(10)

	tracker.MarkInFlight("network1", "server1")
	tracker.MarkInFlight("network2", "server1")

	tracker.MarkComplete("network1", "server1")
	tracker.MarkComplete("network2", "server1")

	tracker.RemoveIdleNetworkTrackers()

	stats := tracker.GetStats()
	if stats.NetworkCount != 0 {
		t.Errorf("expected all networks to be cleaned up, got %d", stats.NetworkCount)
	}
}

func TestRemoveIdleNetworkTrackers_KeepsActive(t *testing.T) {
	tracker := NewInFlightTracker(10)

	tracker.MarkInFlight("network1", "server1")
	tracker.MarkInFlight("network2", "server1")

	// Complete only network1
	tracker.MarkComplete("network1", "server1")

	tracker.RemoveIdleNetworkTrackers()

	stats := tracker.GetStats()
	if stats.NetworkCount != 1 {
		t.Errorf("expected 1 network remaining, got %d", stats.NetworkCount)
	}
	if _, exists := stats.PerNetworkStats["network2"]; !exists {
		t.Error("expected network2 to still exist")
	}
}

func TestConcurrentMarkInFlight(t *testing.T) {
	tracker := NewInFlightTracker(100)

	var wg sync.WaitGroup
	var successCount atomic.Int32

	// Try to mark the same server from multiple goroutines
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tracker.MarkInFlight("network1", "server1") {
				successCount.Add(1)
			}
		}()
	}

	wg.Wait()

	// Only one should succeed
	if successCount.Load() != 1 {
		t.Errorf("expected exactly 1 successful mark, got %d", successCount.Load())
	}
}

func TestConcurrentSlotAcquisition(t *testing.T) {
	maxSlots := 5
	tracker := NewInFlightTracker(maxSlots)

	var wg sync.WaitGroup
	var acquired atomic.Int32
	goroutineCount := 20

	// All try to acquire at once
	for i := 0; i < goroutineCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tracker.TryAcquireSlot("network1", 50*time.Millisecond) {
				acquired.Add(1)
				// Hold the slot briefly
				time.Sleep(100 * time.Millisecond)
				tracker.ReleaseSlot("network1")
			}
		}()
	}

	wg.Wait()

	// Should have acquired exactly maxSlots (others timed out)
	if acquired.Load() != int32(maxSlots) {
		t.Errorf("expected %d acquisitions, got %d", maxSlots, acquired.Load())
	}
}

func TestConcurrentMarkAndComplete(t *testing.T) {
	tracker := NewInFlightTracker(100)

	var wg sync.WaitGroup
	iterations := 100

	for i := 0; i < iterations; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			serverID := fmt.Sprintf("server%d", id%10) // Reuse 10 server IDs

			if tracker.MarkInFlight("network1", serverID) {
				time.Sleep(time.Millisecond)
				tracker.MarkComplete("network1", serverID)
			}
		}(i)
	}

	wg.Wait()

	// All should be complete
	stats := tracker.GetStats()
	if stats.TotalInFlight != 0 {
		t.Errorf("expected 0 in-flight after completion, got %d", stats.TotalInFlight)
	}
}

func TestMultipleNetworksIsolation(t *testing.T) {
	tracker := NewInFlightTracker(1)

	// Each network has its own slot limit
	if !tracker.TryAcquireSlot("network1", 10*time.Millisecond) {
		t.Error("expected network1 slot acquisition to succeed")
	}
	if !tracker.TryAcquireSlot("network2", 10*time.Millisecond) {
		t.Error("expected network2 slot acquisition to succeed")
	}

	// But each is limited independently
	if tracker.TryAcquireSlot("network1", 10*time.Millisecond) {
		t.Error("expected network1 second slot to fail")
	}
	if tracker.TryAcquireSlot("network2", 10*time.Millisecond) {
		t.Error("expected network2 second slot to fail")
	}
}

func TestExecuteWithSlot_Success(t *testing.T) {
	tracker := NewInFlightTracker(1)
	networkID := "network1"
	serverID := "server1"

	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked in-flight")
	}

	actionRan := false
	tracker.ExecuteWithSlot(
		context.Background(),
		networkID,
		serverID,
		100*time.Millisecond,
		func(_ context.Context) {
			actionRan = true
		},
	)

	if !actionRan {
		t.Fatal("expected action to run")
	}
	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked complete after action")
	}
}

func TestExecuteWithSlot_Timeout(t *testing.T) {
	tracker := NewInFlightTracker(1)
	networkID := "network1"
	serverID := "server1"

	// Fill the only slot so ExecuteWithSlot must time out.
	if !tracker.TryAcquireSlot(networkID, 100*time.Millisecond) {
		t.Fatal("expected setup slot acquisition to succeed")
	}
	defer tracker.ReleaseSlot(networkID)

	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked in-flight")
	}

	actionRan := false
	tracker.ExecuteWithSlot(
		context.Background(),
		networkID,
		serverID,
		20*time.Millisecond,
		func(_ context.Context) {
			actionRan = true
		},
	)

	if actionRan {
		t.Fatal("did not expect action to run when slot acquisition times out")
	}
	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked complete after timeout")
	}
}

func TestExecuteWithSlot_NilActionMarksComplete(t *testing.T) {
	tracker := NewInFlightTracker(1)
	networkID := "network1"
	serverID := "server1"

	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked in-flight")
	}

	tracker.ExecuteWithSlot(
		context.Background(),
		networkID,
		serverID,
		20*time.Millisecond,
		nil,
	)

	if !tracker.MarkInFlight(networkID, serverID) {
		t.Fatal("expected server to be marked complete when action is nil")
	}
}
