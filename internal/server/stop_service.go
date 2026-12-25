package server

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"errors"
	"fmt"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// StopRequestDispatcher sends stop requests to serverhosts.
type StopRequestDispatcher interface {
	DispatchStopRequests(ctx context.Context, networkID string, serverIDs []string)
}

// StopService transitions servers to stopping and dispatches their stop requests.
type StopService struct {
	stopDispatcher StopRequestDispatcher
	metadataStore  cache.MetadataStore
	publisher      *events.EventPublisher
}

// NewStopService creates a server stop service.
func NewStopService(
	stopDispatcher StopRequestDispatcher,
	metadataStore cache.MetadataStore,
	publisher *events.EventPublisher,
) *StopService {
	return &StopService{
		stopDispatcher: stopDispatcher,
		metadataStore:  metadataStore,
		publisher:      publisher,
	}
}

// StopServersResult groups server IDs by the outcome of a stop operation.
type StopServersResult struct {
	StoppedServerIDs        []string
	AlreadyStoppedServerIDs []string
	NotFoundServerIDs       []string
}

type stopServerPlan struct {
	serverID       string
	serverUUID     pgtype.UUID
	server         db.Server
	configs        *Configs
	eventNetworkID string
	oldState       controllerv2.ServerState
}

// StopTransition changes the server state in the database. Only a successful
// transition allows the stop service to publish the change and send the command.
type StopTransition interface {
	transitionToStopping(ctx context.Context, queries dbscope.NetworkQueries, server db.Server) (bool, error)
}

// StopAcceptance lets a caller accept a stop atomically with the server's
// transition to STOPPING, for example to record an audit event that exists
// exactly when the server stops.
type StopAcceptance struct {
	// InTransaction runs fn in a database transaction scoped to the stop's
	// network, committing only when fn returns nil.
	InTransaction func(ctx context.Context, fn func(dbscope.NetworkQueries) error) error
	// Accept runs in that transaction right after the server transitioned to
	// STOPPING, and only then. Its error rolls the transition back, nothing
	// is published or dispatched, and StopServer returns an error that wraps
	// it.
	Accept func(queries dbscope.NetworkQueries, server db.Server) error
}

// StopServer requests one stop. A nil transition uses the ordinary state check.
func (m *StopService) StopServer(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverID string,
	transition StopTransition,
) error {
	result, err := m.stopServers(ctx, scope, []string{serverID}, transition)
	if err != nil {
		return err
	}

	if len(result.NotFoundServerIDs) == 1 {
		return fmt.Errorf("%w", ErrServerNotFound)
	}
	if len(result.AlreadyStoppedServerIDs) == 1 {
		return fmt.Errorf("%w", ErrServerAlreadyStopped)
	}
	return nil
}

// StopServers requests that each identified running server stop.
func (m *StopService) StopServers(ctx context.Context, scope networkscope.NetworkScope, serverIDs []string) (StopServersResult, error) {
	return m.stopServers(ctx, scope, serverIDs, nil)
}

func (m *StopService) stopServers(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverIDs []string,
	transition StopTransition,
) (StopServersResult, error) {
	networkID, err := networkIDFromScope(scope)
	if err != nil {
		return StopServersResult{}, err
	}

	serverUUIDs, deduplicatedServerIDs, err := parseAndDeduplicateServerIDs(serverIDs)
	if err != nil {
		return StopServersResult{}, err
	}

	result, plans, err := m.preflightStopServers(ctx, scope, serverUUIDs, deduplicatedServerIDs)
	if err != nil {
		return StopServersResult{}, err
	}

	defer func() {
		if len(result.StoppedServerIDs) == 0 {
			return
		}
		dispatchCtx := detachedContext(ctx)
		m.stopDispatcher.DispatchStopRequests(dispatchCtx, networkID, result.StoppedServerIDs)
	}()

	for i := range plans {
		plan := &plans[i]
		transitioned, updateErr := transitionServerToStopping(ctx, scope, plan, transition)
		if updateErr != nil {
			return StopServersResult{}, fmt.Errorf("update server state: %w", updateErr)
		}
		if !transitioned {
			result.AlreadyStoppedServerIDs = append(result.AlreadyStoppedServerIDs, plan.serverID)
			continue
		}

		if m.publisher != nil && plan.configs != nil {
			m.publisher.ServerStateChanged(
				plan.eventNetworkID,
				&plan.server,
				plan.configs.Base,
				plan.configs.Group,
				plan.configs.Persistent,
				plan.oldState,
				controllerv2.ServerState_SERVER_STATE_STOPPING,
			)
		}

		_ = m.metadataStore.DeleteServerMetadata(ctx, plan.serverID)
		result.StoppedServerIDs = append(result.StoppedServerIDs, plan.serverID)
	}

	result.AlreadyStoppedServerIDs = orderServerIDsByRequest(
		result.AlreadyStoppedServerIDs,
		deduplicatedServerIDs,
	)
	return result, nil
}

func transitionServerToStopping(ctx context.Context, scope networkscope.NetworkScope, plan *stopServerPlan, transition StopTransition) (bool, error) {
	if transition == nil {
		return scope.Queries().TransitionServerToStopping(ctx, plan.serverUUID)
	}
	return transition.transitionToStopping(ctx, scope.Queries(), plan.server)
}

func (acceptance *StopAcceptance) transitionToStopping(ctx context.Context, queries dbscope.NetworkQueries, server db.Server) (bool, error) {
	if acceptance == nil {
		return queries.TransitionServerToStopping(ctx, server.ID)
	}

	var transitioned bool
	err := acceptance.InTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		var err error
		// No cache I/O while the transaction holds the row lock: a slow cache
		// would hold up concurrent writers to this server.
		transitioned, err = queries.TransitionServerToStoppingWithoutCacheInvalidation(ctx, server.ID)
		if err != nil || !transitioned {
			return err
		}
		return acceptance.Accept(queries, server)
	})
	if err != nil {
		return false, err
	}
	queries.InvalidateServerStatusSnapshot(ctx, server.ID)
	return transitioned, nil
}

func (m *StopService) preflightStopServers(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverUUIDs []pgtype.UUID,
	serverIDs []string,
) (StopServersResult, []stopServerPlan, error) {
	result := StopServersResult{
		StoppedServerIDs:        make([]string, 0, len(serverIDs)),
		AlreadyStoppedServerIDs: make([]string, 0),
		NotFoundServerIDs:       make([]string, 0),
	}
	plans := make([]stopServerPlan, 0, len(serverUUIDs))
	for i, serverUUID := range serverUUIDs {
		serverID := serverIDs[i]

		server, getErr := scope.Queries().GetServer(ctx, serverUUID)
		if getErr != nil {
			if errors.Is(getErr, pgx.ErrNoRows) {
				result.NotFoundServerIDs = append(result.NotFoundServerIDs, serverID)
				continue
			}
			return StopServersResult{}, nil, fmt.Errorf("get server: %w", getErr)
		}

		if server.State == util.ServerStateStopping ||
			server.State == util.ServerStateCleanup ||
			server.State == util.ServerStateStopped {
			result.AlreadyStoppedServerIDs = append(result.AlreadyStoppedServerIDs, serverID)
			continue
		}

		var configs *Configs
		if m.publisher != nil {
			var configErr error
			configs, configErr = FetchConfigs(ctx, scope.Queries(), &server)
			if configErr != nil {
				return StopServersResult{}, nil, fmt.Errorf("fetch server configs: %w", configErr)
			}
		}

		plans = append(plans, stopServerPlan{
			serverID:       serverID,
			serverUUID:     serverUUID,
			server:         server,
			configs:        configs,
			eventNetworkID: server.McNetworkID.String(),
			oldState:       ConvertStateStringToProto(server.State),
		})
	}

	return result, plans, nil
}

func networkIDFromScope(scope networkscope.NetworkScope) (string, error) {
	networkID := scope.NetworkID()
	if networkID == "" {
		return "", fmt.Errorf("%w", ErrInvalidNetworkID)
	}
	return networkID, nil
}

func parseAndDeduplicateServerIDs(serverIDs []string) ([]pgtype.UUID, []string, error) {
	seen := make(map[string]struct{}, len(serverIDs))
	uuids := make([]pgtype.UUID, 0, len(serverIDs))
	uniqueIDs := make([]string, 0, len(serverIDs))

	for _, serverID := range serverIDs {
		if _, exists := seen[serverID]; exists {
			continue
		}
		seen[serverID] = struct{}{}

		var serverUUID pgtype.UUID
		if err := serverUUID.Scan(serverID); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidServerID, err)
		}
		uuids = append(uuids, serverUUID)
		uniqueIDs = append(uniqueIDs, serverID)
	}

	return uuids, uniqueIDs, nil
}

func orderServerIDsByRequest(serverIDs, requestOrder []string) []string {
	if len(serverIDs) < 2 {
		return serverIDs
	}

	included := make(map[string]struct{}, len(serverIDs))
	for _, serverID := range serverIDs {
		included[serverID] = struct{}{}
	}

	ordered := make([]string, 0, len(serverIDs))
	for _, serverID := range requestOrder {
		if _, exists := included[serverID]; exists {
			ordered = append(ordered, serverID)
		}
	}
	return ordered
}

func detachedContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}
