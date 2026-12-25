package server

import (
	"encoding/json"
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartAndUpdatePropertiesPreserveJSONValues(t *testing.T) {
	tests := []struct {
		name, raw string
		want      map[string]string
		wantStart map[string]string
	}{
		{"mixed values", `{"motd":"Welcome","players":42,"enabled":true,"fraction":1.5,"nested":{"x":2},"list":["a",false],"empty":null}`, map[string]string{"motd": "Welcome", "players": "42", "enabled": "true", "fraction": "1.5", "nested": `{"x":2}`, "list": `["a",false]`, "empty": "null"}, map[string]string{"motd": "Welcome", "players": "42", "enabled": "true", "fraction": "1.5", "nested": `{"x":2}`, "list": `["a",false]`, "empty": ""}},
		{"strings", `{"motd":"Welcome","empty":""}`, map[string]string{"motd": "Welcome", "empty": ""}, nil},
		// Preserve the distinct start and update encodings for JSON null properties.
		{"null property", `{"empty":null}`, map[string]string{"empty": "null"}, map[string]string{"empty": ""}},
		{"strings and null", `{"motd":"Welcome","empty":null}`, map[string]string{"motd": "Welcome", "empty": "null"}, map[string]string{"motd": "Welcome", "empty": ""}},
		{"literal null string and mixed values", `{"literal":"null","players":42,"empty":null}`, map[string]string{"literal": "null", "players": "42", "empty": "null"}, map[string]string{"literal": "null", "players": "42", "empty": ""}},
		{"empty", `{}`, map[string]string{}, nil},
		{"null", `null`, map[string]string{}, nil},
		{"missing", ``, map[string]string{}, nil},
		{"invalid syntax", `{"motd":"Welcome",`, map[string]string{}, nil},
		{"invalid shape", `["motd"]`, map[string]string{}, nil},
	}
	creator := newRequestCreatorForTest(nil, nil, nil)
	scope, err := networkscope.NewFactory(configConversionTestExecutor{}, nil).ForNetwork(pgxUUID(1).String())
	require.NoError(t, err)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &db.Server{Properties: []byte(tt.raw)}
			group := validServerGroupForRequestTest()
			persistent := validPersistentServerForRequestTest()
			group.Properties = []byte(`{"ignored":"definition"}`)
			persistent.Properties = group.Properties
			startGroup, err := creator.CreateStartRequestForGroup(server, &group)
			require.NoError(t, err)
			updateGroup, err := FetchAndConvertServerGroupConfig(t.Context(), scope.Queries(), server, &group)
			require.NoError(t, err)
			startPersistent, err := creator.CreateStartRequestForPersistentServer(server, &persistent)
			require.NoError(t, err)
			updatePersistent, err := FetchAndConvertPersistentServerConfig(t.Context(), scope.Queries(), server, &persistent)
			require.NoError(t, err)
			for name, got := range map[string]map[string]string{
				"group request": startGroup.GetProperties(), "group start config": startGroup.GetServerGroup().GetBaseConfig().GetProperties(),
				"group update": updateGroup.GetBaseConfig().GetProperties(), "persistent request": startPersistent.GetProperties(),
				"persistent start config": startPersistent.GetPersistentServer().GetBaseConfig().GetProperties(), "persistent update": updatePersistent.GetBaseConfig().GetProperties(),
			} {
				want := tt.want
				if tt.wantStart != nil && name != "group update" && name != "persistent update" {
					want = tt.wantStart
				}
				assert.Equal(t, want, got, name)
			}
		})
	}
}

func TestStartAndUpdateRuntimePreserveJSONValues(t *testing.T) {
	// Decode through the same model used by the blueprint API before storing it.
	var input models.CreateBlueprintRequest
	require.NoError(t, json.Unmarshal([]byte(`{"runtime_config":{"type":"java","with":{"version":"21","retries":3,"debug":true,"limits":{"cpu":2},"args":["-ea"],"empty":null}}}`), &input))
	raw, err := json.Marshal(input.RuntimeConfig)
	require.NoError(t, err)
	blueprint := db.Blueprint{ID: pgxUUID(4), RuntimeConfig: raw}
	executor := &manualWorkflowTestExecutor{blueprint: blueprint, blueprintExists: true, queryCounts: make(map[string]int)}
	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(pgxUUID(1).String())
	require.NoError(t, err)
	creator := newRequestCreatorForTest([]db.Blueprint{blueprint}, nil, nil)
	group := validServerGroupForRequestTest()
	group.SourceType, group.BlueprintID = util.SourceTypeBlueprint, blueprint.ID
	persistent := validPersistentServerForRequestTest()
	persistent.SourceType, persistent.BlueprintID = util.SourceTypeBlueprint, blueprint.ID
	server := &db.Server{}
	startGroup, err := creator.CreateStartRequestForGroup(server, &group)
	require.NoError(t, err)
	updateGroup, err := FetchAndConvertServerGroupConfig(t.Context(), scope.Queries(), server, &group)
	require.NoError(t, err)
	startPersistent, err := creator.CreateStartRequestForPersistentServer(server, &persistent)
	require.NoError(t, err)
	updatePersistent, err := FetchAndConvertPersistentServerConfig(t.Context(), scope.Queries(), server, &persistent)
	require.NoError(t, err)
	want := map[string]string{"version": "21", "retries": "3", "debug": "true", "limits": `{"cpu":2}`, "args": `["-ea"]`}
	for name, base := range map[string]*pb.BaseServerConfig{"group start": startGroup.GetServerGroup().GetBaseConfig(), "group update": updateGroup.GetBaseConfig(), "persistent start": startPersistent.GetPersistentServer().GetBaseConfig(), "persistent update": updatePersistent.GetBaseConfig()} {
		runtime := base.GetSourceConfig().GetBlueprint().GetRuntime()
		require.NotNil(t, runtime, name)
		assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_JAVA, runtime.GetType(), name)
		got := runtime.GetWith()
		if name == "group start" || name == "persistent start" {
			assert.Contains(t, got, "empty", name)
			assert.Empty(t, got["empty"], name)
		} else {
			assert.NotContains(t, got, "empty", name)
		}
		delete(got, "empty")
		assert.Equal(t, want, got, name)
	}
}

func TestBlueprintRuntimeMalformedFallbacksRemainDistinct(t *testing.T) {
	for _, raw := range []string{`{`, `{"type":"java","with":"invalid"}`, `{"type":42,"with":{"version":"21"}}`} {
		t.Run(raw, func(t *testing.T) {
			blueprint := db.Blueprint{ID: pgxUUID(4), RuntimeConfig: []byte(raw)}
			executor := &manualWorkflowTestExecutor{blueprint: blueprint, blueprintExists: true, queryCounts: make(map[string]int)}
			scope, err := networkscope.NewFactory(executor, nil).ForNetwork(pgxUUID(1).String())
			require.NoError(t, err)
			creator := newRequestCreatorForTest(nil, nil, nil)
			assert.Nil(t, creator.createRuntimeConfig(&blueprint))
			update, err := FetchAndConvertBlueprint(t.Context(), scope.Queries(), blueprint.ID)
			require.NoError(t, err)
			require.NotNil(t, update.GetRuntime())
			switch raw {
			case `{"type":"java","with":"invalid"}`:
				assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_JAVA, update.GetRuntime().GetType())
				assert.Empty(t, update.GetRuntime().GetWith())
			case `{"type":42,"with":{"version":"21"}}`:
				assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED, update.GetRuntime().GetType())
				assert.Equal(t, map[string]string{"version": "21"}, update.GetRuntime().GetWith())
			default:
				assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED, update.GetRuntime().GetType())
				assert.Empty(t, update.GetRuntime().GetWith())
			}
		})
	}
}
