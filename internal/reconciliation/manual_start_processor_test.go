package reconciliation

import (
	"controller-v2/internal/db"
	"encoding/json"
	"testing"

	"controller-v2/internal/allocation"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoscalerCandidatesForGroup(t *testing.T) {
	groupA := db.ServerGroup{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}}
	groupB := db.ServerGroup{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}}

	candidates := []allocation.ServerStartCandidate{
		{Group: &groupA},
		{Group: &groupA},
		{Group: &groupB},
	}

	assert.Equal(t, 2, countAutoscalerCandidatesForGroup(candidates, &groupA))
	assert.Equal(t, 1, countAutoscalerCandidatesForGroup(candidates, &groupB))
}

func TestProcessManualStartGroup_CapsStoredMaxServers(t *testing.T) {
	group := db.ServerGroup{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Active: true}
	scalingConfig, err := json.Marshal(models.ScalingConfig{
		ScalingMode: models.ScalingModeServers,
		MaxServers:  models.MaxServerGroupServers * 2,
	})
	require.NoError(t, err)
	group.ScalingConfig = scalingConfig

	servers := make([]util.ServerWithMetrics, models.MaxServerGroupServers)
	for i := range servers {
		servers[i] = util.ServerWithMetrics{Server: &db.Server{ServerGroupID: group.ID, State: util.ServerStateAvailable}}
	}
	networkInfo := util.NewNetworkInfo(db.McNetwork{}, servers, []db.ServerGroup{group}, nil, nil, nil, nil, nil, nil, nil)

	entries, failures := processManualStartGroup(networkInfo, nil, group, []db.ManualServerStart{{ServerGroupID: group.ID}})

	assert.Empty(t, entries)
	require.Len(t, failures, 1)
	assert.Equal(t, "no capacity: group is at maximum servers", failures[0].Reason)
}

func TestProcessManualStartGroup_RejectsUnknownScalingMode(t *testing.T) {
	group := db.ServerGroup{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Active: true}
	scalingConfig, err := json.Marshal(models.ScalingConfig{
		ScalingMode: "LOAD",
		MaxServers:  3,
	})
	require.NoError(t, err)
	group.ScalingConfig = scalingConfig
	networkInfo := util.NewNetworkInfo(db.McNetwork{}, nil, []db.ServerGroup{group}, nil, nil, nil, nil, nil, nil, nil)

	entries, failures := processManualStartGroup(networkInfo, nil, group, []db.ManualServerStart{{ServerGroupID: group.ID}})

	assert.Empty(t, entries, "the reconciler skips a group with an unknown scaling mode, so manual starts must not start it either")
	require.Len(t, failures, 1)
	assert.Equal(t, "invalid scaling config", failures[0].Reason)
}

func newPlaceabilityTestGroup(t *testing.T, deploymentConfig string, maxMemory int32) db.ServerGroup {
	t.Helper()
	scalingConfig, err := json.Marshal(models.ScalingConfig{ScalingMode: models.ScalingModeServers, MaxServers: 3})
	require.NoError(t, err)
	return db.ServerGroup{
		ID:               pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
		Active:           true,
		ScalingConfig:    scalingConfig,
		DeploymentConfig: []byte(deploymentConfig),
		MaxMemory:        maxMemory,
	}
}

func TestProcessManualStartGroup_FailsWhenNoHostCouldEverTakeTheGroup(t *testing.T) {
	host := db.Serverhost{ID: pgtype.UUID{Bytes: [16]byte{7}, Valid: true}, HostName: "edge", MaximumMemory: 4096}
	for _, tc := range []struct {
		name             string
		deploymentConfig string
		maxMemory        int32
		reason           string
	}{
		{"no allowed host", `{"strategy":"whitelist","hosts":[{"name":"other","priority":1}]}`, 1024, "no server host is allowed for this group"},
		{"too much memory", `{"strategy":"blacklist","hosts":[]}`, 8192, "no allowed server host has enough memory for this group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := newPlaceabilityTestGroup(t, tc.deploymentConfig, tc.maxMemory)
			networkInfo := util.NewNetworkInfo(db.McNetwork{}, nil, []db.ServerGroup{group}, []db.Serverhost{host}, nil, nil, nil, nil, nil, nil)

			accepted, failures := processManualStartGroup(networkInfo, nil, group, []db.ManualServerStart{{ServerGroupID: group.ID}})

			assert.Empty(t, accepted)
			require.Len(t, failures, 1)
			assert.Equal(t, tc.reason, failures[0].Reason)
		})
	}
}

func TestProcessManualStartGroup_AcceptsStartsForAGroupAnInactiveHostCouldTake(t *testing.T) {
	// A host without a recent keep-alive is inactive, but it may come back.
	inactive := db.Serverhost{ID: pgtype.UUID{Bytes: [16]byte{7}, Valid: true}, HostName: "edge", MaximumMemory: 4096}
	group := newPlaceabilityTestGroup(t, `{"strategy":"blacklist","hosts":[]}`, 1024)
	networkInfo := util.NewNetworkInfo(db.McNetwork{}, nil, []db.ServerGroup{group}, []db.Serverhost{inactive}, nil, nil, nil, nil, nil, nil)

	accepted, failures := processManualStartGroup(networkInfo, nil, group, []db.ManualServerStart{{ServerGroupID: group.ID}})

	assert.Len(t, accepted, 1)
	assert.Empty(t, failures)
}
