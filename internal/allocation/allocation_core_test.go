package allocation

import (
	"math"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerAllocatorHostEligibility(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		buildHost func() db.Serverhost
		want      bool
	}{
		{
			name: "fresh",
			buildHost: func() db.Serverhost {
				return db.Serverhost{LastKeepAlive: newTestTimestamp(time.Now())}
			},
			want: true,
		},
		{
			name: "deactivated",
			buildHost: func() db.Serverhost {
				return db.Serverhost{
					LastKeepAlive: newTestTimestamp(time.Now()),
					DeactivatedAt: newTestTimestamp(time.Now().Add(-time.Hour)),
				}
			},
			want: false,
		},
		{
			name: "missing keepalive",
			buildHost: func() db.Serverhost {
				return db.Serverhost{LastKeepAlive: pgtype.Timestamptz{}}
			},
			want: false,
		},
		{
			name: "stale keepalive",
			buildHost: func() db.Serverhost {
				return db.Serverhost{LastKeepAlive: newTestTimestamp(time.Now().Add(-2 * HostKeepAliveThreshold))}
			},
			want: false,
		},
	}

	allocator := &ServerAllocator{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, allocator.isHostActive(tt.buildHost()))
		})
	}
}

func TestCalculateCurrentUsageSaturatesAggregateServerMemory(t *testing.T) {
	t.Parallel()

	hostID := "00000000-0000-0000-0000-000000000001"
	setup := testSetup{
		hosts: []testHost{newTestHost(hostID, math.MaxInt32)},
		servers: []testServer{
			newTestServer2(hostID, int64(math.MaxInt32)+1024, util.ServerStateQueued),
			newTestServer2(hostID, int64(math.MaxInt32)+2048, util.ServerStateAvailable),
		},
	}
	allocator := setup.createAllocator()
	capacity := &HostCapacity{HostID: hostID}

	allocator.calculateCurrentUsage(capacity)

	assert.Equal(t, int32(math.MaxInt32), capacity.UsedMemory)
	assert.Equal(t, 1, capacity.StartingServers, "queued servers consume a concurrent-start slot")
}

func TestAllocateServersRejectsCandidateWhenMultipleExistingServersSaturateCapacity(t *testing.T) {
	t.Parallel()

	hostID := "00000000-0000-0000-0000-000000000001"
	allocator := testSetup{
		hosts: []testHost{newTestHost(hostID, math.MaxInt32)},
		servers: []testServer{
			newTestServer2(hostID, int64(math.MaxInt32)+1024, util.ServerStateAvailable),
			newTestServer2(hostID, int64(math.MaxInt32)+2048, util.ServerStateAvailable),
		},
	}.createAllocator()
	candidate := &ServerStartCandidate{
		MaxMemory:       1,
		HostPreferences: []HostPreference{{HostID: hostID}},
	}

	allocations, result := allocator.AllocateServers([]*ServerStartCandidate{candidate})

	assert.Empty(t, allocations)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, int32(math.MaxInt32), result.Hosts[0].UsedMemory)
	assert.Zero(t, result.AvailableHostMemory)
	require.Len(t, result.Decisions, 1)
	assert.Equal(t, ReasonNoCapacity, result.Decisions[0].FailureReason)
}

func TestCapacityOverflowCannotFitOrDistortFailureReason(t *testing.T) {
	t.Parallel()

	const hostID = "host-1"
	candidate := &ServerStartCandidate{
		MaxMemory:       1,
		HostPreferences: []HostPreference{{HostID: hostID}},
	}
	capacity := &HostCapacity{
		HostID:             hostID,
		MaxMemory:          math.MaxInt32,
		UsedMemory:         math.MaxInt32,
		MaxConcurrentStart: MaxConcurrentStartsPerHost,
	}
	state := &State{capacities: map[string]*HostCapacity{hostID: capacity}}
	allocator := &ServerAllocator{}

	assert.False(t, allocator.canFit(candidate, hostID, state))

	capacity.StartingServers = MaxConcurrentStartsPerHost
	assert.Equal(t, ReasonNoCapacity, allocator.determineFailureReason(candidate, state))
}

func TestSortByConstraintsAndPriorityHandlesConstraintClasses(t *testing.T) {
	t.Parallel()

	zero := &ServerStartCandidate{Priority: 100}
	one := &ServerStartCandidate{Priority: 1}
	two := &ServerStartCandidate{Priority: 50}
	lowMany := &ServerStartCandidate{Priority: 10}
	highMany := &ServerStartCandidate{Priority: 20}

	tests := []struct {
		name        string
		constraints []CandidateConstraint
		want        []*ServerStartCandidate
	}{
		{
			name: "zero valid hosts sort after viable candidates",
			constraints: []CandidateConstraint{
				{Candidate: zero, ValidHostCount: 0},
				{Candidate: two, ValidHostCount: 2},
			},
			want: []*ServerStartCandidate{two, zero},
		},
		{
			name: "single-host candidate sorts before multi-host candidate",
			constraints: []CandidateConstraint{
				{Candidate: one, ValidHostCount: 1},
				{Candidate: two, ValidHostCount: 2},
			},
			want: []*ServerStartCandidate{one, two},
		},
		{
			name: "priority dominates among broadly placeable candidates",
			constraints: []CandidateConstraint{
				{Candidate: lowMany, ValidHostCount: 3, ConstraintScore: 1},
				{Candidate: highMany, ValidHostCount: 4, ConstraintScore: 1},
			},
			want: []*ServerStartCandidate{highMany, lowMany},
		},
	}

	allocator := &ServerAllocator{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, allocator.sortByConstraintsAndPriority(tt.constraints))
		})
	}
}

func TestUnknownHostIsRejectedAsHavingNoCapacity(t *testing.T) {
	t.Parallel()

	candidate := &ServerStartCandidate{
		MaxMemory:       128,
		HostPreferences: []HostPreference{{HostID: "missing-host"}},
	}
	state := &State{capacities: map[string]*HostCapacity{}}
	allocator := &ServerAllocator{}

	assert.False(t, allocator.canFit(candidate, "missing-host", state))
	assert.Equal(t, ReasonNoCapacity, allocator.determineFailureReason(candidate, state))
}

func TestAllocationDecisionsIncludeCandidateAndHostMetadata(t *testing.T) {
	t.Parallel()

	allocator, hostID := newDecisionTestAllocator()
	group := &db.ServerGroup{ID: generateTestUUID("00000000-0000-0000-0000-000000000010"), Name: "Lobby"}
	persistent := &db.PersistentServer{ID: generateTestUUID("00000000-0000-0000-0000-000000000020")}
	tests := []struct {
		name          string
		candidate     *ServerStartCandidate
		failureReason Reason
		wantMetadata  Decision
	}{
		{
			name: "group",
			candidate: &ServerStartCandidate{
				Group:           group,
				MaxMemory:       512,
				Priority:        7,
				HostPreferences: []HostPreference{{HostID: hostID, Priority: 10}},
			},
			failureReason: ReasonNoCapacity,
			wantMetadata: Decision{
				ServerGroupID:   group.ID.String(),
				ServerGroupName: "Lobby",
				MaxMemory:       512,
				Priority:        7,
				HostPreferences: []HostPreferenceInfo{{HostID: hostID, HostName: "Host One", Priority: 10}},
			},
		},
		{
			name: "persistent server",
			candidate: &ServerStartCandidate{
				IsPersistent:     true,
				PersistentServer: persistent,
				MaxMemory:        256,
				Priority:         3,
				HostPreferences:  []HostPreference{{HostID: hostID, Priority: 5}},
			},
			failureReason: ReasonNoViableHosts,
			wantMetadata: Decision{
				PersistentServerID: persistent.ID.String(),
				IsPersistent:       true,
				MaxMemory:          256,
				Priority:           3,
				HostPreferences:    []HostPreferenceInfo{{HostID: hostID, HostName: "Host One", Priority: 5}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wantFailure := tt.wantMetadata
			wantFailure.FailureReason = tt.failureReason
			assert.Equal(t, wantFailure, allocator.createFailedDecision(tt.candidate, tt.failureReason))

			wantSuccess := tt.wantMetadata
			wantSuccess.Success = true
			wantSuccess.AssignedHostID = hostID
			wantSuccess.AssignedHostName = "Host One"
			assert.Equal(t, wantSuccess, allocator.createSuccessDecision(tt.candidate, hostID))
		})
	}
}

func newDecisionTestAllocator() (*ServerAllocator, string) {
	hostID := "00000000-0000-0000-0000-000000000001"
	host := newTestHost(hostID, 1024).toServerhost()
	host.HostName = "Host One"
	networkInfo := util.NewNetworkInfo(
		newTestMcNetwork("test-network"), nil, nil, []db.Serverhost{host},
		nil, nil, nil, nil, nil,
		nil,
	)
	return NewServerAllocator(networkInfo), hostID
}
