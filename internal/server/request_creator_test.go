package server

import (
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestCreatorCreateStartRequestForPersistentServer(t *testing.T) {
	networkID := requestCreatorUUID(1)
	serverID := requestCreatorUUID(2)
	persistentID := requestCreatorUUID(3)
	hostID := requestCreatorUUID(4)
	directPluginID := requestCreatorUUID(5)
	collectionPluginID := requestCreatorUUID(6)
	otherPluginID := requestCreatorUUID(7)
	otherPersistentID := requestCreatorUUID(8)
	groupID := requestCreatorUUID(9)

	plugins := []db.Plugin{
		{
			ID:          directPluginID,
			Name:        "LuckPerms",
			SourceType:  "url",
			SourceValue: "https://plugins.example/luckperms.jar",
		},
		{
			ID:          collectionPluginID,
			Name:        "ViaVersion",
			SourceType:  "hangar",
			SourceValue: "ViaVersion",
		},
		{
			ID:          otherPluginID,
			Name:        "WrongTarget",
			SourceType:  "url",
			SourceValue: "https://plugins.example/wrong-target.jar",
		},
	}
	// Collection application is materialized as ordinary plugin assignments
	// before NetworkInfo is built, so the first row represents that resolved path.
	assignments := []db.PluginAssignment{
		{
			PluginID:           collectionPluginID,
			PersistentServerID: persistentID,
			Version:            pgtype.Text{},
			Required:           false,
		},
		{
			PluginID:           directPluginID,
			PersistentServerID: persistentID,
			Version:            pgtype.Text{String: "5.4.1", Valid: true},
			Required:           true,
		},
		{
			PluginID:           otherPluginID,
			PersistentServerID: otherPersistentID,
			Version:            pgtype.Text{String: "ignored", Valid: true},
			Required:           true,
		},
		{
			PluginID:      otherPluginID,
			ServerGroupID: groupID,
			Required:      true,
		},
	}
	creator := newRequestCreatorForTest(nil, plugins, assignments)

	server := &db.Server{
		ID:          serverID,
		McNetworkID: networkID,
		NumericalID: -1,
		MinMemory:   111,
		MaxMemory:   222,
		MaxPlayers:  3,
		Properties:  []byte(`{"difficulty":"hard","motd":"Welcome"}`),
	}
	persistent := &db.PersistentServer{
		ID:              persistentID,
		Name:            "survival",
		Type:            "PROXY",
		MinMemory:       1024,
		MaxMemory:       4096,
		MaxPlayers:      80,
		Priority:        17,
		Tags:            []string{"persistent", "public"},
		Properties:      []byte(`{"ignored":"definition properties"}`),
		ServerhostID:    hostID,
		WorkflowsConfig: []byte(`{"when":{"start":["prepare"],"stop":["archive"]},"manual":["backup"]}`),
		SourceType:      util.SourceTypeImage,
		Image:           pgtype.Text{String: "ghcr.io/simplecloud/server:1.21", Valid: true},
		Active:          true,
	}

	request, err := creator.CreateStartRequestForPersistentServer(server, persistent)
	require.NoError(t, err)
	require.NotNil(t, request)
	assert.Equal(t, networkID.String(), request.GetMcNetworkId())
	assert.Equal(t, serverID.String(), request.GetServerId())
	assert.Equal(t, int32(-1), request.GetNumericalId())
	assert.Equal(t, map[string]string{"difficulty": "hard", "motd": "Welcome"}, request.GetProperties())
	assert.Nil(t, request.GetServerGroup())

	config := request.GetPersistentServer()
	require.NotNil(t, config)
	assert.Equal(t, hostID.String(), config.GetDeploymentHost())

	base := config.GetBaseConfig()
	require.NotNil(t, base)
	assert.Equal(t, "survival", base.GetName())
	assert.Equal(t, pb.ServerType_SERVER_TYPE_PROXY, base.GetType())
	assert.Equal(t, int32(1024), base.GetMinMemory())
	assert.Equal(t, int32(4096), base.GetMaxMemory())
	assert.Equal(t, int32(80), base.GetMaxPlayers())
	assert.Equal(t, []string{"persistent", "public"}, base.GetTags())
	assert.Equal(t, request.GetProperties(), base.GetProperties())
	assert.True(t, base.GetActive())
	require.NotNil(t, base.Priority)
	assert.Equal(t, int32(17), base.GetPriority())

	workflows := base.GetWorkflows()
	require.NotNil(t, workflows)
	require.NotNil(t, workflows.GetWhen())
	assert.Equal(t, []string{"prepare"}, workflows.GetWhen().GetStart())
	assert.Equal(t, []string{"archive"}, workflows.GetWhen().GetStop())
	assert.Equal(t, []string{"backup"}, workflows.GetManual())

	source := base.GetSourceConfig()
	require.NotNil(t, source)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_IMAGE, source.GetSourceType())
	require.NotNil(t, source.GetImage())
	assert.Equal(t, "ghcr.io/simplecloud/server:1.21", source.GetImage().GetImage())
	assert.Nil(t, source.GetBlueprint())

	require.Len(t, base.GetPlugins(), 2)
	assertRequestPlugin(
		t,
		base.GetPlugins()[0],
		collectionPluginID.String(),
		"ViaVersion",
		"hangar",
		"ViaVersion",
		nil,
		false,
	)
	version := "5.4.1"
	assertRequestPlugin(
		t,
		base.GetPlugins()[1],
		directPluginID.String(),
		"LuckPerms",
		"url",
		"https://plugins.example/luckperms.jar",
		&version,
		true,
	)
}

func TestRequestCreatorCreateStartRequestForGroup(t *testing.T) {
	networkID := requestCreatorUUID(11)
	serverID := requestCreatorUUID(12)
	groupID := requestCreatorUUID(13)
	blueprintID := requestCreatorUUID(14)
	groupPluginID := requestCreatorUUID(15)
	persistentPluginID := requestCreatorUUID(16)
	persistentID := requestCreatorUUID(17)

	blueprints := []db.Blueprint{
		{ID: requestCreatorUUID(90), Name: "decoy"},
		{
			ID:               blueprintID,
			Name:             "paper-blueprint",
			Configurator:     "paper",
			MinecraftVersion: "1.21.4",
			ServerUrl:        "https://downloads.example/paper.jar",
			ServerSoftware:   "Paper",
			SoftwareVersion:  "1.21.4-100",
			RuntimeConfig: []byte(
				`{"type":"binary","with":{"path":"/srv/server","debug":true,"retries":3,"empty":null,` +
					`"labels":["lobby","public"],"limits":{"cpu":2}}}`,
			),
			WorkflowSteps: []string{"download", "configure", "launch"},
		},
	}
	plugins := []db.Plugin{
		{
			ID:          groupPluginID,
			Name:        "MiniMOTD",
			SourceType:  "modrinth",
			SourceValue: "minimotd",
		},
		{
			ID:          persistentPluginID,
			Name:        "PersistentOnly",
			SourceType:  "url",
			SourceValue: "https://plugins.example/persistent.jar",
		},
	}
	assignments := []db.PluginAssignment{
		{
			PluginID:      groupPluginID,
			ServerGroupID: groupID,
			Version:       pgtype.Text{String: "2.1.7", Valid: true},
			Required:      true,
		},
		{
			PluginID:           persistentPluginID,
			PersistentServerID: persistentID,
			Version:            pgtype.Text{String: "ignored", Valid: true},
			Required:           true,
		},
	}
	creator := newRequestCreatorForTest(blueprints, plugins, assignments)

	server := &db.Server{
		ID:          serverID,
		McNetworkID: networkID,
		NumericalID: 42,
		MinMemory:   1536,
		MaxMemory:   3072,
		MaxPlayers:  60,
		Properties:  []byte(`{"forced-gamemode":"true","level-name":"lobby-42"}`),
	}
	group := &db.ServerGroup{
		ID:                 groupID,
		Name:               "lobby",
		Type:               "SERVER",
		MinMemory:          9999,
		MaxMemory:          9999,
		MaxPlayers:         9999,
		Priority:           23,
		Tags:               []string{"lobby", "entrypoint"},
		Properties:         []byte(`{"ignored":"group definition properties"}`),
		DeploymentConfig:   []byte(`{"strategy":"whitelist","hosts":[{"name":"edge-a","priority":10},{"name":"edge-b","priority":5}]}`),
		ScalingConfig:      []byte(`{"min_servers":2,"max_servers":8,"scaling_mode":"SLOTS","available_slots":12,"player_threshold":0.75,"scale_down":{"idle_time":"5m","ignore_players":true}}`),
		WorkflowsConfig:    []byte(`{"when":{"start":["hydrate"],"stop":["snapshot"]},"manual":["reset","diagnose"]}`),
		SourceType:         util.SourceTypeBlueprint,
		BlueprintID:        blueprintID,
		Image:              pgtype.Text{String: "ignored-image", Valid: true},
		Active:             true,
		DeploymentStrategy: "ignored-column",
	}

	request, err := creator.CreateStartRequestForGroup(server, group)
	require.NoError(t, err)
	require.NotNil(t, request)
	assert.Equal(t, networkID.String(), request.GetMcNetworkId())
	assert.Equal(t, serverID.String(), request.GetServerId())
	assert.Equal(t, int32(42), request.GetNumericalId())
	assert.Equal(
		t,
		map[string]string{"forced-gamemode": "true", "level-name": "lobby-42"},
		request.GetProperties(),
	)
	assert.Nil(t, request.GetPersistentServer())

	config := request.GetServerGroup()
	require.NotNil(t, config)
	base := config.GetBaseConfig()
	require.NotNil(t, base)
	assert.Equal(t, "lobby", base.GetName())
	assert.Equal(t, pb.ServerType_SERVER_TYPE_SERVER, base.GetType())
	assert.Equal(t, int32(1536), base.GetMinMemory())
	assert.Equal(t, int32(3072), base.GetMaxMemory())
	assert.Equal(t, int32(60), base.GetMaxPlayers())
	assert.Equal(t, []string{"lobby", "entrypoint"}, base.GetTags())
	assert.Equal(t, request.GetProperties(), base.GetProperties())
	assert.True(t, base.GetActive())
	require.NotNil(t, base.Priority)
	assert.Equal(t, int32(23), base.GetPriority())

	workflows := base.GetWorkflows()
	require.NotNil(t, workflows)
	require.NotNil(t, workflows.GetWhen())
	assert.Equal(t, []string{"hydrate"}, workflows.GetWhen().GetStart())
	assert.Equal(t, []string{"snapshot"}, workflows.GetWhen().GetStop())
	assert.Equal(t, []string{"reset", "diagnose"}, workflows.GetManual())

	source := base.GetSourceConfig()
	require.NotNil(t, source)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_BLUEPRINT, source.GetSourceType())
	assert.Nil(t, source.GetImage())
	blueprint := source.GetBlueprint()
	require.NotNil(t, blueprint)
	assert.Equal(t, blueprintID.String(), blueprint.GetBlueprintId())
	assert.Equal(t, "paper-blueprint", blueprint.GetName())
	assert.Equal(t, "paper", blueprint.GetConfigurator())
	assert.Equal(t, "1.21.4", blueprint.GetMinecraftVersion())
	assert.Equal(t, "https://downloads.example/paper.jar", blueprint.GetServerUrl())
	assert.Equal(t, "Paper", blueprint.GetServerSoftware())
	assert.Equal(t, "1.21.4-100", blueprint.GetSoftwareVersion())
	assert.Equal(t, []string{"download", "configure", "launch"}, blueprint.GetWorkflowSteps())

	runtime := blueprint.GetRuntime()
	require.NotNil(t, runtime)
	assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_BINARY, runtime.GetType())
	assert.Equal(
		t,
		map[string]string{
			"path":    "/srv/server",
			"debug":   "true",
			"retries": "3",
			"empty":   "",
			"labels":  `["lobby","public"]`,
			"limits":  `{"cpu":2}`,
		},
		runtime.GetWith(),
	)

	deployment := config.GetDeployment()
	require.NotNil(t, deployment)
	assert.Equal(t, pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST, deployment.GetStrategy())
	require.Len(t, deployment.GetHosts(), 2)
	assert.Equal(t, "edge-a", deployment.GetHosts()[0].GetName())
	assert.Equal(t, int32(10), deployment.GetHosts()[0].GetPriority())
	assert.Equal(t, "edge-b", deployment.GetHosts()[1].GetName())
	assert.Equal(t, int32(5), deployment.GetHosts()[1].GetPriority())

	scaling := config.GetScaling()
	require.NotNil(t, scaling)
	assert.Equal(t, int32(2), scaling.GetMinServers())
	assert.Equal(t, int32(8), scaling.GetMaxServers())
	assert.Equal(t, pb.ScalingMode_SCALING_MODE_SLOTS, scaling.GetScalingMode())
	assert.Equal(t, int32(12), scaling.GetAvailableSlots())
	assert.InDelta(t, 0.75, scaling.GetPlayerThreshold(), 0.0001)
	require.NotNil(t, scaling.GetScaleDown())
	assert.Equal(t, "5m", scaling.GetScaleDown().GetIdleTime())
	assert.True(t, scaling.GetScaleDown().GetIgnorePlayers())

	require.Len(t, base.GetPlugins(), 1)
	version := "2.1.7"
	assertRequestPlugin(
		t,
		base.GetPlugins()[0],
		groupPluginID.String(),
		"MiniMOTD",
		"modrinth",
		"minimotd",
		&version,
		true,
	)
}

func TestRequestCreatorPreservesPresentZeroPriority(t *testing.T) {
	creator := newRequestCreatorForTest(nil, nil, nil)
	server := &db.Server{Properties: []byte(`{}`)}
	persistent := validPersistentServerForRequestTest()
	group := validServerGroupForRequestTest()

	persistentRequest, err := creator.CreateStartRequestForPersistentServer(server, &persistent)
	require.NoError(t, err)
	persistentPriority := persistentRequest.GetPersistentServer().GetBaseConfig().Priority
	require.NotNil(t, persistentPriority)
	assert.Equal(t, int32(0), *persistentPriority)

	groupRequest, err := creator.CreateStartRequestForGroup(server, &group)
	require.NoError(t, err)
	groupPriority := groupRequest.GetServerGroup().GetBaseConfig().Priority
	require.NotNil(t, groupPriority)
	assert.Equal(t, int32(0), *groupPriority)
}

func TestRequestCreatorSendsNetworkDisplayNameAndSlug(t *testing.T) {
	network := db.McNetwork{Name: "acme", DisplayName: pgtype.Text{String: "Acme Network", Valid: true}}
	creator := NewRequestCreator(util.NewNetworkInfo(network, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	server := &db.Server{Properties: []byte(`{}`)}
	persistent := validPersistentServerForRequestTest()
	group := validServerGroupForRequestTest()

	persistentRequest, err := creator.CreateStartRequestForPersistentServer(server, &persistent)
	require.NoError(t, err)
	assert.Equal(t, "Acme Network", persistentRequest.GetNetworkDisplayName())
	assert.Equal(t, "acme", persistentRequest.GetNetworkSlug())

	groupRequest, err := creator.CreateStartRequestForGroup(server, &group)
	require.NoError(t, err)
	assert.Equal(t, "Acme Network", groupRequest.GetNetworkDisplayName())
	assert.Equal(t, "acme", groupRequest.GetNetworkSlug())
}

func TestRequestCreatorMalformedConfigBehavior(t *testing.T) {
	creator := newRequestCreatorForTest(nil, nil, nil)
	server := db.Server{
		ID:          requestCreatorUUID(41),
		McNetworkID: requestCreatorUUID(42),
		Properties:  []byte(`{"valid":"string",`),
	}

	t.Run("persistent properties and workflows fall back", func(t *testing.T) {
		persistent := validPersistentServerForRequestTest()
		persistent.WorkflowsConfig = []byte(`{"when":"invalid"}`)

		request, err := creator.CreateStartRequestForPersistentServer(&server, &persistent)
		require.NoError(t, err)
		require.NotNil(t, request)
		assert.Empty(t, request.GetProperties())
		assert.Empty(t, request.GetPersistentServer().GetBaseConfig().GetProperties())
		assert.Nil(t, request.GetPersistentServer().GetBaseConfig().GetWorkflows())
	})

	t.Run("group properties and workflows fall back", func(t *testing.T) {
		group := validServerGroupForRequestTest()
		group.WorkflowsConfig = []byte(`{"manual":"invalid"}`)

		request, err := creator.CreateStartRequestForGroup(&server, &group)
		require.NoError(t, err)
		require.NotNil(t, request)
		assert.Empty(t, request.GetProperties())
		assert.Empty(t, request.GetServerGroup().GetBaseConfig().GetProperties())
		assert.Nil(t, request.GetServerGroup().GetBaseConfig().GetWorkflows())
	})

	t.Run("malformed blueprint runtime is omitted without failing request", func(t *testing.T) {
		blueprintID := requestCreatorUUID(43)
		runtimeCreator := newRequestCreatorForTest(
			[]db.Blueprint{{ID: blueprintID, Name: "bad-runtime", RuntimeConfig: []byte(`{"with":"invalid"}`)}},
			nil,
			nil,
		)
		persistent := validPersistentServerForRequestTest()
		persistent.SourceType = util.SourceTypeBlueprint
		persistent.BlueprintID = blueprintID

		request, err := runtimeCreator.CreateStartRequestForPersistentServer(&server, &persistent)
		require.NoError(t, err)
		blueprint := request.GetPersistentServer().GetBaseConfig().GetSourceConfig().GetBlueprint()
		require.NotNil(t, blueprint)
		assert.Nil(t, blueprint.GetRuntime())
	})

	t.Run("default blueprint runtime maps to unspecified empty config", func(t *testing.T) {
		blueprintID := requestCreatorUUID(44)
		runtimeCreator := newRequestCreatorForTest(
			[]db.Blueprint{{ID: blueprintID, Name: "default-runtime", RuntimeConfig: []byte(`{}`)}},
			nil,
			nil,
		)
		persistent := validPersistentServerForRequestTest()
		persistent.SourceType = util.SourceTypeBlueprint
		persistent.BlueprintID = blueprintID

		request, err := runtimeCreator.CreateStartRequestForPersistentServer(&server, &persistent)
		require.NoError(t, err)
		runtime := request.GetPersistentServer().GetBaseConfig().GetSourceConfig().GetBlueprint().GetRuntime()
		require.NotNil(t, runtime)
		assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED, runtime.GetType())
		assert.Empty(t, runtime.GetWith())
	})

	errorTests := []struct {
		name   string
		mutate func(*db.ServerGroup)
	}{
		{
			name: "malformed deployment is an error",
			mutate: func(group *db.ServerGroup) {
				group.DeploymentConfig = []byte(`{"hosts":"invalid"}`)
			},
		},
		{
			name: "malformed scaling is an error",
			mutate: func(group *db.ServerGroup) {
				group.ScalingConfig = []byte(`{"min_servers":"invalid"}`)
			},
		},
	}
	for _, test := range errorTests {
		t.Run(test.name, func(t *testing.T) {
			group := validServerGroupForRequestTest()
			test.mutate(&group)

			request, err := creator.CreateStartRequestForGroup(&server, &group)
			require.Error(t, err)
			assert.Nil(t, request)
		})
	}

	t.Run("default scaling maps to zero-value config", func(t *testing.T) {
		group := validServerGroupForRequestTest()
		group.ScalingConfig = []byte(`{}`)

		request, err := creator.CreateStartRequestForGroup(&server, &group)
		require.NoError(t, err)
		scaling := request.GetServerGroup().GetScaling()
		require.NotNil(t, scaling)
		assert.Zero(t, scaling.GetMinServers())
		assert.Zero(t, scaling.GetMaxServers())
		assert.Equal(t, pb.ScalingMode_SCALING_MODE_UNSPECIFIED, scaling.GetScalingMode())
		assert.Zero(t, scaling.GetAvailableSlots())
		assert.Zero(t, scaling.GetPlayerThreshold())
		require.NotNil(t, scaling.GetScaleDown())
		assert.Empty(t, scaling.GetScaleDown().GetIdleTime())
		assert.False(t, scaling.GetScaleDown().GetIgnorePlayers())
	})
}

func TestRequestCreatorEnumConversions(t *testing.T) {
	creator := newRequestCreatorForTest(nil, nil, nil)

	serverTypes := []struct {
		name  string
		value string
		want  pb.ServerType
	}{
		{name: "server", value: "SERVER", want: pb.ServerType_SERVER_TYPE_SERVER},
		{name: "proxy", value: "PROXY", want: pb.ServerType_SERVER_TYPE_PROXY},
		{name: "lowercase is unspecified", value: "server", want: pb.ServerType_SERVER_TYPE_UNSPECIFIED},
		{name: "unknown", value: "FOLIA", want: pb.ServerType_SERVER_TYPE_UNSPECIFIED},
	}
	for _, test := range serverTypes {
		t.Run("server type "+test.name, func(t *testing.T) {
			assert.Equal(t, test.want, creator.convertTypeStringToType(test.value))
		})
	}

	deploymentStrategies := []struct {
		name  string
		value string
		want  pb.DeploymentStrategy
	}{
		{name: "whitelist", value: "whitelist", want: pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST},
		{name: "blacklist", value: "blacklist", want: pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_BLACKLIST},
		{name: "uppercase is unspecified", value: "WHITELIST", want: pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED},
		{name: "empty", value: "", want: pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED},
	}
	for _, test := range deploymentStrategies {
		t.Run("deployment "+test.name, func(t *testing.T) {
			assert.Equal(t, test.want, creator.convertDeploymentStrategyStringToEnum(test.value))
		})
	}

	scalingModes := []struct {
		name  string
		value models.ScalingMode
		want  pb.ScalingMode
	}{
		{name: "servers", value: models.ScalingModeServers, want: pb.ScalingMode_SCALING_MODE_SERVER},
		{name: "slots", value: models.ScalingModeSlots, want: pb.ScalingMode_SCALING_MODE_SLOTS},
		{name: "lowercase is unspecified", value: models.ScalingMode("servers"), want: pb.ScalingMode_SCALING_MODE_UNSPECIFIED},
		{name: "empty", value: "", want: pb.ScalingMode_SCALING_MODE_UNSPECIFIED},
	}
	for _, test := range scalingModes {
		t.Run("scaling "+test.name, func(t *testing.T) {
			assert.Equal(t, test.want, creator.convertScalingModeToEnum(test.value))
		})
	}

	runtimeTypes := []struct {
		name  string
		value string
		want  pb.RuntimeType
	}{
		{name: "java lowercase", value: "java", want: pb.RuntimeType_RUNTIME_TYPE_JAVA},
		{name: "binary mixed case", value: "Binary", want: pb.RuntimeType_RUNTIME_TYPE_BINARY},
		{name: "unknown", value: "native", want: pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED},
		{name: "empty", value: "", want: pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED},
	}
	for _, test := range runtimeTypes {
		t.Run("runtime "+test.name, func(t *testing.T) {
			assert.Equal(t, test.want, creator.convertRuntimeConfigStringToType(test.value))
		})
	}
}

func newRequestCreatorForTest(
	blueprints []db.Blueprint,
	plugins []db.Plugin,
	assignments []db.PluginAssignment,
) *RequestCreator {
	networkInfo := util.NewNetworkInfo(
		db.McNetwork{},
		nil,
		nil,
		nil,
		blueprints,
		nil,
		nil,
		plugins,
		assignments,
		nil,
	)
	return NewRequestCreator(networkInfo)
}

func validPersistentServerForRequestTest() db.PersistentServer {
	return db.PersistentServer{
		ID:              requestCreatorUUID(71),
		Name:            "persistent",
		Type:            "SERVER",
		Properties:      []byte(`{}`),
		WorkflowsConfig: []byte(`{}`),
		SourceType:      util.SourceTypeImage,
		Image:           pgtype.Text{String: "ghcr.io/simplecloud/default:latest", Valid: true},
	}
}

func validServerGroupForRequestTest() db.ServerGroup {
	return db.ServerGroup{
		ID:               requestCreatorUUID(72),
		Name:             "group",
		Type:             "SERVER",
		Properties:       []byte(`{}`),
		DeploymentConfig: []byte(`{"strategy":"blacklist","hosts":[]}`),
		ScalingConfig:    []byte(`{"scaling_mode":"SERVERS","scale_down":{}}`),
		WorkflowsConfig:  []byte(`{}`),
		SourceType:       util.SourceTypeImage,
		Image:            pgtype.Text{String: "ghcr.io/simplecloud/default:latest", Valid: true},
	}
}

func requestCreatorUUID(value byte) pgtype.UUID {
	var bytes [16]byte
	bytes[15] = value
	return pgtype.UUID{Bytes: bytes, Valid: true}
}

func assertRequestPlugin(
	t *testing.T,
	plugin *pb.Plugin,
	id string,
	name string,
	sourceType string,
	sourceValue string,
	version *string,
	required bool,
) {
	t.Helper()
	require.NotNil(t, plugin)
	assert.Equal(t, id, plugin.GetId())
	assert.Equal(t, name, plugin.GetName())
	assert.Equal(t, sourceType, plugin.GetSourceType())
	assert.Equal(t, sourceValue, plugin.GetSourceValue())
	assert.Equal(t, version, plugin.Version)
	assert.Equal(t, required, plugin.GetRequired())
}
