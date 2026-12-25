package reconciliation

import (
	"context"
	"errors"
	"testing"

	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestExecutorAllocateServersReportsEveryUnallocatedCandidate(t *testing.T) {
	firstGroup := db.ServerGroup{ID: testPGUUID(3), Name: "first"}
	secondGroup := db.ServerGroup{ID: testPGUUID(4), Name: "second"}
	candidates := []allocation.ServerStartCandidate{
		{Priority: 20, Group: &firstGroup, MaxMemory: 512},
		{Priority: 10, Group: &secondGroup, MaxMemory: 1024},
	}

	allocations, result := (&Executor{}).allocateServers(
		newStartRequestNetworkInfo(nil, nil, nil, nil),
		candidates,
	)

	assert.Empty(t, allocations)
	require.NotNil(t, result)
	assert.Equal(t, 2, result.TotalCandidates)
	assert.Equal(t, 0, result.AllocatedCount)
	assert.Equal(t, 2, result.FailedCount)
	require.Len(t, result.Decisions, 2)
	assert.Equal(t, firstGroup.ID.String(), result.Decisions[0].ServerGroupID)
	assert.Equal(t, allocation.ReasonNoActiveHosts, result.Decisions[0].FailureReason)
	assert.Equal(t, secondGroup.ID.String(), result.Decisions[1].ServerGroupID)
	assert.Equal(t, allocation.ReasonNoActiveHosts, result.Decisions[1].FailureReason)
}

func TestExecutorRegisterServersPreservesPartialResultsAndError(t *testing.T) {
	group := db.ServerGroup{
		ID:          testPGUUID(10),
		McNetworkID: testPGUUID(11),
		Name:        "lobby",
		MinMemory:   512,
		MaxMemory:   1024,
		MaxPlayers:  20,
	}
	host := db.Serverhost{ID: testPGUUID(12)}
	existing := &db.Server{
		ID:            testPGUUID(13),
		ServerGroupID: group.ID,
		NumericalID:   1,
	}
	firstCandidate := allocation.ServerStartCandidate{Group: &group}
	secondCandidate := allocation.ServerStartCandidate{Group: &group}
	createErr := errors.New("database unavailable")
	registration := &recordingServerRegistration{
		failOnCall: 2,
		err:        createErr,
	}
	executor := &Executor{
		database: DatabaseDependencies{ServerRegistration: registration},
	}
	ctx := context.WithValue(context.Background(), registrationContextKey{}, "registration-sentinel")
	info := newStartRequestNetworkInfo(
		[]util.ServerWithMetrics{{Server: existing}},
		[]db.ServerGroup{group},
		[]db.Serverhost{host},
		nil,
	)

	servers, err := executor.registerServers(ctx, info, []allocation.ServerAllocation{
		{Candidate: &firstCandidate, Serverhost: &host},
		{Candidate: &secondCandidate, Serverhost: &host},
	})

	require.ErrorIs(t, err, createErr)
	assert.Contains(t, err.Error(), "failed to register server for allocation")
	require.Len(t, servers, 1)
	assert.Equal(t, int32(2), servers[0].NumericalID)
	require.Len(t, registration.params, 2)
	assert.Equal(t, int32(2), registration.params[0].NumericalID)
	assert.Equal(t, int32(3), registration.params[1].NumericalID)
	assert.Equal(t, util.ServerStateQueued, registration.params[0].State)
	assert.Equal(t, host.ID, registration.params[0].ServerhostID)
	require.Len(t, registration.contexts, 2)
	for _, receivedCtx := range registration.contexts {
		assert.Equal(t, "registration-sentinel", receivedCtx.Value(registrationContextKey{}))
	}
}

func TestCreateStartRequestsContinuesAfterSkipsAndErrorsInInputOrder(t *testing.T) {
	fixture := newStartRequestFixture()
	executor := &Executor{}
	validPersistent := fixture.persistentServerInstance(30, fixture.validPersistent.ID, fixture.host.ID)
	missingHost := fixture.groupServer(31, fixture.validGroup.ID, testPGUUID(99))
	missingGroup := fixture.groupServer(32, testPGUUID(98), fixture.host.ID)
	missingPersistent := fixture.persistentServerInstance(33, testPGUUID(97), fixture.host.ID)
	invalidConfig := fixture.groupServer(34, fixture.invalidDeploymentGroup.ID, fixture.host.ID)
	missingBlueprint := fixture.persistentServerInstance(
		35,
		fixture.missingBlueprintPersistent.ID,
		fixture.host.ID,
	)
	validGroup := fixture.groupServer(36, fixture.validGroup.ID, fixture.host.ID)

	requests, stats, infos := executor.createStartRequests(
		fixture.info(),
		[]*db.Server{
			validPersistent,
			missingHost,
			missingGroup,
			missingPersistent,
			invalidConfig,
			missingBlueprint,
			validGroup,
		},
		map[string]bool{validGroup.ID.String(): true},
	)

	require.Len(t, requests, 2)
	assert.Equal(t, validPersistent.ID.String(), requests[0].Request.GetServerId())
	assert.Equal(t, validGroup.ID.String(), requests[1].Request.GetServerId())
	assert.Equal(t, startRequestStats{
		startRequestErrors:      2,
		missingHost:             1,
		missingPersistentServer: 1,
		missingGroup:            1,
	}, stats)
	assert.Equal(t, []StartRequestInfo{
		{
			ServerID:             validPersistent.ID.String(),
			PersistentServerName: fixture.validPersistent.Name,
			NumericalID:          validPersistent.NumericalID,
		},
		{
			ServerID:           validGroup.ID.String(),
			GroupName:          fixture.validGroup.Name,
			NumericalID:        validGroup.NumericalID,
			RegisteredThisTick: true,
		},
	}, infos)
}

func TestBuildRegisteredServerInfosNamesKnownSourcesOnly(t *testing.T) {
	fixture := newStartRequestFixture()
	executor := &Executor{}
	groupServer := fixture.groupServer(40, fixture.validGroup.ID, fixture.host.ID)
	persistentServer := fixture.persistentServerInstance(41, fixture.validPersistent.ID, fixture.host.ID)
	unknownGroup := fixture.groupServer(42, testPGUUID(98), fixture.host.ID)
	unknownPersistent := fixture.persistentServerInstance(43, testPGUUID(97), fixture.host.ID)
	servers := []*db.Server{persistentServer, groupServer, unknownPersistent, unknownGroup}

	infos := executor.buildRegisteredServerInfos(fixture.info(), servers)

	assert.Equal(t, []RegisteredServerInfo{
		{
			ServerID:             persistentServer.ID.String(),
			PersistentServerName: fixture.validPersistent.Name,
			NumericalID:          persistentServer.NumericalID,
		},
		{
			ServerID:    groupServer.ID.String(),
			GroupName:   fixture.validGroup.Name,
			NumericalID: groupServer.NumericalID,
		},
		{ServerID: unknownPersistent.ID.String(), NumericalID: unknownPersistent.NumericalID},
		{ServerID: unknownGroup.ID.String(), NumericalID: unknownGroup.NumericalID},
	}, infos)
}

func TestIsNoopReconciliationRequiresNoObservableWorkOrSkip(t *testing.T) {
	actionableGroup := planner.GroupDecision{
		ScaleUp: &planner.ScaleUpDecision{ServersToStart: 1},
	}
	rollingRestartMetadataOnly := planner.GroupDecision{
		RollingRestart: &planner.RollingRestartInfo{},
	}
	persistentDecision := planner.PersistentDecision{Action: "start"}
	candidate := allocation.ServerStartCandidate{}

	tests := []struct {
		name            string
		plan            *planner.ReconcilePlan
		deletedCount    int
		registeredCount int
		requestCount    int
		stats           startRequestStats
		want            bool
	}{
		{name: "empty plan", plan: &planner.ReconcilePlan{}, want: true},
		{
			name: "rolling restart metadata without action",
			plan: &planner.ReconcilePlan{GroupDecisions: []planner.GroupDecision{
				rollingRestartMetadataOnly,
			}},
			want: true,
		},
		{name: "deleted server", plan: &planner.ReconcilePlan{}, deletedCount: 1},
		{
			name: "server to start",
			plan: &planner.ReconcilePlan{ServersToStart: []allocation.ServerStartCandidate{candidate}},
		},
		{
			name: "server to stop",
			plan: &planner.ReconcilePlan{ServersToStop: []string{"server-id"}},
		},
		{
			name: "actionable group decision",
			plan: &planner.ReconcilePlan{GroupDecisions: []planner.GroupDecision{actionableGroup}},
		},
		{
			name: "persistent decision",
			plan: &planner.ReconcilePlan{PersistentDecisions: []planner.PersistentDecision{
				persistentDecision,
			}},
		},
		{name: "registered server", plan: &planner.ReconcilePlan{}, registeredCount: 1},
		{name: "start request", plan: &planner.ReconcilePlan{}, requestCount: 1},
		{
			name:  "start request error",
			plan:  &planner.ReconcilePlan{},
			stats: startRequestStats{startRequestErrors: 1},
		},
		{
			name:  "missing host",
			plan:  &planner.ReconcilePlan{},
			stats: startRequestStats{missingHost: 1},
		},
		{
			name:  "missing group",
			plan:  &planner.ReconcilePlan{},
			stats: startRequestStats{missingGroup: 1},
		},
		{
			name:  "missing persistent server",
			plan:  &planner.ReconcilePlan{},
			stats: startRequestStats{missingPersistentServer: 1},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, isNoopReconciliation(
				test.deletedCount,
				test.plan,
				test.registeredCount,
				test.requestCount,
				test.stats,
			))
		})
	}
}

func TestFilterGroupDecisionsWithActionPreservesActionOrder(t *testing.T) {
	scaleUp := planner.GroupDecision{
		GroupID: "scale-up",
		ScaleUp: &planner.ScaleUpDecision{ServersToStart: 1},
	}
	empty := planner.GroupDecision{GroupID: "empty"}
	rollingOnly := planner.GroupDecision{
		GroupID:        "rolling-only",
		RollingRestart: &planner.RollingRestartInfo{},
	}
	scaleDown := planner.GroupDecision{
		GroupID:   "scale-down",
		ScaleDown: &planner.ScaleDownDecision{ServerID: "server-id"},
	}
	input := []planner.GroupDecision{empty, scaleDown, rollingOnly, scaleUp}

	filtered := filterGroupDecisionsWithAction(input)

	assert.Equal(t, []planner.GroupDecision{scaleDown, scaleUp}, filtered)
	assert.Equal(t, []planner.GroupDecision{empty, scaleDown, rollingOnly, scaleUp}, input)
}

func TestReconciliationServerInfoLogArraysAreStableAndOmitEmptySources(t *testing.T) {
	registeredInput := RegisteredServerInfoArray{
		{ServerID: "server-b", GroupName: "lobby", NumericalID: 2},
		{ServerID: "server-a", PersistentServerName: "survival", NumericalID: -1},
		{ServerID: "server-a", NumericalID: -2},
	}
	startInput := StartRequestInfoArray{
		{ServerID: "server-b", GroupName: "lobby", NumericalID: 2, RegisteredThisTick: true},
		{ServerID: "server-a", PersistentServerName: "survival", NumericalID: -1, RegisteredThisTick: true},
		{ServerID: "server-a", NumericalID: 4},
		{ServerID: "server-a", NumericalID: 3},
	}
	encoder := zapcore.NewMapObjectEncoder()

	require.NoError(t, encoder.AddArray("registered", registeredInput))
	require.NoError(t, encoder.AddArray("starts", startInput))

	assert.Equal(t, []any{
		map[string]any{
			"server_id":    "server-a",
			"numerical_id": int32(-2),
		},
		map[string]any{
			"server_id":              "server-a",
			"persistent_server_name": "survival",
			"numerical_id":           int32(-1),
		},
		map[string]any{
			"server_id":    "server-b",
			"group_name":   "lobby",
			"numerical_id": int32(2),
		},
	}, encoder.Fields["registered"])
	assert.Equal(t, []any{
		map[string]any{
			"server_id":            "server-a",
			"numerical_id":         int32(3),
			"registered_this_tick": false,
		},
		map[string]any{
			"server_id":            "server-a",
			"numerical_id":         int32(4),
			"registered_this_tick": false,
		},
		map[string]any{
			"server_id":              "server-a",
			"persistent_server_name": "survival",
			"numerical_id":           int32(-1),
			"registered_this_tick":   true,
		},
		map[string]any{
			"server_id":            "server-b",
			"group_name":           "lobby",
			"numerical_id":         int32(2),
			"registered_this_tick": true,
		},
	}, encoder.Fields["starts"])
	assert.Equal(t, RegisteredServerInfoArray{
		{ServerID: "server-b", GroupName: "lobby", NumericalID: 2},
		{ServerID: "server-a", PersistentServerName: "survival", NumericalID: -1},
		{ServerID: "server-a", NumericalID: -2},
	}, registeredInput)
	assert.Equal(t, StartRequestInfoArray{
		{ServerID: "server-b", GroupName: "lobby", NumericalID: 2, RegisteredThisTick: true},
		{ServerID: "server-a", PersistentServerName: "survival", NumericalID: -1, RegisteredThisTick: true},
		{ServerID: "server-a", NumericalID: 4},
		{ServerID: "server-a", NumericalID: 3},
	}, startInput)
}

type recordingServerRegistration struct {
	contexts   []context.Context
	params     []db.CreateServerParams
	failOnCall int
	err        error
}

func (r *recordingServerRegistration) CreateServer(
	ctx context.Context,
	params db.CreateServerParams,
) (db.Server, error) {
	r.contexts = append(r.contexts, ctx)
	r.params = append(r.params, params)
	if len(r.params) == r.failOnCall {
		return db.Server{}, r.err
	}
	return db.Server{
		ID:                 testPGUUID(byte(60 + len(r.params))),
		McNetworkID:        params.McNetworkID,
		ServerGroupID:      params.ServerGroupID,
		PersistentServerID: params.PersistentServerID,
		ServerhostID:       params.ServerhostID,
		NumericalID:        params.NumericalID,
		MinMemory:          params.MinMemory,
		MaxMemory:          params.MaxMemory,
		MaxPlayers:         params.MaxPlayers,
		Properties:         params.Properties,
		State:              params.State,
	}, nil
}

type registrationContextKey struct{}

type startRequestFixture struct {
	network                    db.McNetwork
	host                       db.Serverhost
	validGroup                 db.ServerGroup
	invalidDeploymentGroup     db.ServerGroup
	validPersistent            db.PersistentServer
	missingBlueprintPersistent db.PersistentServer
}

func newStartRequestFixture() *startRequestFixture {
	network := db.McNetwork{ID: testPGUUID(70), Name: "network"}
	validGroup := validStartRequestGroup(testPGUUID(71), network.ID, "lobby")
	invalidDeploymentGroup := validStartRequestGroup(
		testPGUUID(72),
		network.ID,
		"invalid-deployment",
	)
	invalidDeploymentGroup.DeploymentConfig = []byte(`{"hosts":"invalid"}`)

	return &startRequestFixture{
		network:                network,
		host:                   db.Serverhost{ID: testPGUUID(75), HostName: "edge"},
		validGroup:             validGroup,
		invalidDeploymentGroup: invalidDeploymentGroup,
		validPersistent: db.PersistentServer{
			ID:          testPGUUID(76),
			McNetworkID: network.ID,
			Name:        "survival",
			Type:        "SERVER",
			SourceType:  util.SourceTypeImage,
			Image:       pgtype.Text{String: "ghcr.io/simplecloud/server:latest", Valid: true},
			Active:      true,
		},
		missingBlueprintPersistent: db.PersistentServer{
			ID:          testPGUUID(77),
			McNetworkID: network.ID,
			Name:        "missing-blueprint",
			Type:        "SERVER",
			SourceType:  util.SourceTypeBlueprint,
			BlueprintID: testPGUUID(78),
			Active:      true,
		},
	}
}

func (f *startRequestFixture) info() *util.NetworkInfo {
	return newStartRequestNetworkInfo(
		nil,
		[]db.ServerGroup{
			f.validGroup,
			f.invalidDeploymentGroup,
		},
		[]db.Serverhost{f.host},
		[]db.PersistentServer{f.validPersistent, f.missingBlueprintPersistent},
	)
}

func (f *startRequestFixture) groupServer(
	id byte,
	groupID pgtype.UUID,
	hostID pgtype.UUID,
) *db.Server {
	return &db.Server{
		ID:            testPGUUID(id),
		McNetworkID:   f.network.ID,
		ServerGroupID: groupID,
		ServerhostID:  hostID,
		NumericalID:   int32(id),
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    20,
	}
}

func (f *startRequestFixture) persistentServerInstance(
	id byte,
	persistentID pgtype.UUID,
	hostID pgtype.UUID,
) *db.Server {
	return &db.Server{
		ID:                 testPGUUID(id),
		McNetworkID:        f.network.ID,
		PersistentServerID: persistentID,
		ServerhostID:       hostID,
		NumericalID:        -1,
		MinMemory:          1024,
		MaxMemory:          2048,
		MaxPlayers:         40,
	}
}

func validStartRequestGroup(
	id pgtype.UUID,
	networkID pgtype.UUID,
	name string,
) db.ServerGroup {
	return db.ServerGroup{
		ID:               id,
		McNetworkID:      networkID,
		Name:             name,
		Type:             "SERVER",
		DeploymentConfig: []byte(`{"strategy":"whitelist","hosts":[]}`),
		ScalingConfig:    []byte(`{"scaling_mode":"SERVERS","scale_down":{}}`),
		SourceType:       util.SourceTypeImage,
		Image:            pgtype.Text{String: "ghcr.io/simplecloud/group:latest", Valid: true},
		Active:           true,
	}
}

func newStartRequestNetworkInfo(
	servers []util.ServerWithMetrics,
	groups []db.ServerGroup,
	hosts []db.Serverhost,
	persistentServers []db.PersistentServer,
) *util.NetworkInfo {
	return util.NewNetworkInfo(
		db.McNetwork{ID: testPGUUID(70), Name: "network"},
		servers,
		groups,
		hosts,
		nil,
		persistentServers,
		nil,
		nil,
		nil,
		nil,
	)
}
