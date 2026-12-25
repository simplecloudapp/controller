package server

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/pgutil"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	manualWorkflowScopeServer           = pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER
	manualWorkflowScopeServerGroup      = pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP
	manualWorkflowScopePersistentServer = pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_PERSISTENT_SERVER
)

type manualWorkflowTargetKind int

const (
	manualWorkflowTargetUnknown manualWorkflowTargetKind = iota
	manualWorkflowTargetServerGroup
	manualWorkflowTargetPersistentServer
)

type manualWorkflowTarget struct {
	kind manualWorkflowTargetKind
	id   pgtype.UUID
}

// ManualWorkflowDispatcher sends manual workflow requests to serverhosts.
type ManualWorkflowDispatcher interface {
	DispatchManualWorkflowRequests(
		ctx context.Context,
		networkID string,
		requests []ManualWorkflowDispatchRequest,
	) []ManualWorkflowDispatchOutcome
}

// ManualWorkflowDispatchRequest describes one manual workflow invocation.
type ManualWorkflowDispatchRequest struct {
	ServerID     string
	ServerhostID string
	WorkflowID   string
	Scope        pb.ManualWorkflowScope
	StartRequest *pb.StartServerRequest
}

// ManualWorkflowDispatchOutcome records the serverhost response to a workflow request.
type ManualWorkflowDispatchOutcome struct {
	ServerID     string
	Accepted     bool
	Success      bool
	DurationMs   int64
	ErrorMessage string
}

// ManualWorkflowExecutionFailure describes a failed server workflow execution.
type ManualWorkflowExecutionFailure struct {
	ServerID     string
	ErrorMessage string
}

// ManualWorkflowExecutionResult summarizes a manual workflow operation across servers.
type ManualWorkflowExecutionResult struct {
	TotalServers       int
	SucceededServerIDs []string
	FailedServers      []ManualWorkflowExecutionFailure
	SkippedServerIDs   []string
}

// ManualWorkflowService validates and dispatches manually triggered workflows.
type ManualWorkflowService struct {
	dispatcher ManualWorkflowDispatcher
}

// NewManualWorkflowService creates a service backed by the supplied dispatcher.
func NewManualWorkflowService(dispatcher ManualWorkflowDispatcher) *ManualWorkflowService {
	return &ManualWorkflowService{
		dispatcher: dispatcher,
	}
}

// ExecuteForServer runs a configured manual workflow for one server.
//
// accept, when not nil, is called with the server once the request is valid
// and just before the workflow request is dispatched. If it returns an error,
// nothing is dispatched and the error is returned.
func (s *ManualWorkflowService) ExecuteForServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverID string,
	workflowID string,
	accept func(db.Server) error,
) (ManualWorkflowExecutionResult, error) {
	normalizedWorkflowID, err := normalizeWorkflowID(workflowID)
	if err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	serverUUIDs, _, err := parseAndDeduplicateServerIDs([]string{serverID})
	if err != nil || len(serverUUIDs) != 1 {
		return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrInvalidServerID)
	}

	serverRecord, err := scope.Queries().GetServer(ctx, serverUUIDs[0])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrServerNotFound)
		}
		return ManualWorkflowExecutionResult{}, fmt.Errorf("get server: %w", err)
	}

	request, err := s.buildDispatchRequestForServer(ctx, scope, &serverRecord, normalizedWorkflowID, manualWorkflowScopeServer)
	if err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	if s.dispatcher == nil {
		return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrWorkflowDispatchFailed)
	}

	result := ManualWorkflowExecutionResult{
		TotalServers:       1,
		SucceededServerIDs: make([]string, 0, 1),
		FailedServers:      make([]ManualWorkflowExecutionFailure, 0, 1),
		SkippedServerIDs:   make([]string, 0),
	}

	if accept != nil {
		if err := accept(serverRecord); err != nil {
			return ManualWorkflowExecutionResult{}, err
		}
	}
	outcomes := s.dispatcher.DispatchManualWorkflowRequests(
		detachedContext(ctx),
		scope.NetworkID(),
		[]ManualWorkflowDispatchRequest{request},
	)
	s.applyDispatchOutcomes([]ManualWorkflowDispatchRequest{request}, outcomes, &result)

	return result, nil
}

// ExecuteForServerGroup runs a configured manual workflow on eligible servers in a group.
//
// accept, when not nil, is called with the group once the request is valid and
// just before any workflow request is dispatched, including when no server is
// eligible. If it returns an error, nothing is dispatched and the error is
// returned.
func (s *ManualWorkflowService) ExecuteForServerGroup(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverGroupID string,
	workflowID string,
	accept func(db.ServerGroup) error,
) (ManualWorkflowExecutionResult, error) {
	normalizedWorkflowID, err := normalizeWorkflowID(workflowID)
	if err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	var serverGroupUUID pgtype.UUID
	if err := serverGroupUUID.Scan(serverGroupID); err != nil {
		return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrInvalidServerGroupID)
	}

	group, err := scope.Queries().GetServerGroup(ctx, serverGroupUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrServerGroupNotFound)
		}
		return ManualWorkflowExecutionResult{}, fmt.Errorf("get server group: %w", err)
	}

	if err := validateManualWorkflowConfig(
		group.WorkflowsConfig,
		normalizedWorkflowID,
		"server group",
	); err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	servers, err := scope.Queries().GetServersForServerGroup(ctx, group.ID)
	if err != nil {
		return ManualWorkflowExecutionResult{}, fmt.Errorf("get servers for server group: %w", err)
	}
	result, eligibleServers := prepareManualWorkflowBatch(servers)

	var dispatchRequests []ManualWorkflowDispatchRequest
	if len(eligibleServers) > 0 {
		groupPluginAssignments, err := scope.Queries().GetPluginAssignmentsForServerGroup(ctx, group.ID)
		if err != nil {
			return ManualWorkflowExecutionResult{}, fmt.Errorf("get plugins for server group: %w", err)
		}

		dispatchRequests = buildManualWorkflowDispatchRequests(eligibleServers, &result, func(
			serverRecord *db.Server,
		) (ManualWorkflowDispatchRequest, error) {
			return s.buildDispatchRequestForGroupServer(
				ctx,
				scope,
				serverRecord,
				&group,
				groupPluginAssignments,
				normalizedWorkflowID,
				manualWorkflowScopeServerGroup,
			)
		})
	}
	if accept != nil {
		if err := accept(group); err != nil {
			return ManualWorkflowExecutionResult{}, err
		}
	}
	if err := s.dispatchManualWorkflowRequests(ctx, scope, dispatchRequests, &result); err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	return result, nil
}

// ExecuteForPersistentServer runs a configured manual workflow on eligible instances of a persistent server.
//
// accept, when not nil, is called with the persistent server once the request
// is valid and just before any workflow request is dispatched, including when
// no instance is eligible. If it returns an error, nothing is dispatched and
// the error is returned.
func (s *ManualWorkflowService) ExecuteForPersistentServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	persistentServerID string,
	workflowID string,
	accept func(db.PersistentServer) error,
) (ManualWorkflowExecutionResult, error) {
	normalizedWorkflowID, err := normalizeWorkflowID(workflowID)
	if err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	var persistentServerUUID pgtype.UUID
	if err := persistentServerUUID.Scan(persistentServerID); err != nil {
		return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrInvalidPersistentServerID)
	}

	persistentServer, err := scope.Queries().GetPersistentServer(ctx, persistentServerUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ManualWorkflowExecutionResult{}, fmt.Errorf("%w", ErrPersistentServerNotFound)
		}
		return ManualWorkflowExecutionResult{}, fmt.Errorf("get persistent server: %w", err)
	}

	if err := validateManualWorkflowConfig(
		persistentServer.WorkflowsConfig,
		normalizedWorkflowID,
		"persistent server",
	); err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	servers, err := s.getServersForPersistentServer(ctx, scope, persistentServer.ID)
	if err != nil {
		return ManualWorkflowExecutionResult{}, err
	}
	result, eligibleServers := prepareManualWorkflowBatch(servers)

	var dispatchRequests []ManualWorkflowDispatchRequest
	if len(eligibleServers) > 0 {
		persistentPluginAssignments, err := scope.Queries().GetPluginAssignmentsForPersistentServer(ctx, persistentServer.ID)
		if err != nil {
			return ManualWorkflowExecutionResult{}, fmt.Errorf("get plugins for persistent server: %w", err)
		}

		dispatchRequests = buildManualWorkflowDispatchRequests(eligibleServers, &result, func(
			serverRecord *db.Server,
		) (ManualWorkflowDispatchRequest, error) {
			return s.buildDispatchRequestForPersistentServer(
				ctx,
				scope,
				serverRecord,
				&persistentServer,
				persistentPluginAssignments,
				normalizedWorkflowID,
				manualWorkflowScopePersistentServer,
			)
		})
	}
	if accept != nil {
		if err := accept(persistentServer); err != nil {
			return ManualWorkflowExecutionResult{}, err
		}
	}
	if err := s.dispatchManualWorkflowRequests(ctx, scope, dispatchRequests, &result); err != nil {
		return ManualWorkflowExecutionResult{}, err
	}

	return result, nil
}

func resolveManualWorkflowTarget(
	serverGroupID pgtype.UUID,
	persistentServerID pgtype.UUID,
) (manualWorkflowTarget, error) {
	if serverGroupID.Valid {
		return manualWorkflowTarget{
			kind: manualWorkflowTargetServerGroup,
			id:   serverGroupID,
		}, nil
	}
	if persistentServerID.Valid {
		return manualWorkflowTarget{
			kind: manualWorkflowTargetPersistentServer,
			id:   persistentServerID,
		}, nil
	}
	return manualWorkflowTarget{}, fmt.Errorf("%w", ErrServerOwnership)
}

func validateManualWorkflowServer(serverRecord *db.Server) error {
	if !isManualWorkflowStateEligible(serverRecord.State) {
		return fmt.Errorf("%w", ErrServerNotRunning)
	}
	if !serverRecord.ServerhostID.Valid {
		return fmt.Errorf("%w", ErrServerNotAssigned)
	}
	return nil
}

func validateManualWorkflowConfig(rawConfig []byte, workflowID string, targetName string) error {
	allowed, err := workflowAllowedForManual(rawConfig, workflowID)
	if err != nil {
		return fmt.Errorf("decode %s workflows config: %w", targetName, err)
	}
	if !allowed {
		return fmt.Errorf("%w", ErrWorkflowNotConfigured)
	}
	return nil
}

func prepareManualWorkflowBatch(
	servers []db.Server,
) (ManualWorkflowExecutionResult, []*db.Server) {
	result := ManualWorkflowExecutionResult{
		TotalServers:       len(servers),
		SucceededServerIDs: make([]string, 0, len(servers)),
		FailedServers:      make([]ManualWorkflowExecutionFailure, 0),
		SkippedServerIDs:   make([]string, 0),
	}
	eligibleServers := make([]*db.Server, 0, len(servers))
	for i := range servers {
		serverRecord := &servers[i]
		if validateManualWorkflowServer(serverRecord) != nil {
			result.SkippedServerIDs = append(result.SkippedServerIDs, serverRecord.ID.String())
			continue
		}
		eligibleServers = append(eligibleServers, serverRecord)
	}
	return result, eligibleServers
}

func buildManualWorkflowDispatchRequests(
	servers []*db.Server,
	result *ManualWorkflowExecutionResult,
	build func(*db.Server) (ManualWorkflowDispatchRequest, error),
) []ManualWorkflowDispatchRequest {
	dispatchRequests := make([]ManualWorkflowDispatchRequest, 0, len(servers))
	for _, serverRecord := range servers {
		request, err := build(serverRecord)
		if err != nil {
			result.FailedServers = append(result.FailedServers, ManualWorkflowExecutionFailure{
				ServerID:     serverRecord.ID.String(),
				ErrorMessage: manualWorkflowOutcomeErrorMessage(err.Error()),
			})
			continue
		}
		dispatchRequests = append(dispatchRequests, request)
	}
	return dispatchRequests
}

func (s *ManualWorkflowService) dispatchManualWorkflowRequests(
	ctx context.Context,
	scope networkscope.NetworkScope,
	requests []ManualWorkflowDispatchRequest,
	result *ManualWorkflowExecutionResult,
) error {
	if len(requests) == 0 {
		return nil
	}
	if s.dispatcher == nil {
		return fmt.Errorf("%w", ErrWorkflowDispatchFailed)
	}

	outcomes := s.dispatcher.DispatchManualWorkflowRequests(detachedContext(ctx), scope.NetworkID(), requests)
	s.applyDispatchOutcomes(requests, outcomes, result)
	return nil
}

func (s *ManualWorkflowService) getServersForPersistentServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	persistentServerID pgtype.UUID,
) ([]db.Server, error) {
	rows, err := scope.Queries().ListServersWithFilters(ctx, db.ListServersWithFiltersParams{
		PersistentServerIds: []pgtype.UUID{persistentServerID},
		SortBy:              "numerical_id",
		SortOrder:           "asc",
		AllowAll:            true,
	})
	if err != nil {
		return nil, fmt.Errorf("list servers for persistent server: %w", err)
	}

	servers := make([]db.Server, 0, len(rows))
	for _, row := range rows {
		servers = append(servers, db.Server{
			ID:                 row.ID,
			McNetworkID:        row.McNetworkID,
			ServerGroupID:      row.ServerGroupID,
			PersistentServerID: row.PersistentServerID,
			ServerhostID:       row.ServerhostID,
			NumericalID:        row.NumericalID,
			Ip:                 row.Ip,
			Port:               row.Port,
			MinMemory:          row.MinMemory,
			MaxMemory:          row.MaxMemory,
			MaxPlayers:         row.MaxPlayers,
			Properties:         row.Properties,
			State:              row.State,
			CreatedAt:          row.CreatedAt,
			UpdatedAt:          row.UpdatedAt,
		})
	}

	return servers, nil
}

func (s *ManualWorkflowService) buildDispatchRequestForServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverRecord *db.Server,
	workflowID string,
	dispatchScope pb.ManualWorkflowScope,
) (ManualWorkflowDispatchRequest, error) {
	if err := validateManualWorkflowServer(serverRecord); err != nil {
		return ManualWorkflowDispatchRequest{}, err
	}

	target, err := resolveManualWorkflowTarget(serverRecord.ServerGroupID, serverRecord.PersistentServerID)
	if err != nil {
		return ManualWorkflowDispatchRequest{}, err
	}

	switch target.kind {
	case manualWorkflowTargetServerGroup:
		return s.buildDispatchRequestForServerGroupTarget(
			ctx,
			scope,
			serverRecord,
			target.id,
			workflowID,
			dispatchScope,
		)
	case manualWorkflowTargetPersistentServer:
		return s.buildDispatchRequestForPersistentServerTarget(
			ctx,
			scope,
			serverRecord,
			target.id,
			workflowID,
			dispatchScope,
		)
	default:
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("%w", ErrServerOwnership)
	}
}

func (s *ManualWorkflowService) buildDispatchRequestForServerGroupTarget(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverRecord *db.Server,
	serverGroupID pgtype.UUID,
	workflowID string,
	dispatchScope pb.ManualWorkflowScope,
) (ManualWorkflowDispatchRequest, error) {
	group, err := scope.Queries().GetServerGroup(ctx, serverGroupID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ManualWorkflowDispatchRequest{}, fmt.Errorf("%w", ErrServerGroupNotFound)
		}
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("get server group: %w", err)
	}

	if err := validateManualWorkflowConfig(group.WorkflowsConfig, workflowID, "server group"); err != nil {
		return ManualWorkflowDispatchRequest{}, err
	}

	groupPlugins, err := scope.Queries().GetPluginAssignmentsForServerGroup(ctx, group.ID)
	if err != nil {
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("get plugins for server group: %w", err)
	}
	return s.buildDispatchRequestForGroupServer(
		ctx,
		scope,
		serverRecord,
		&group,
		groupPlugins,
		workflowID,
		dispatchScope,
	)
}

func (s *ManualWorkflowService) buildDispatchRequestForPersistentServerTarget(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverRecord *db.Server,
	persistentServerID pgtype.UUID,
	workflowID string,
	dispatchScope pb.ManualWorkflowScope,
) (ManualWorkflowDispatchRequest, error) {
	persistentServer, err := scope.Queries().GetPersistentServer(ctx, persistentServerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ManualWorkflowDispatchRequest{}, fmt.Errorf("%w", ErrPersistentServerNotFound)
		}
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("get persistent server: %w", err)
	}

	if err := validateManualWorkflowConfig(
		persistentServer.WorkflowsConfig,
		workflowID,
		"persistent server",
	); err != nil {
		return ManualWorkflowDispatchRequest{}, err
	}

	persistentPlugins, err := scope.Queries().GetPluginAssignmentsForPersistentServer(ctx, persistentServer.ID)
	if err != nil {
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("get plugins for persistent server: %w", err)
	}
	return s.buildDispatchRequestForPersistentServer(
		ctx,
		scope,
		serverRecord,
		&persistentServer,
		persistentPlugins,
		workflowID,
		dispatchScope,
	)
}

func (s *ManualWorkflowService) buildDispatchRequestForGroupServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverRecord *db.Server,
	group *db.ServerGroup,
	plugins []db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow,
	workflowID string,
	dispatchScope pb.ManualWorkflowScope,
) (ManualWorkflowDispatchRequest, error) {
	groupConfig, err := FetchAndConvertServerGroupConfig(ctx, scope.Queries(), serverRecord, group)
	if err != nil {
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("build server group config: %w", err)
	}

	groupConfig.BaseConfig.Plugins = mapGroupPlugins(plugins)

	request := &pb.StartServerRequest{
		McNetworkId: scope.NetworkID(),
		ServerId:    serverRecord.ID.String(),
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: groupConfig,
		},
		NumericalId: serverRecord.NumericalID,
		Properties:  groupConfig.BaseConfig.Properties,
	}

	return ManualWorkflowDispatchRequest{
		ServerID:     serverRecord.ID.String(),
		ServerhostID: serverRecord.ServerhostID.String(),
		WorkflowID:   workflowID,
		Scope:        dispatchScope,
		StartRequest: request,
	}, nil
}

func (s *ManualWorkflowService) buildDispatchRequestForPersistentServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverRecord *db.Server,
	persistentServer *db.PersistentServer,
	plugins []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow,
	workflowID string,
	dispatchScope pb.ManualWorkflowScope,
) (ManualWorkflowDispatchRequest, error) {
	persistentConfig, err := FetchAndConvertPersistentServerConfig(ctx, scope.Queries(), serverRecord, persistentServer)
	if err != nil {
		return ManualWorkflowDispatchRequest{}, fmt.Errorf("build persistent server config: %w", err)
	}
	persistentConfig.DeploymentHost = serverRecord.ServerhostID.String()

	persistentConfig.BaseConfig.Plugins = mapPersistentPlugins(plugins)

	request := &pb.StartServerRequest{
		McNetworkId: scope.NetworkID(),
		ServerId:    serverRecord.ID.String(),
		ServerConfig: &pb.StartServerRequest_PersistentServer{
			PersistentServer: persistentConfig,
		},
		NumericalId: serverRecord.NumericalID,
		Properties:  persistentConfig.BaseConfig.Properties,
	}

	return ManualWorkflowDispatchRequest{
		ServerID:     serverRecord.ID.String(),
		ServerhostID: serverRecord.ServerhostID.String(),
		WorkflowID:   workflowID,
		Scope:        dispatchScope,
		StartRequest: request,
	}, nil
}

func (s *ManualWorkflowService) applyDispatchOutcomes(
	requests []ManualWorkflowDispatchRequest,
	outcomes []ManualWorkflowDispatchOutcome,
	result *ManualWorkflowExecutionResult,
) {
	if result == nil {
		return
	}

	outcomeByServerID := make(map[string]ManualWorkflowDispatchOutcome, len(outcomes))
	for _, outcome := range outcomes {
		if outcome.ServerID == "" {
			continue
		}
		outcomeByServerID[outcome.ServerID] = outcome
	}

	for _, dispatchRequest := range requests {
		outcome, ok := outcomeByServerID[dispatchRequest.ServerID]
		if !ok {
			result.FailedServers = append(result.FailedServers, ManualWorkflowExecutionFailure{
				ServerID:     dispatchRequest.ServerID,
				ErrorMessage: "no acknowledgment received from serverhost",
			})
			continue
		}

		if outcome.Accepted && outcome.Success {
			result.SucceededServerIDs = append(result.SucceededServerIDs, dispatchRequest.ServerID)
			continue
		}

		result.FailedServers = append(result.FailedServers, ManualWorkflowExecutionFailure{
			ServerID:     dispatchRequest.ServerID,
			ErrorMessage: manualWorkflowOutcomeErrorMessage(outcome.ErrorMessage),
		})
	}
}

func manualWorkflowOutcomeErrorMessage(errorMessage string) string {
	trimmed := strings.TrimSpace(errorMessage)
	if trimmed == "" {
		return "workflow execution failed on serverhost"
	}
	return trimmed
}

func isManualWorkflowStateEligible(state string) bool {
	switch state {
	case util.ServerStateAvailable, util.ServerStateIngame, util.ServerStateStarting:
		return true
	default:
		return false
	}
}

func workflowAllowedForManual(rawConfig []byte, workflowID string) (bool, error) {
	if len(rawConfig) == 0 {
		return false, nil
	}

	var workflowsConfig models.WorkflowsConfig
	if err := json.Unmarshal(rawConfig, &workflowsConfig); err != nil {
		return false, err
	}

	for _, manualWorkflow := range workflowsConfig.Manual {
		if manualWorkflow == workflowID {
			return true, nil
		}
	}

	return false, nil
}

func normalizeWorkflowID(workflowID string) (string, error) {
	normalized := strings.TrimSpace(workflowID)
	if normalized == "" {
		return "", fmt.Errorf("%w", ErrInvalidWorkflowID)
	}
	if strings.ContainsAny(normalized, " \t\r\n*>") {
		return "", fmt.Errorf("%w", ErrInvalidWorkflowID)
	}
	return normalized, nil
}

func mapGroupPlugins(rows []db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow) []*pb.Plugin {
	plugins := make([]*pb.Plugin, 0, len(rows))
	for _, row := range rows {
		plugins = append(plugins, &pb.Plugin{
			Id:          row.PluginID.String(),
			Name:        row.PluginName,
			SourceType:  row.SourceType,
			SourceValue: row.SourceValue,
			Version:     pgutil.TextPtr(row.Version),
			Required:    row.Required,
		})
	}
	return plugins
}

func mapPersistentPlugins(rows []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow) []*pb.Plugin {
	plugins := make([]*pb.Plugin, 0, len(rows))
	for _, row := range rows {
		plugins = append(plugins, &pb.Plugin{
			Id:          row.PluginID.String(),
			Name:        row.PluginName,
			SourceType:  row.SourceType,
			SourceValue: row.SourceValue,
			Version:     pgutil.TextPtr(row.Version),
			Required:    row.Required,
		})
	}
	return plugins
}
