package server

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"errors"
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errUnexpectedConfigQuery = errors.New("unexpected config query")

type configConversionTestExecutor struct{}

func (configConversionTestExecutor) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errUnexpectedConfigQuery
}

func (configConversionTestExecutor) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errUnexpectedConfigQuery
}

func (configConversionTestExecutor) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return configConversionTestRow{}
}

type configConversionTestRow struct{}

func (configConversionTestRow) Scan(...interface{}) error {
	return errUnexpectedConfigQuery
}

func TestConvertStateStringToProto(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected pb.ServerState
	}{
		{name: "queued", input: util.ServerStateQueued, expected: pb.ServerState_SERVER_STATE_PREPARING},
		{name: "preparing", input: util.ServerStatePreparing, expected: pb.ServerState_SERVER_STATE_PREPARING},
		{name: "starting", input: util.ServerStateStarting, expected: pb.ServerState_SERVER_STATE_STARTING},
		{name: "available", input: util.ServerStateAvailable, expected: pb.ServerState_SERVER_STATE_AVAILABLE},
		{name: "ingame", input: util.ServerStateIngame, expected: pb.ServerState_SERVER_STATE_INGAME},
		{name: "stopping", input: util.ServerStateStopping, expected: pb.ServerState_SERVER_STATE_STOPPING},
		{name: "cleanup", input: util.ServerStateCleanup, expected: pb.ServerState_SERVER_STATE_STOPPING},
		{name: "stopped", input: util.ServerStateStopped, expected: pb.ServerState_SERVER_STATE_UNSPECIFIED},
		{name: "unknown", input: "UNKNOWN", expected: pb.ServerState_SERVER_STATE_UNSPECIFIED},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, ConvertStateStringToProto(tt.input))
		})
	}
}

func TestBytesToMB(t *testing.T) {
	assert.Zero(t, bytesToMB(-1))
	assert.Zero(t, bytesToMB(0))
	assert.InDelta(t, 1.0, bytesToMB(1024*1024), 0.0001)
	assert.InDelta(t, 2.5, bytesToMB(2621440), 0.0001)
}

func TestResolveServerGroupBaseConfigValues_UsesServerValues(t *testing.T) {
	server := &db.Server{
		MinMemory:  1536,
		MaxMemory:  3072,
		MaxPlayers: 90,
		Properties: []byte(`{"motd":"server"}`),
	}
	serverGroup := &db.ServerGroup{
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 32,
		Properties: []byte(`{"motd":"group"}`),
	}

	minMemory, maxMemory, maxPlayers, properties := resolveServerGroupBaseConfigValues(server, serverGroup)
	assert.Equal(t, int32(1536), minMemory)
	assert.Equal(t, int32(3072), maxMemory)
	assert.Equal(t, int32(90), maxPlayers)
	assert.Equal(t, map[string]string{"motd": "server"}, properties)
}

func TestResolveServerGroupBaseConfigValues_FallsBackToGroupValues(t *testing.T) {
	serverGroup := &db.ServerGroup{
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 32,
		Properties: []byte(`{"motd":"group"}`),
	}

	minMemory, maxMemory, maxPlayers, properties := resolveServerGroupBaseConfigValues(nil, serverGroup)
	assert.Equal(t, int32(512), minMemory)
	assert.Equal(t, int32(1024), maxMemory)
	assert.Equal(t, int32(32), maxPlayers)
	assert.Equal(t, map[string]string{"motd": "group"}, properties)
}

func TestResolvePersistentServerBaseConfigValues_UsesServerValues(t *testing.T) {
	server := &db.Server{
		MinMemory:  2048,
		MaxMemory:  4096,
		MaxPlayers: 120,
		Properties: []byte(`{"motd":"server"}`),
	}
	persistentServer := &db.PersistentServer{
		MinMemory:  1024,
		MaxMemory:  2048,
		MaxPlayers: 64,
		Properties: []byte(`{"motd":"persistent"}`),
	}

	minMemory, maxMemory, maxPlayers, properties := resolvePersistentServerBaseConfigValues(server, persistentServer)
	assert.Equal(t, int32(2048), minMemory)
	assert.Equal(t, int32(4096), maxMemory)
	assert.Equal(t, int32(120), maxPlayers)
	assert.Equal(t, map[string]string{"motd": "server"}, properties)
}

func TestResolvePersistentServerBaseConfigValues_FallsBackToPersistentValues(t *testing.T) {
	persistentServer := &db.PersistentServer{
		MinMemory:  1024,
		MaxMemory:  2048,
		MaxPlayers: 64,
		Properties: []byte(`{"motd":"persistent"}`),
	}

	minMemory, maxMemory, maxPlayers, properties := resolvePersistentServerBaseConfigValues(nil, persistentServer)
	assert.Equal(t, int32(1024), minMemory)
	assert.Equal(t, int32(2048), maxMemory)
	assert.Equal(t, int32(64), maxPlayers)
	assert.Equal(t, map[string]string{"motd": "persistent"}, properties)
}

func TestFetchAndConvertServerGroupConfigRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		configure  func(*db.ServerGroup)
		wantConfig string
	}{
		{
			name: "workflows",
			configure: func(group *db.ServerGroup) {
				group.WorkflowsConfig = []byte(`{`)
			},
			wantConfig: "workflows config",
		},
		{
			name: "deployment",
			configure: func(group *db.ServerGroup) {
				group.DeploymentConfig = []byte(`{`)
			},
			wantConfig: "deployment config",
		},
		{
			name: "scaling",
			configure: func(group *db.ServerGroup) {
				group.ScalingConfig = []byte(`{`)
			},
			wantConfig: "scaling config",
		},
	}

	networkScope, err := networkscope.NewFactory(configConversionTestExecutor{}, nil).ForNetwork(pgxUUID(1).String())
	require.NoError(t, err)
	scope := networkScope.Queries()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group := &db.ServerGroup{}
			tt.configure(group)

			config, err := FetchAndConvertServerGroupConfig(t.Context(), scope, nil, group)

			require.ErrorContains(t, err, tt.wantConfig)
			assert.Nil(t, config)
		})
	}
}

func TestFetchAndConvertPersistentServerConfigRejectsInvalidWorkflowsJSON(t *testing.T) {
	t.Parallel()

	networkScope, err := networkscope.NewFactory(configConversionTestExecutor{}, nil).ForNetwork(pgxUUID(1).String())
	require.NoError(t, err)
	scope := networkScope.Queries()
	persistentServer := &db.PersistentServer{
		WorkflowsConfig: []byte(`{`),
	}

	config, err := FetchAndConvertPersistentServerConfig(t.Context(), scope, nil, persistentServer)

	require.ErrorContains(t, err, "workflows config")
	assert.Nil(t, config)
}

func TestConvertValidServerGroupJSONConfigs(t *testing.T) {
	t.Parallel()

	workflows, err := convertWorkflowsConfig(
		[]byte(`{"when":{"start":["prepare"],"stop":["archive"]},"manual":["backup"]}`),
		"server group workflows config",
	)
	require.NoError(t, err)
	require.NotNil(t, workflows)
	assert.Equal(t, []string{"prepare"}, workflows.When.Start)
	assert.Equal(t, []string{"archive"}, workflows.When.Stop)
	assert.Equal(t, []string{"backup"}, workflows.Manual)

	deployment, err := convertDeploymentConfig(
		[]byte(`{"strategy":"whitelist","hosts":[{"name":"primary","priority":7}]}`),
	)
	require.NoError(t, err)
	require.NotNil(t, deployment)
	assert.Equal(t, pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST, deployment.Strategy)
	require.Len(t, deployment.Hosts, 1)
	assert.Equal(t, "primary", deployment.Hosts[0].Name)
	assert.Equal(t, int32(7), deployment.Hosts[0].Priority)

	scaling, err := convertScalingConfig([]byte(
		`{"min_servers":1,"max_servers":4,"scaling_mode":"SLOTS","available_slots":12,` +
			`"player_threshold":0.75,"scale_down":{"idle_time":"5m","ignore_players":true}}`,
	))
	require.NoError(t, err)
	require.NotNil(t, scaling)
	assert.Equal(t, int32(1), scaling.MinServers)
	assert.Equal(t, int32(4), scaling.MaxServers)
	assert.Equal(t, pb.ScalingMode_SCALING_MODE_SLOTS, scaling.ScalingMode)
	assert.Equal(t, int32(12), scaling.AvailableSlots)
	assert.InDelta(t, 0.75, scaling.PlayerThreshold, 0.000001)
	assert.Equal(t, "5m", scaling.ScaleDown.IdleTime)
	assert.True(t, scaling.ScaleDown.IgnorePlayers)
}

func TestSelectSourceConfigPreservesPrecedenceAndValidity(t *testing.T) {
	t.Parallel()

	blueprintID := pgxUUID(2)
	image := pgtype.Text{String: "example/image:latest", Valid: true}

	blueprint := selectSourceConfig(util.SourceTypeBlueprint, blueprintID, image)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_BLUEPRINT, blueprint.sourceType)
	assert.Equal(t, blueprintID, blueprint.blueprintID)
	assert.Empty(t, blueprint.image)

	imageSource := selectSourceConfig(util.SourceTypeImage, blueprintID, image)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_IMAGE, imageSource.sourceType)
	assert.Equal(t, image.String, imageSource.image)
	assert.False(t, imageSource.blueprintID.Valid)

	invalidBlueprint := selectSourceConfig(util.SourceTypeBlueprint, pgtype.UUID{}, image)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_UNSPECIFIED, invalidBlueprint.sourceType)
	assert.Empty(t, invalidBlueprint.image)
}

func TestEmptyJSONConfigsPreserveProtocolDefaults(t *testing.T) {
	t.Parallel()

	workflows, err := convertWorkflowsConfig(nil, "workflows config")
	require.NoError(t, err)
	assert.Nil(t, workflows)

	deployment, err := convertDeploymentConfig(nil)
	require.NoError(t, err)
	require.NotNil(t, deployment)
	assert.Equal(t, pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED, deployment.Strategy)
	assert.Empty(t, deployment.Hosts)

	scaling, err := convertScalingConfig(nil)
	require.NoError(t, err)
	require.NotNil(t, scaling)
	assert.Equal(t, pb.ScalingMode_SCALING_MODE_UNSPECIFIED, scaling.ScalingMode)
	assert.NotNil(t, scaling.ScaleDown)
}

func pgxUUID(value byte) pgtype.UUID {
	var bytes [16]byte
	bytes[15] = value
	return pgtype.UUID{Bytes: bytes, Valid: true}
}
