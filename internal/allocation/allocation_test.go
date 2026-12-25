package allocation

import (
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Test helper types
type testHost struct {
	id        string
	maxMemory int32
	active    bool
}

type testServer struct {
	hostID string
	memory int64
	state  string
}

type testCandidate struct {
	name      string
	priority  int
	memory    int32
	hostPrefs []HostPreference
}

// Test fixtures
func newTestHost(id string, maxMemory int32) testHost {
	return testHost{
		id:        id,
		maxMemory: maxMemory,
		active:    true,
	}
}

func newTestServer2(hostID string, memory int64, state string) testServer {
	return testServer{
		hostID: hostID,
		memory: memory,
		state:  state,
	}
}

func newTestCandidate(name string, priority int, memory int32) testCandidate {
	return testCandidate{
		name:      name,
		priority:  priority,
		memory:    memory,
		hostPrefs: []HostPreference{},
	}
}

// Helper functions for pgx types
func newTestTimestamp(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:  t,
		Valid: true,
	}
}

func generateTestUUID(id string) pgtype.UUID {
	uuid := pgtype.UUID{}
	_ = uuid.Scan(id)
	return uuid
}

func newTestMcNetwork(name string) db.McNetwork {
	return db.McNetwork{
		ID:        generateTestUUID("00000000-0000-0000-0000-000000000000"),
		Name:      name,
		CreatedAt: newTestTimestamp(time.Now()),
		UpdatedAt: newTestTimestamp(time.Now()),
	}
}

// Builder methods for test candidate
func (tc testCandidate) withHostPreference(hostID string, priority int) testCandidate {
	tc.hostPrefs = append(tc.hostPrefs, HostPreference{
		HostID:   hostID,
		Priority: priority,
	})
	return tc
}

// Conversion methods
func (th testHost) toServerhost() db.Serverhost {
	hostID := generateTestUUID(th.id)

	keepAlive := pgtype.Timestamptz{
		Time:  time.Now(),
		Valid: true,
	}
	if !th.active {
		keepAlive.Time = time.Now().Add(-time.Hour)
	}

	return db.Serverhost{
		ID:            hostID,
		MaximumMemory: th.maxMemory,
		LastKeepAlive: keepAlive,
	}
}

func (ts testServer) toServer() util.ServerWithMetrics {
	serverhostID := generateTestUUID(ts.hostID)

	server := db.Server{
		ServerhostID: serverhostID,
		MaxMemory:    ts.memory,
		State:        ts.state,
	}
	return util.ServerWithMetrics{
		Server: &server,
		Metrics: cache.ServerMetrics{
			CPUUsage:     0,
			MemoryUsage:  0,
			LastActivity: time.Now(),
			PlayerCount:  0,
			UpdatedAt:    time.Now(),
		},
	}
}

func (tc testCandidate) toServerStartCandidate() *ServerStartCandidate {
	return &ServerStartCandidate{
		Priority:         tc.priority,
		Group:            nil, // Not relevant for tests
		PersistentServer: nil, // Not relevant for tests
		MaxMemory:        tc.memory,
		HostPreferences:  tc.hostPrefs,
	}
}

// Test utilities
type testSetup struct {
	hosts      []testHost
	servers    []testServer
	candidates []testCandidate
}

func (ts testSetup) createAllocator() *ServerAllocator {
	serverHosts := make([]db.Serverhost, len(ts.hosts))
	for i, host := range ts.hosts {
		serverHosts[i] = host.toServerhost()
	}

	servers := make([]util.ServerWithMetrics, len(ts.servers))
	for i, server := range ts.servers {
		servers[i] = server.toServer()
	}

	// Create a test network
	network := newTestMcNetwork("test-network")

	// Create NetworkInfo with all required parameters
	networkInfo := util.NewNetworkInfo(
		network,
		servers,
		[]db.ServerGroup{}, // Empty server groups for these tests
		serverHosts,
		[]db.Blueprint{},        // Empty blueprints
		[]db.PersistentServer{}, // Empty persistent servers
		nil,
		[]db.Plugin{},
		[]db.PluginAssignment{},
		nil,
	)

	return NewServerAllocator(networkInfo)
}

// Since we no longer have CreateFunc, we need to track candidates by their test names
// We'll use a map to associate candidates with their test names
var candidateNameMap = make(map[*ServerStartCandidate]string)

func (ts testSetup) createCandidatesWithNames() []*ServerStartCandidate {
	candidates := make([]*ServerStartCandidate, len(ts.candidates))
	for i, candidate := range ts.candidates {
		ssc := candidate.toServerStartCandidate()
		candidateNameMap[ssc] = candidate.name
		candidates[i] = ssc
	}
	return candidates
}

func getAllocatedServerName(allocation ServerAllocation) string {
	name, exists := candidateNameMap[allocation.Candidate]
	if !exists {
		return "unknown"
	}
	return name
}

func findAllocationByName(allocations []ServerAllocation, name string) *ServerAllocation {
	for _, alloc := range allocations {
		if getAllocatedServerName(alloc) == name {
			return &alloc
		}
	}
	return nil
}

func getHostAllocationCount(allocations []ServerAllocation, hostID string) int {
	count := 0
	for _, alloc := range allocations {
		if getHostIDString(alloc.Serverhost.ID) == hostID {
			count++
		}
	}
	return count
}

func getHostIDString(uuid pgtype.UUID) string {
	if !uuid.Valid {
		return ""
	}
	return uuid.String()
}

func getAllocatedNames(allocations []ServerAllocation) []string {
	names := make([]string, len(allocations))
	for i, alloc := range allocations {
		names[i] = getAllocatedServerName(alloc)
	}
	return names
}

// Test cases
func TestBasicAllocation(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 1000),
			newTestHost("00000000-0000-0000-0000-000000000002", 1000),
		},
		candidates: []testCandidate{
			newTestCandidate("server1", 100, 400).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 50),
			newTestCandidate("server2", 90, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 80).
				withHostPreference("00000000-0000-0000-0000-000000000002", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 2)
	assert.Equal(t, 2, result.TotalCandidates)
	assert.Equal(t, 2, result.AllocatedCount)
	assert.Equal(t, 0, result.FailedCount)

	server1Alloc := findAllocationByName(allocations, "server1")
	server2Alloc := findAllocationByName(allocations, "server2")

	require.NotNil(t, server1Alloc)
	require.NotNil(t, server2Alloc)

	assert.Equal(t, "00000000-0000-0000-0000-000000000001", getHostIDString(server1Alloc.Serverhost.ID))
	assert.Equal(t, "00000000-0000-0000-0000-000000000002", getHostIDString(server2Alloc.Serverhost.ID))
}

func TestConstrainedServerAllocation(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 1000),
			newTestHost("00000000-0000-0000-0000-000000000002", 1000),
		},
		candidates: []testCandidate{
			newTestCandidate("high-priority-1", 100, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 80),
			newTestCandidate("high-priority-2", 90, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 80),
			newTestCandidate("high-priority-3", 80, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 80),
			newTestCandidate("limited-server", 10, 200).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, _ := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 4)

	limitedAlloc := findAllocationByName(allocations, "limited-server")
	require.NotNil(t, limitedAlloc, "limited-server should be allocated")
	assert.Equal(t, "00000000-0000-0000-0000-000000000001", getHostIDString(limitedAlloc.Serverhost.ID))
}

func TestCascadingReallocation(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 500),
			newTestHost("00000000-0000-0000-0000-000000000002", 500),
			newTestHost("00000000-0000-0000-0000-000000000003", 500),
		},
		candidates: []testCandidate{
			newTestCandidate("L1", 50, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 80),
			newTestCandidate("R1", 40, 300).
				withHostPreference("00000000-0000-0000-0000-000000000002", 100).
				withHostPreference("00000000-0000-0000-0000-000000000003", 80),
			newTestCandidate("B1", 10, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, _ := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 3)

	expectedAllocations := map[string]string{
		"B1": "00000000-0000-0000-0000-000000000001",
		"L1": "00000000-0000-0000-0000-000000000002",
		"R1": "00000000-0000-0000-0000-000000000003",
	}

	for name, expectedHost := range expectedAllocations {
		alloc := findAllocationByName(allocations, name)
		require.NotNil(t, alloc, "Server %s should be allocated", name)
		assert.Equal(t, expectedHost, getHostIDString(alloc.Serverhost.ID), "Server %s should be on expected host", name)
	}
}

func TestConcurrentStartLimit(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 10000),
			newTestHost("00000000-0000-0000-0000-000000000002", 10000),
		},
		servers: []testServer{
			newTestServer2("00000000-0000-0000-0000-000000000001", 100, util.ServerStateStarting),
		},
		candidates: []testCandidate{
			newTestCandidate("A", 100, 100).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("B", 99, 100).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("C", 98, 100).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("D", 97, 100).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("E", 96, 100).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 3, "Should respect MaxConcurrentStart limit")
	assert.Equal(t, 5, result.TotalCandidates)
	assert.Equal(t, 3, result.AllocatedCount)
	assert.Equal(t, 2, result.FailedCount) // D and E fail due to concurrent start limit

	host1Count := getHostAllocationCount(allocations, "00000000-0000-0000-0000-000000000001")
	host2Count := getHostAllocationCount(allocations, "00000000-0000-0000-0000-000000000002")

	assert.Equal(t, 1, host1Count, "Host1 should get 1 more server")
	assert.Equal(t, 2, host2Count, "Host2 should get 2 servers")

	allocatedNames := getAllocatedNames(allocations)
	assert.Contains(t, allocatedNames, "A", "Highest priority server should be allocated")
	assert.Contains(t, allocatedNames, "B", "Second highest priority server should be allocated")
	assert.Contains(t, allocatedNames, "C", "Third highest priority server should be allocated")
}

func TestCapacityConstraints(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 500),
			newTestHost("00000000-0000-0000-0000-000000000002", 600),
		},
		candidates: []testCandidate{
			newTestCandidate("high-1", 100, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("high-2", 90, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("low-1", 20, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100).
				withHostPreference("00000000-0000-0000-0000-000000000002", 90),
			newTestCandidate("limited-low", 10, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 3, "Should prune to fit capacity")
	assert.Equal(t, 4, result.TotalCandidates)
	assert.Equal(t, 3, result.AllocatedCount)
	assert.Positive(t, result.FailedCount, "Should have failed candidates")

	allocatedNames := getAllocatedNames(allocations)
	assert.Contains(t, allocatedNames, "high-1")
	assert.Contains(t, allocatedNames, "high-2")
	assert.NotContains(t, allocatedNames, "limited-low", "Limited low priority server should be dropped")
}

func TestNoValidHost(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 100),
		},
		candidates: []testCandidate{
			newTestCandidate("impossible", 100, 50).
				withHostPreference("00000000-0000-0000-0000-000000000002", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Empty(t, allocations, "Should not allocate server with no valid host")
	assert.Equal(t, 1, result.TotalCandidates)
	assert.Equal(t, 0, result.AllocatedCount)
	assert.Equal(t, 1, result.FailedCount)

	// Should have a decision with reason "no_viable_hosts"
	require.Len(t, result.Decisions, 1)
	assert.Equal(t, ReasonNoViableHosts, result.Decisions[0].FailureReason)
}

func TestDeepCascading(t *testing.T) {
	const numHosts = 5
	hosts := make([]testHost, numHosts)
	candidates := make([]testCandidate, numHosts)

	for i := 0; i < numHosts; i++ {
		hosts[i] = newTestHost(
			fmt.Sprintf("00000000-0000-0000-0000-00000000000%d", i+1),
			200,
		)
	}

	// Create chain of servers that can cascade
	for i := 0; i < numHosts-1; i++ {
		candidates[i] = newTestCandidate(
			fmt.Sprintf("chain-%c", 'A'+i),
			50-i,
			200,
		).withHostPreference(hosts[i].id, 100).
			withHostPreference(hosts[i+1].id, 80)
	}

	// Forcer server that needs first host
	candidates[numHosts-1] = newTestCandidate("forcer", 60, 200).
		withHostPreference(hosts[0].id, 100)

	setup := testSetup{
		hosts:      hosts,
		candidates: candidates,
	}

	allocator := setup.createAllocator()
	allocations, _ := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, numHosts, "All servers should be allocated through cascading")

	forcerAlloc := findAllocationByName(allocations, "forcer")
	require.NotNil(t, forcerAlloc)
	assert.Equal(t, hosts[0].id, getHostIDString(forcerAlloc.Serverhost.ID), "Forcer should get first host")
}

func TestMemoryAndConcurrentConstraints(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 1000),
		},
		servers: []testServer{
			newTestServer2("00000000-0000-0000-0000-000000000001", 400, "RUNNING"),
			newTestServer2("00000000-0000-0000-0000-000000000001", 300, util.ServerStateStarting),
		},
		candidates: []testCandidate{
			newTestCandidate("fits-memory", 100, 200).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
			newTestCandidate("too-big", 90, 400).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, _ := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 1, "Should only allocate within concurrent start limit")
	assert.Equal(t, "fits-memory", getAllocatedServerName(allocations[0]))
}

func TestInactiveHostsIgnored(t *testing.T) {
	activeHost := newTestHost("00000000-0000-0000-0000-000000000001", 1000)
	inactiveHost := newTestHost("00000000-0000-0000-0000-000000000002", 1000)
	inactiveHost.active = false

	setup := testSetup{
		hosts: []testHost{activeHost, inactiveHost},
		candidates: []testCandidate{
			newTestCandidate("server1", 100, 500).
				withHostPreference(inactiveHost.id, 100).
				withHostPreference(activeHost.id, 50),
		},
	}

	allocator := setup.createAllocator()
	allocations, _ := allocator.AllocateServers(setup.createCandidatesWithNames())

	assert.Len(t, allocations, 1)
	assert.Equal(t, activeHost.id, getHostIDString(allocations[0].Serverhost.ID), "Should use active host")
}

// Table-driven test for edge cases
func TestEdgeCases(t *testing.T) {
	testCases := []struct {
		name        string
		setup       testSetup
		expectCount int
		expectError bool
	}{
		{
			name: "empty hosts",
			setup: testSetup{
				hosts: []testHost{},
				candidates: []testCandidate{
					newTestCandidate("server1", 100, 100),
				},
			},
			expectCount: 0,
		},
		{
			name: "empty candidates",
			setup: testSetup{
				hosts: []testHost{
					newTestHost("00000000-0000-0000-0000-000000000001", 1000),
				},
				candidates: []testCandidate{},
			},
			expectCount: 0,
		},
		{
			name: "zero memory candidate",
			setup: testSetup{
				hosts: []testHost{
					newTestHost("00000000-0000-0000-0000-000000000001", 1000),
				},
				candidates: []testCandidate{
					newTestCandidate("zero-memory", 100, 0).
						withHostPreference("00000000-0000-0000-0000-000000000001", 100),
				},
			},
			expectCount: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			allocator := tc.setup.createAllocator()
			allocations, _ := allocator.AllocateServers(tc.setup.createCandidatesWithNames())
			assert.Len(t, allocations, tc.expectCount)
		})
	}
}

func TestMaxConcurrentStartLimitWithSingleHost(t *testing.T) {
	setup := testSetup{
		hosts: []testHost{
			newTestHost("00000000-0000-0000-0000-000000000001", 2000), // Plenty of memory for all 3 servers
		},
		candidates: []testCandidate{
			newTestCandidate("server-A", 100, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
			newTestCandidate("server-B", 90, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
			newTestCandidate("server-C", 80, 300).
				withHostPreference("00000000-0000-0000-0000-000000000001", 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	// Should only allocate 2 servers due to maxConcurrentStart limit (2)
	assert.Len(t, allocations, 2, "Should respect maxConcurrentStart limit of 2")
	assert.Equal(t, 1, result.FailedCount, "One server should fail due to concurrent start limit")

	// Verify all allocations are on the single host
	for _, alloc := range allocations {
		assert.Equal(t, "00000000-0000-0000-0000-000000000001", getHostIDString(alloc.Serverhost.ID),
			"All allocations should be on the single host")
	}

	// Verify the highest priority servers are allocated
	allocatedNames := getAllocatedNames(allocations)
	assert.Contains(t, allocatedNames, "server-A", "Highest priority server should be allocated")
	assert.Contains(t, allocatedNames, "server-B", "Second highest priority server should be allocated")
	assert.NotContains(t, allocatedNames, "server-C", "Lowest priority server should not be allocated due to concurrent start limit")
}

func TestLowPriorityAllocatedWhenHighPriorityHostOffline(t *testing.T) {
	onlineHost := newTestHost("00000000-0000-0000-0000-000000000001", 1000)
	offlineHost := newTestHost("00000000-0000-0000-0000-000000000002", 1000)
	offlineHost.active = false

	setup := testSetup{
		hosts: []testHost{onlineHost, offlineHost},
		candidates: []testCandidate{
			// High priority candidates can only start on the offline host
			newTestCandidate("high-priority-1", 100, 300).
				withHostPreference(offlineHost.id, 100),
			newTestCandidate("high-priority-2", 90, 300).
				withHostPreference(offlineHost.id, 100),
			// Low priority candidate can start on the online host
			newTestCandidate("low-priority", 10, 300).
				withHostPreference(onlineHost.id, 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	// The low priority server should still be allocated
	require.Len(t, allocations, 1, "Low priority server should be allocated when high priority hosts are offline")
	assert.Equal(t, "low-priority", getAllocatedServerName(allocations[0]))
	assert.Equal(t, onlineHost.id, getHostIDString(allocations[0].Serverhost.ID))

	// Verify allocation result
	assert.Equal(t, 3, result.TotalCandidates)
	assert.Equal(t, 1, result.AllocatedCount)
	assert.Equal(t, 2, result.FailedCount, "Two high priority candidates should fail due to no viable hosts")

	// Verify decisions for failed candidates
	var noViableHostsCount int
	for _, d := range result.Decisions {
		if d.FailureReason == ReasonNoViableHosts {
			noViableHostsCount++
		}
	}
	assert.Equal(t, 2, noViableHostsCount, "Should have two decisions with no_viable_hosts reason")
}

func TestHighPriorityConstrainedToSmallHostLowPriorityToLargeHost(t *testing.T) {
	smallHost := newTestHost("00000000-0000-0000-0000-000000000001", 1024) // 1 GB
	largeHost := newTestHost("00000000-0000-0000-0000-000000000002", 2048) // 2 GB

	setup := testSetup{
		hosts: []testHost{smallHost, largeHost},
		candidates: []testCandidate{
			// 3 high priority servers can only go on the small host
			newTestCandidate("high-1", 100, 1024).
				withHostPreference(smallHost.id, 100),
			newTestCandidate("high-2", 90, 1024).
				withHostPreference(smallHost.id, 100),
			newTestCandidate("high-3", 80, 1024).
				withHostPreference(smallHost.id, 100),
			// 1 low priority server can go on the large host
			newTestCandidate("low-1", 10, 1024).
				withHostPreference(largeHost.id, 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	// Should allocate 2 servers: 1 high priority on small host, 1 low priority on large host
	require.Len(t, allocations, 2)

	// Verify high priority server got the small host
	highAlloc := findAllocationByName(allocations, "high-1")
	require.NotNil(t, highAlloc, "Highest priority server should be allocated")
	assert.Equal(t, smallHost.id, getHostIDString(highAlloc.Serverhost.ID))

	// Verify low priority server got the large host
	lowAlloc := findAllocationByName(allocations, "low-1")
	require.NotNil(t, lowAlloc, "Low priority server should be allocated")
	assert.Equal(t, largeHost.id, getHostIDString(lowAlloc.Serverhost.ID))

	// Verify result counts
	assert.Equal(t, 4, result.TotalCandidates)
	assert.Equal(t, 2, result.AllocatedCount)
	assert.Equal(t, 2, result.FailedCount, "Two high priority servers should fail due to capacity")
}

func TestConcurrentStartLimitWithNonOverlappingPreferences(t *testing.T) {
	host1 := newTestHost("00000000-0000-0000-0000-000000000001", 2048) // 2 GB total
	host2 := newTestHost("00000000-0000-0000-0000-000000000002", 2048) // 2 GB total

	setup := testSetup{
		hosts: []testHost{host1, host2},
		servers: []testServer{
			// Both hosts have 1 server already starting (using 1 GB each)
			newTestServer2(host1.id, 1024, util.ServerStateStarting),
			newTestServer2(host2.id, 1024, util.ServerStateStarting),
		},
		candidates: []testCandidate{
			// Priority 3 and 2 can only go on Host 2
			newTestCandidate("prio-3", 3, 1024).
				withHostPreference(host2.id, 100),
			newTestCandidate("prio-2", 2, 1024).
				withHostPreference(host2.id, 100),
			// Priority 1 can only go on Host 1
			newTestCandidate("prio-1", 1, 1024).
				withHostPreference(host1.id, 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	// Each host has 1 start slot remaining (max 2, 1 already starting)
	// Host 2: prio-3 should get the slot (higher priority than prio-2)
	// Host 1: prio-1 should get the slot
	require.Len(t, allocations, 2, "Should allocate 2 servers (one per host)")

	// Verify prio-3 got Host 2
	prio3Alloc := findAllocationByName(allocations, "prio-3")
	require.NotNil(t, prio3Alloc, "Priority 3 server should be allocated")
	assert.Equal(t, host2.id, getHostIDString(prio3Alloc.Serverhost.ID))

	// Verify prio-1 got Host 1
	prio1Alloc := findAllocationByName(allocations, "prio-1")
	require.NotNil(t, prio1Alloc, "Priority 1 server should be allocated")
	assert.Equal(t, host1.id, getHostIDString(prio1Alloc.Serverhost.ID))

	// Verify result counts
	assert.Equal(t, 3, result.TotalCandidates)
	assert.Equal(t, 2, result.AllocatedCount)
	assert.Equal(t, 1, result.FailedCount, "Priority 2 should fail due to concurrent start limit on Host 2")
}

func TestFailureReasonDistinguishesConcurrentStartFromCapacity(t *testing.T) {
	host := newTestHost("00000000-0000-0000-0000-000000000001", 4096) // 4 GB - plenty of memory

	setup := testSetup{
		hosts: []testHost{host},
		servers: []testServer{
			// 2 servers already starting - fills the concurrent start slots
			newTestServer2(host.id, 1024, util.ServerStateStarting),
			newTestServer2(host.id, 1024, util.ServerStateStarting),
		},
		candidates: []testCandidate{
			// This candidate has memory available but no start slots
			newTestCandidate("blocked-by-start-limit", 100, 1024).
				withHostPreference(host.id, 100),
		},
	}

	allocator := setup.createAllocator()
	allocations, result := allocator.AllocateServers(setup.createCandidatesWithNames())

	// Should fail to allocate - no start slots available
	assert.Empty(t, allocations)
	assert.Equal(t, 1, result.FailedCount)

	// The reason should be concurrent_start_limit, not no_capacity
	require.Len(t, result.Decisions, 1)
	assert.Equal(t, ReasonConcurrentStartLimit, result.Decisions[0].FailureReason,
		"Should report concurrent_start_limit when host has memory but no start slots")
}
