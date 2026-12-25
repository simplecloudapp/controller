package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveManualWorkflowTarget(t *testing.T) {
	t.Parallel()

	groupID := pgxUUID(2)
	persistentServerID := pgxUUID(3)
	tests := []struct {
		name               string
		serverGroupID      pgtype.UUID
		persistentServerID pgtype.UUID
		wantKind           manualWorkflowTargetKind
		wantID             pgtype.UUID
		wantErr            error
	}{
		{
			name:    "no owner",
			wantErr: ErrServerOwnership,
		},
		{
			name:          "server group",
			serverGroupID: groupID,
			wantKind:      manualWorkflowTargetServerGroup,
			wantID:        groupID,
		},
		{
			name:               "persistent server",
			persistentServerID: persistentServerID,
			wantKind:           manualWorkflowTargetPersistentServer,
			wantID:             persistentServerID,
		},
		{
			name:               "server group takes precedence when both references are valid",
			serverGroupID:      groupID,
			persistentServerID: persistentServerID,
			wantKind:           manualWorkflowTargetServerGroup,
			wantID:             groupID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, err := resolveManualWorkflowTarget(tt.serverGroupID, tt.persistentServerID)

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantKind, target.kind)
			assert.Equal(t, tt.wantID, target.id)
		})
	}
}

func TestValidateManualWorkflowServer(t *testing.T) {
	t.Parallel()

	assignedHost := pgxUUID(4)
	tests := []struct {
		name    string
		state   string
		hostID  pgtype.UUID
		wantErr error
	}{
		{name: "starting", state: util.ServerStateStarting, hostID: assignedHost},
		{name: "available", state: util.ServerStateAvailable, hostID: assignedHost},
		{name: "ingame", state: util.ServerStateIngame, hostID: assignedHost},
		{name: "ineligible state takes precedence", state: util.ServerStateStopped, wantErr: ErrServerNotRunning},
		{name: "eligible but unassigned", state: util.ServerStateAvailable, wantErr: ErrServerNotAssigned},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateManualWorkflowServer(&db.Server{
				State:        tt.state,
				ServerhostID: tt.hostID,
			})

			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestValidateManualWorkflowConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		rawConfig       []byte
		workflowID      string
		wantErr         error
		wantErrorString string
	}{
		{name: "empty config", workflowID: "backup", wantErr: ErrWorkflowNotConfigured},
		{
			name:       "workflow absent",
			rawConfig:  []byte(`{"manual":["restore"]}`),
			workflowID: "backup",
			wantErr:    ErrWorkflowNotConfigured,
		},
		{
			name:       "workflow present",
			rawConfig:  []byte(`{"manual":["backup"]}`),
			workflowID: "backup",
		},
		{
			name:            "malformed config",
			rawConfig:       []byte(`{`),
			workflowID:      "backup",
			wantErrorString: "decode server group workflows config:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateManualWorkflowConfig(tt.rawConfig, tt.workflowID, "server group")

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else if tt.wantErrorString == "" {
				require.NoError(t, err)
			}
			if tt.wantErrorString != "" {
				require.ErrorContains(t, err, tt.wantErrorString)
			}
		})
	}
}

func TestExecuteForServerPreservesTargetSourceAndReferenceResolution(t *testing.T) {
	t.Parallel()

	tests := []manualWorkflowResolutionTest{
		{
			name:         "server group image",
			target:       manualWorkflowTestTargetGroup,
			sourceType:   util.SourceTypeImage,
			image:        pgtype.Text{String: "example/group:latest", Valid: true},
			blueprintRef: true,
			deployment:   []byte(`{"strategy":"whitelist","hosts":[{"name":"primary","priority":7}]}`),
			wantCalls:    []string{"server", "group", "group_plugins", "group_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				config := request.StartRequest.GetServerGroup()
				assert.Equal(t, "example/group:latest",
					config.GetBaseConfig().GetSourceConfig().GetImage().GetImage())
				assert.Equal(t, []string{"backup"}, config.GetBaseConfig().GetWorkflows().GetManual())
				assert.Equal(t, pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST,
					config.GetDeployment().GetStrategy())
				require.Len(t, config.GetDeployment().GetHosts(), 1)
				assert.Equal(t, "primary", config.GetDeployment().GetHosts()[0].GetName())
			},
		},
		{
			name:         "server group blueprint",
			target:       manualWorkflowTestTargetGroup,
			sourceType:   util.SourceTypeBlueprint,
			image:        pgtype.Text{String: "ignored/group:latest", Valid: true},
			blueprintRef: true,
			blueprint:    true,
			wantCalls:    []string{"server", "group", "group_plugins", "blueprint", "group_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				assert.Equal(t, pgxUUID(5).String(),
					request.StartRequest.GetServerGroup().GetBaseConfig().GetSourceConfig().GetBlueprint().GetBlueprintId())
			},
		},
		{
			name:         "server group missing blueprint",
			target:       manualWorkflowTestTargetGroup,
			sourceType:   util.SourceTypeBlueprint,
			blueprintRef: true,
			wantErr:      pgx.ErrNoRows,
			wantCalls:    []string{"server", "group", "group_plugins", "blueprint"},
		},
		{
			name:         "persistent server image",
			target:       manualWorkflowTestTargetPersistent,
			sourceType:   util.SourceTypeImage,
			image:        pgtype.Text{String: "example/persistent:latest", Valid: true},
			blueprintRef: true,
			wantCalls:    []string{"server", "persistent", "persistent_plugins", "persistent_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				config := request.StartRequest.GetPersistentServer()
				assert.Equal(t, "example/persistent:latest",
					config.GetBaseConfig().GetSourceConfig().GetImage().GetImage())
				assert.Equal(t, []string{"backup"}, config.GetBaseConfig().GetWorkflows().GetManual())
			},
		},
		{
			name:         "persistent server missing blueprint",
			target:       manualWorkflowTestTargetPersistent,
			sourceType:   util.SourceTypeBlueprint,
			blueprintRef: true,
			wantErr:      pgx.ErrNoRows,
			wantCalls:    []string{"server", "persistent", "persistent_plugins", "blueprint"},
		},
		{
			name:       "persistent image source without reference is unspecified",
			target:     manualWorkflowTestTargetPersistent,
			sourceType: util.SourceTypeImage,
			wantCalls:  []string{"server", "persistent", "persistent_plugins", "persistent_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				assert.Equal(t, pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
					request.StartRequest.GetPersistentServer().GetBaseConfig().GetSourceConfig().GetSourceType())
			},
		},
		{
			name:      "no owner reference",
			target:    manualWorkflowTestTargetNone,
			wantErr:   ErrServerOwnership,
			wantCalls: []string{"server"},
		},
		{
			name:      "missing server group reference",
			target:    manualWorkflowTestTargetGroup,
			rowErrors: map[string]error{"group": pgx.ErrNoRows},
			wantErr:   ErrServerGroupNotFound,
			wantCalls: []string{"server", "group"},
		},
		{
			name:      "missing persistent server reference",
			target:    manualWorkflowTestTargetPersistent,
			rowErrors: map[string]error{"persistent": pgx.ErrNoRows},
			wantErr:   ErrPersistentServerNotFound,
			wantCalls: []string{"server", "persistent"},
		},
		{
			name:      "server group query error is returned, not reported as not found",
			target:    manualWorkflowTestTargetGroup,
			rowErrors: map[string]error{"group": errManualWorkflowTestQuery},
			wantErr:   errManualWorkflowTestQuery,
			wantCalls: []string{"server", "group"},
		},
		{
			name:      "persistent server query error is returned, not reported as not found",
			target:    manualWorkflowTestTargetPersistent,
			rowErrors: map[string]error{"persistent": errManualWorkflowTestQuery},
			wantErr:   errManualWorkflowTestQuery,
			wantCalls: []string{"server", "persistent"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, tt)

			_, err := service.ExecuteForServer(t.Context(), scope, executor.server.ID.String(), "backup", nil)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantCalls, executor.calls)
			if tt.wantErr != nil {
				assert.Empty(t, dispatcher.requests)
				return
			}
			require.Len(t, dispatcher.requests, 1)
			if tt.assertRequest != nil {
				tt.assertRequest(t, dispatcher.requests[0])
			}
		})
	}
}

func TestExecuteForServerPreservesConfigAndPluginFailureOrder(t *testing.T) {
	t.Parallel()

	configErr := errors.New("config query failed")
	tests := []manualWorkflowResolutionTest{
		{
			name:       "malformed deployment stops after outer plugin lookup",
			target:     manualWorkflowTestTargetGroup,
			deployment: []byte(`{`),
			wantCalls:  []string{"server", "group", "group_plugins"},
			wantError:  "build server group config: decode server group deployment config:",
		},
		{
			name:        "outer group plugin error stops config construction",
			target:      manualWorkflowTestTargetGroup,
			queryErrors: map[string][]error{"group_plugins": {configErr}},
			wantErr:     configErr,
			wantCalls:   []string{"server", "group", "group_plugins"},
		},
		{
			name:        "inner group plugin error is tolerated and outer plugins are dispatched",
			target:      manualWorkflowTestTargetGroup,
			queryErrors: map[string][]error{"group_plugins": {nil, configErr}},
			wantCalls:   []string{"server", "group", "group_plugins", "group_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				require.Len(t, request.StartRequest.GetServerGroup().GetBaseConfig().GetPlugins(), 1)
			},
		},
		{
			name:        "outer persistent plugin error stops config construction",
			target:      manualWorkflowTestTargetPersistent,
			queryErrors: map[string][]error{"persistent_plugins": {configErr}},
			wantErr:     configErr,
			wantCalls:   []string{"server", "persistent", "persistent_plugins"},
		},
		{
			name:        "inner persistent plugin error is tolerated and outer plugins are dispatched",
			target:      manualWorkflowTestTargetPersistent,
			queryErrors: map[string][]error{"persistent_plugins": {nil, configErr}},
			wantCalls:   []string{"server", "persistent", "persistent_plugins", "persistent_plugins", "dispatch"},
			assertRequest: func(t *testing.T, request ManualWorkflowDispatchRequest) {
				t.Helper()
				require.Len(t, request.StartRequest.GetPersistentServer().GetBaseConfig().GetPlugins(), 1)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, tt)

			_, err := service.ExecuteForServer(t.Context(), scope, executor.server.ID.String(), "backup", nil)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else if tt.wantError == "" {
				require.NoError(t, err)
			}
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
			}
			assert.Equal(t, tt.wantCalls, executor.calls)
			if tt.wantErr != nil || tt.wantError != "" {
				assert.Empty(t, dispatcher.requests)
				return
			}
			require.Len(t, dispatcher.requests, 1)
			if tt.assertRequest != nil {
				tt.assertRequest(t, dispatcher.requests[0])
			}
		})
	}
}

func TestExecuteForServerAcceptsBeforeDispatch(t *testing.T) {
	t.Parallel()

	acceptFailure := errors.New("audit insert failed")
	tests := []struct {
		name           string
		serverState    string
		workflows      []byte
		acceptErr      error
		wantErr        error
		wantCalls      []string
		wantDispatched int
	}{
		{
			name:           "valid request",
			serverState:    util.ServerStateAvailable,
			wantCalls:      []string{"server", "group", "group_plugins", "group_plugins", "accept", "dispatch"},
			wantDispatched: 1,
		},
		{
			name:        "stopped server is not accepted",
			serverState: util.ServerStateStopped,
			wantErr:     ErrServerNotRunning,
			wantCalls:   []string{"server"},
		},
		{
			name:        "unconfigured workflow is not accepted",
			serverState: util.ServerStateAvailable,
			workflows:   []byte(`{"manual":[]}`),
			wantErr:     ErrWorkflowNotConfigured,
			wantCalls:   []string{"server", "group"},
		},
		{
			name:        "accept failure prevents dispatch",
			serverState: util.ServerStateAvailable,
			acceptErr:   acceptFailure,
			wantErr:     acceptFailure,
			wantCalls:   []string{"server", "group", "group_plugins", "group_plugins", "accept"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, manualWorkflowResolutionTest{
				target:    manualWorkflowTestTargetGroup,
				workflows: tt.workflows,
			})
			executor.server.State = tt.serverState
			var accepted []db.Server

			_, err := service.ExecuteForServer(t.Context(), scope, executor.server.ID.String(), "backup",
				func(server db.Server) error {
					executor.calls = append(executor.calls, "accept")
					accepted = append(accepted, server)
					return tt.acceptErr
				})

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, executor.calls)
			assert.Len(t, dispatcher.requests, tt.wantDispatched)
			for _, server := range accepted {
				assert.Equal(t, executor.server.ID, server.ID)
			}
		})
	}
}

func TestExecuteForServerGroupSkipsOrFailsServersWithoutDispatching(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		serverState       string
		assigned          bool
		deployment        []byte
		wantCalls         []string
		wantFailedServers int
		wantSkipped       int
	}{
		{
			name:        "ineligible server avoids plugin lookup and dispatch",
			serverState: util.ServerStateStopped,
			assigned:    true,
			wantCalls:   []string{"group", "group_servers"},
			wantSkipped: 1,
		},
		{
			name:        "unassigned server avoids plugin lookup and dispatch",
			serverState: util.ServerStateAvailable,
			wantCalls:   []string{"group", "group_servers"},
			wantSkipped: 1,
		},
		{
			name:              "config failure is recorded without dispatch",
			serverState:       util.ServerStateAvailable,
			assigned:          true,
			deployment:        []byte(`{`),
			wantCalls:         []string{"group", "group_servers", "group_plugins"},
			wantFailedServers: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := manualWorkflowResolutionTest{
				target:     manualWorkflowTestTargetGroup,
				deployment: tt.deployment,
			}
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, fixture)
			executor.server.State = tt.serverState
			if !tt.assigned {
				executor.server.ServerhostID = pgtype.UUID{}
			}
			executor.servers = []db.Server{executor.server}

			result, err := service.ExecuteForServerGroup(
				t.Context(),
				scope,
				executor.group.ID.String(),
				"backup",
				nil,
			)

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, executor.calls)
			assert.Len(t, result.FailedServers, tt.wantFailedServers)
			assert.Len(t, result.SkippedServerIDs, tt.wantSkipped)
			assert.Empty(t, dispatcher.requests)
		})
	}
}

func TestExecuteForServerGroupAcceptsBeforeDispatch(t *testing.T) {
	t.Parallel()

	acceptFailure := errors.New("audit insert failed")
	tests := []struct {
		name           string
		serverState    string
		workflows      []byte
		acceptErr      error
		wantErr        error
		wantCalls      []string
		wantDispatched int
	}{
		{
			name:           "eligible server",
			serverState:    util.ServerStateAvailable,
			wantCalls:      []string{"group", "group_servers", "group_plugins", "group_plugins", "accept", "dispatch"},
			wantDispatched: 1,
		},
		{
			name:        "no eligible server",
			serverState: util.ServerStateStopped,
			wantCalls:   []string{"group", "group_servers", "accept"},
		},
		{
			name:        "unconfigured workflow is not accepted",
			serverState: util.ServerStateAvailable,
			workflows:   []byte(`{"manual":[]}`),
			wantErr:     ErrWorkflowNotConfigured,
			wantCalls:   []string{"group"},
		},
		{
			name:        "accept failure prevents dispatch",
			serverState: util.ServerStateAvailable,
			acceptErr:   acceptFailure,
			wantErr:     acceptFailure,
			wantCalls:   []string{"group", "group_servers", "group_plugins", "group_plugins", "accept"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, manualWorkflowResolutionTest{
				target:    manualWorkflowTestTargetGroup,
				workflows: tt.workflows,
			})
			executor.server.State = tt.serverState
			executor.servers = []db.Server{executor.server}
			var accepted []db.ServerGroup

			_, err := service.ExecuteForServerGroup(t.Context(), scope, executor.group.ID.String(), "backup",
				func(group db.ServerGroup) error {
					executor.calls = append(executor.calls, "accept")
					accepted = append(accepted, group)
					return tt.acceptErr
				})

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, executor.calls)
			assert.Len(t, dispatcher.requests, tt.wantDispatched)
			for _, group := range accepted {
				assert.Equal(t, executor.group.ID, group.ID)
				assert.Equal(t, "group", group.Name)
			}
		})
	}
}

type manualWorkflowTestTarget int

var errManualWorkflowTestQuery = errors.New("manual workflow test query failed")

const (
	manualWorkflowTestTargetNone manualWorkflowTestTarget = iota
	manualWorkflowTestTargetGroup
	manualWorkflowTestTargetPersistent
)

type manualWorkflowResolutionTest struct {
	name          string
	target        manualWorkflowTestTarget
	sourceType    string
	image         pgtype.Text
	blueprintRef  bool
	blueprint     bool
	workflows     []byte
	deployment    []byte
	rowErrors     map[string]error
	queryErrors   map[string][]error
	wantErr       error
	wantError     string
	wantCalls     []string
	assertRequest func(*testing.T, ManualWorkflowDispatchRequest)
}

type manualWorkflowTestExecutor struct {
	server           db.Server
	group            db.ServerGroup
	persistentServer db.PersistentServer
	blueprint        db.Blueprint
	blueprintExists  bool
	rowErrors        map[string]error
	queryErrors      map[string][]error
	queryCounts      map[string]int
	calls            []string
	servers          []db.Server
	groupPlugin      db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow
	persistentPlugin db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow
}

func newManualWorkflowResolutionFixture(
	t *testing.T,
	tt manualWorkflowResolutionTest,
) (*manualWorkflowTestExecutor, *recordingManualWorkflowDispatcher, *ManualWorkflowService, networkscope.NetworkScope) {
	t.Helper()

	networkID := pgxUUID(1)
	groupID := pgxUUID(2)
	persistentServerID := pgxUUID(3)
	serverhostID := pgxUUID(4)
	blueprintID := pgxUUID(5)
	pluginID := pgxUUID(6)
	workflows := tt.workflows
	if workflows == nil {
		workflows = []byte(`{"manual":["backup"]}`)
	}
	executor := &manualWorkflowTestExecutor{
		server: db.Server{
			ID:           pgxUUID(7),
			McNetworkID:  networkID,
			ServerhostID: serverhostID,
			NumericalID:  8,
			State:        util.ServerStateAvailable,
		},
		group: db.ServerGroup{
			ID:               groupID,
			McNetworkID:      networkID,
			Name:             "group",
			WorkflowsConfig:  workflows,
			DeploymentConfig: tt.deployment,
			SourceType:       tt.sourceType,
			Image:            tt.image,
		},
		persistentServer: db.PersistentServer{
			ID:              persistentServerID,
			McNetworkID:     networkID,
			Name:            "persistent",
			WorkflowsConfig: workflows,
			SourceType:      tt.sourceType,
			Image:           tt.image,
		},
		blueprint: db.Blueprint{
			ID:          blueprintID,
			McNetworkID: networkID,
			Name:        "blueprint",
		},
		blueprintExists: tt.blueprint,
		rowErrors:       tt.rowErrors,
		queryErrors:     tt.queryErrors,
		queryCounts:     make(map[string]int),
		groupPlugin: db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow{
			PluginID:    pluginID,
			PluginName:  "group-plugin",
			SourceType:  "url",
			SourceValue: "https://example.com/group.jar",
		},
		persistentPlugin: db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow{
			PluginID:    pluginID,
			PluginName:  "persistent-plugin",
			SourceType:  "url",
			SourceValue: "https://example.com/persistent.jar",
		},
	}
	if tt.blueprintRef {
		executor.group.BlueprintID = blueprintID
		executor.persistentServer.BlueprintID = blueprintID
	}
	switch tt.target {
	case manualWorkflowTestTargetGroup:
		executor.server.ServerGroupID = groupID
	case manualWorkflowTestTargetPersistent:
		executor.server.PersistentServerID = persistentServerID
	case manualWorkflowTestTargetNone:
	}

	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(networkID.String())
	require.NoError(t, err)
	dispatcher := &recordingManualWorkflowDispatcher{calls: &executor.calls}
	return executor, dispatcher, NewManualWorkflowService(dispatcher), scope
}

func (e *manualWorkflowTestExecutor) Exec(
	context.Context,
	string,
	...interface{},
) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (e *manualWorkflowTestExecutor) Query(
	_ context.Context,
	query string,
	_ ...interface{},
) (pgx.Rows, error) {
	operation := manualWorkflowQueryOperation(query)
	e.calls = append(e.calls, operation)
	if err := e.nextQueryError(operation); err != nil {
		return nil, err
	}

	switch operation {
	case "group_plugins":
		return newManualWorkflowTestRows(func(destinations ...interface{}) {
			scanManualWorkflowGroupPlugin(destinations, e.groupPlugin)
		}), nil
	case "persistent_plugins":
		return newManualWorkflowTestRows(func(destinations ...interface{}) {
			scanManualWorkflowPersistentPlugin(destinations, e.persistentPlugin)
		}), nil
	case "group_servers":
		return newManualWorkflowServerRows(e.servers), nil
	case "persistent_servers":
		return newManualWorkflowPersistentInstanceRows(e.servers), nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func (e *manualWorkflowTestExecutor) QueryRow(
	_ context.Context,
	query string,
	_ ...interface{},
) pgx.Row {
	operation := manualWorkflowQueryOperation(query)
	e.calls = append(e.calls, operation)
	if err := e.rowErrors[operation]; err != nil {
		return manualWorkflowTestRow{err: err}
	}

	switch operation {
	case "server":
		return manualWorkflowTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServer(destinations, e.server)
		}}
	case "group":
		return manualWorkflowTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServerGroup(destinations, e.group)
		}}
	case "persistent":
		return manualWorkflowTestRow{scan: func(destinations ...interface{}) {
			scanManualWorkflowPersistentServer(destinations, e.persistentServer)
		}}
	case "blueprint":
		if !e.blueprintExists {
			return manualWorkflowTestRow{err: pgx.ErrNoRows}
		}
		return manualWorkflowTestRow{scan: func(destinations ...interface{}) {
			scanManualWorkflowBlueprint(destinations, e.blueprint)
		}}
	default:
		return manualWorkflowTestRow{err: fmt.Errorf("unexpected query: %s", query)}
	}
}

func (e *manualWorkflowTestExecutor) nextQueryError(operation string) error {
	index := e.queryCounts[operation]
	e.queryCounts[operation] = index + 1
	errorsForOperation := e.queryErrors[operation]
	if index >= len(errorsForOperation) {
		return nil
	}
	return errorsForOperation[index]
}

func manualWorkflowQueryOperation(query string) string {
	switch {
	case strings.Contains(query, "-- name: GetServerByUniqueIdAndNetwork "):
		return "server"
	case strings.Contains(query, "-- name: GetServerGroupByIDAndNetwork "):
		return "group"
	case strings.Contains(query, "-- name: GetPersistentServerByUniqueIdAndNetwork "):
		return "persistent"
	case strings.Contains(query, "-- name: GetBlueprintByIDAndNetwork "):
		return "blueprint"
	case strings.Contains(query, "-- name: GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork "):
		return "group_plugins"
	case strings.Contains(query, "-- name: GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork "):
		return "persistent_plugins"
	case strings.Contains(query, "-- name: GetServersForServerGroupByNetwork "):
		return "group_servers"
	case strings.Contains(query, "-- name: ListServersWithFilters "):
		return "persistent_servers"
	default:
		return "unexpected"
	}
}

type manualWorkflowTestRow struct {
	err  error
	scan func(...interface{})
}

func (r manualWorkflowTestRow) Scan(destinations ...interface{}) error {
	if r.err != nil {
		return r.err
	}
	r.scan(destinations...)
	return nil
}

type manualWorkflowTestRows struct {
	scans   []func(...interface{})
	current int
	closed  bool
}

func newManualWorkflowTestRows(scans ...func(...interface{})) *manualWorkflowTestRows {
	return &manualWorkflowTestRows{scans: scans, current: -1}
}

func newManualWorkflowServerRows(servers []db.Server) *manualWorkflowTestRows {
	scans := make([]func(...interface{}), 0, len(servers))
	for _, serverRecord := range servers {
		serverCopy := serverRecord
		scans = append(scans, func(destinations ...interface{}) {
			scanStopPreflightServer(destinations, serverCopy)
		})
	}
	return newManualWorkflowTestRows(scans...)
}

func (r *manualWorkflowTestRows) Close() {
	r.closed = true
}

func (r *manualWorkflowTestRows) Err() error {
	return nil
}

func (r *manualWorkflowTestRows) CommandTag() pgconn.CommandTag {
	return pgconn.CommandTag{}
}

func (r *manualWorkflowTestRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}

func (r *manualWorkflowTestRows) Next() bool {
	if r.closed || r.current+1 >= len(r.scans) {
		r.Close()
		return false
	}
	r.current++
	return true
}

func (r *manualWorkflowTestRows) Scan(destinations ...interface{}) error {
	r.scans[r.current](destinations...)
	return nil
}

func (r *manualWorkflowTestRows) Values() ([]interface{}, error) {
	return nil, errors.New("unexpected Values call")
}

func (r *manualWorkflowTestRows) RawValues() [][]byte {
	return nil
}

func (r *manualWorkflowTestRows) Conn() *pgx.Conn {
	return nil
}

func (r *manualWorkflowTestRows) TypeMap() *pgtype.Map {
	return nil
}

func scanManualWorkflowPersistentServer(destinations []interface{}, persistentServer db.PersistentServer) {
	*destinations[0].(*pgtype.UUID) = persistentServer.ID
	*destinations[1].(*pgtype.UUID) = persistentServer.McNetworkID
	*destinations[2].(*string) = persistentServer.Name
	*destinations[3].(*string) = persistentServer.Type
	*destinations[4].(*int32) = persistentServer.MinMemory
	*destinations[5].(*int32) = persistentServer.MaxMemory
	*destinations[6].(*int32) = persistentServer.MaxPlayers
	*destinations[7].(*[]string) = persistentServer.Tags
	*destinations[8].(*[]byte) = persistentServer.Properties
	*destinations[9].(*pgtype.UUID) = persistentServer.ServerhostID
	*destinations[10].(*[]byte) = persistentServer.WorkflowsConfig
	*destinations[11].(*string) = persistentServer.SourceType
	*destinations[12].(*pgtype.UUID) = persistentServer.BlueprintID
	*destinations[13].(*pgtype.Text) = persistentServer.Image
	*destinations[14].(*bool) = persistentServer.Active
	*destinations[15].(*pgtype.Timestamptz) = persistentServer.CreatedAt
	*destinations[16].(*pgtype.Timestamptz) = persistentServer.UpdatedAt
	*destinations[17].(*int32) = persistentServer.Priority
}

func scanManualWorkflowBlueprint(destinations []interface{}, blueprint db.Blueprint) {
	*destinations[0].(*pgtype.UUID) = blueprint.ID
	*destinations[1].(*pgtype.UUID) = blueprint.McNetworkID
	*destinations[2].(*string) = blueprint.Name
	*destinations[3].(*string) = blueprint.Configurator
	*destinations[4].(*string) = blueprint.MinecraftVersion
	*destinations[5].(*string) = blueprint.ServerUrl
	*destinations[6].(*string) = blueprint.ServerSoftware
	*destinations[7].(*string) = blueprint.SoftwareVersion
	*destinations[8].(*[]byte) = blueprint.RuntimeConfig
	*destinations[9].(*[]string) = blueprint.WorkflowSteps
	*destinations[10].(*pgtype.Timestamptz) = blueprint.CreatedAt
	*destinations[11].(*pgtype.Timestamptz) = blueprint.UpdatedAt
}

func scanManualWorkflowGroupPlugin(
	destinations []interface{},
	plugin db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow,
) {
	*destinations[0].(*pgtype.UUID) = plugin.ID
	*destinations[1].(*pgtype.UUID) = plugin.McNetworkID
	*destinations[2].(*pgtype.UUID) = plugin.PluginID
	*destinations[3].(*pgtype.UUID) = plugin.ServerGroupID
	*destinations[4].(*pgtype.UUID) = plugin.PersistentServerID
	*destinations[5].(*pgtype.Text) = plugin.Version
	*destinations[6].(*bool) = plugin.Required
	*destinations[7].(*pgtype.Timestamptz) = plugin.CreatedAt
	*destinations[8].(*pgtype.Timestamptz) = plugin.UpdatedAt
	*destinations[9].(*string) = plugin.PluginName
	*destinations[10].(*string) = plugin.SourceType
	*destinations[11].(*string) = plugin.SourceValue
}

func scanManualWorkflowPersistentPlugin(
	destinations []interface{},
	plugin db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow,
) {
	*destinations[0].(*pgtype.UUID) = plugin.ID
	*destinations[1].(*pgtype.UUID) = plugin.McNetworkID
	*destinations[2].(*pgtype.UUID) = plugin.PluginID
	*destinations[3].(*pgtype.UUID) = plugin.ServerGroupID
	*destinations[4].(*pgtype.UUID) = plugin.PersistentServerID
	*destinations[5].(*pgtype.Text) = plugin.Version
	*destinations[6].(*bool) = plugin.Required
	*destinations[7].(*pgtype.Timestamptz) = plugin.CreatedAt
	*destinations[8].(*pgtype.Timestamptz) = plugin.UpdatedAt
	*destinations[9].(*string) = plugin.PluginName
	*destinations[10].(*string) = plugin.SourceType
	*destinations[11].(*string) = plugin.SourceValue
}

type recordingManualWorkflowDispatcher struct {
	calls    *[]string
	requests []ManualWorkflowDispatchRequest
}

func (d *recordingManualWorkflowDispatcher) DispatchManualWorkflowRequests(
	_ context.Context,
	_ string,
	requests []ManualWorkflowDispatchRequest,
) []ManualWorkflowDispatchOutcome {
	*d.calls = append(*d.calls, "dispatch")
	d.requests = append(d.requests, requests...)
	outcomes := make([]ManualWorkflowDispatchOutcome, 0, len(requests))
	for _, request := range requests {
		outcomes = append(outcomes, ManualWorkflowDispatchOutcome{
			ServerID: request.ServerID,
			Accepted: true,
			Success:  true,
		})
	}
	return outcomes
}
