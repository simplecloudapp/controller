package player

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	networkutil "controller-v2/internal/network/util"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrServerNotFound and the related sentinel errors describe connect targets
// that do not exist.
var (
	ErrServerNotFound           = errors.New("server not found")
	ErrServerGroupNotFound      = errors.New("server group not found")
	ErrPersistentServerNotFound = errors.New("persistent server not found")
	// ErrAmbiguousServerName means a persistent server and a group server
	// share the name, such as persistent server "lobby-1" and server 1 of
	// group "lobby".
	ErrAmbiguousServerName = errors.New("ambiguous server name")
)

// ConnectTarget names where a player should be sent. Each target type
// resolves itself with the resolver's queries, so the caller never switches
// on the kind of target. The method is unexported, so only the target types
// of this package implement it.
type ConnectTarget interface {
	resolve(ctx context.Context, resolver ConnectResolver) (ConnectDestination, error)
}

// ServerTarget is one server.
type ServerTarget struct {
	ID pgtype.UUID
}

// ServerNameTarget is one server, by its cloud name: a persistent server's
// name, or "<group>-<numerical_id>".
type ServerNameTarget struct {
	Name string
}

// ServerGroupTarget is any connectable server of a group.
type ServerGroupTarget struct {
	ID            pgtype.UUID
	SelectionMode playerv2.ServerSelectionMode
}

// ServerGroupNameTarget is any connectable server of a group, by group name.
type ServerGroupNameTarget struct {
	Name          string
	SelectionMode playerv2.ServerSelectionMode
}

// PersistentServerTarget is the instance of a persistent server.
type PersistentServerTarget struct {
	ID pgtype.UUID
}

// connectTargetQueries is the part of dbscope.NetworkQueries the resolver
// reads, so tests can resolve targets without a database.
type connectTargetQueries interface {
	GetServerWithDetails(ctx context.Context, id pgtype.UUID) (db.GetServerWithDetailsByNetworkRow, error)
	GetServerGroup(ctx context.Context, id pgtype.UUID) (db.ServerGroup, error)
	GetServerGroupByName(ctx context.Context, name string) (db.ServerGroup, error)
	GetServersForServerGroup(ctx context.Context, serverGroupID pgtype.UUID) ([]db.Server, error)
	GetServerByGroupAndNumericalID(ctx context.Context, serverGroupID pgtype.UUID, numericalID int32) (db.Server, error)
	GetPersistentServer(ctx context.Context, id pgtype.UUID) (db.PersistentServer, error)
	GetPersistentServerByName(ctx context.Context, name string) (db.PersistentServer, error)
	GetServerForPersistentServer(ctx context.Context, persistentServerID pgtype.UUID) (db.Server, error)
}

// ConnectResolver turns connect targets into the connectable servers of one
// network (see isConnectableServer).
type ConnectResolver struct {
	queries      connectTargetQueries
	metricsStore cache.MetricsStore
	now          time.Time
}

// NewConnectResolver creates a resolver that reads servers through the
// network-scoped queries. Selection by player count uses the counts
// metricsStore holds as of now.
func NewConnectResolver(queries connectTargetQueries, metricsStore cache.MetricsStore, now time.Time) ConnectResolver {
	return ConnectResolver{
		queries:      queries,
		metricsStore: metricsStore,
		now:          now,
	}
}

// Resolve returns the connectable servers that target names. It fails with
// ErrServerNotFound, ErrServerGroupNotFound or ErrPersistentServerNotFound
// when the target does not exist, and with ErrAmbiguousServerName when a
// server name matches two servers. A target that exists but has no
// connectable server resolves to an empty destination.
func (r ConnectResolver) Resolve(ctx context.Context, target ConnectTarget) (ConnectDestination, error) {
	return target.resolve(ctx, r)
}

func (t ServerTarget) resolve(ctx context.Context, r ConnectResolver) (ConnectDestination, error) {
	server, err := r.queries.GetServerWithDetails(ctx, t.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectDestination{}, ErrServerNotFound
	}
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get server: %w", err)
	}
	return connectableServerDestination(server), nil
}

// resolve matches the name case-insensitively against persistent server
// names and against "<group>-<numerical_id>".
func (t ServerNameTarget) resolve(ctx context.Context, r ConnectResolver) (ConnectDestination, error) {
	persistentServer, persistentServerFound, err := r.findPersistentServerByName(ctx, t.Name)
	if err != nil {
		return ConnectDestination{}, err
	}
	groupServer, groupServerFound, err := r.findGroupServerByName(ctx, t.Name)
	if err != nil {
		return ConnectDestination{}, err
	}

	isAmbiguous := persistentServerFound && groupServerFound
	if isAmbiguous {
		return ConnectDestination{}, ErrAmbiguousServerName
	}
	if persistentServerFound {
		return r.resolvePersistentServer(ctx, persistentServer)
	}
	if groupServerFound {
		return connectableGroupServerDestination(groupServer), nil
	}
	return ConnectDestination{}, ErrServerNotFound
}

func (t ServerGroupTarget) resolve(ctx context.Context, r ConnectResolver) (ConnectDestination, error) {
	group, err := r.queries.GetServerGroup(ctx, t.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectDestination{}, ErrServerGroupNotFound
	}
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get server group: %w", err)
	}
	return r.resolveServerGroup(ctx, group, t.SelectionMode)
}

// resolve looks the group name up case-insensitively.
func (t ServerGroupNameTarget) resolve(ctx context.Context, r ConnectResolver) (ConnectDestination, error) {
	group, err := r.queries.GetServerGroupByName(ctx, t.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectDestination{}, ErrServerGroupNotFound
	}
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get server group by name: %w", err)
	}
	return r.resolveServerGroup(ctx, group, t.SelectionMode)
}

func (t PersistentServerTarget) resolve(ctx context.Context, r ConnectResolver) (ConnectDestination, error) {
	persistentServer, err := r.queries.GetPersistentServer(ctx, t.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectDestination{}, ErrPersistentServerNotFound
	}
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get persistent server: %w", err)
	}
	return r.resolvePersistentServer(ctx, persistentServer)
}

// groupServer is a server together with its group.
type groupServer struct {
	group  db.ServerGroup
	server db.Server
}

func (r ConnectResolver) findPersistentServerByName(ctx context.Context, name string) (db.PersistentServer, bool, error) {
	persistentServer, err := r.queries.GetPersistentServerByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.PersistentServer{}, false, nil
	}
	if err != nil {
		return db.PersistentServer{}, false, fmt.Errorf("get persistent server by name: %w", err)
	}
	return persistentServer, true, nil
}

func (r ConnectResolver) findGroupServerByName(ctx context.Context, name string) (groupServer, bool, error) {
	groupName, numericalID, isGroupServerName := networkutil.ParseGroupServerName(name)
	if !isGroupServerName {
		return groupServer{}, false, nil
	}

	group, err := r.queries.GetServerGroupByName(ctx, groupName)
	if errors.Is(err, pgx.ErrNoRows) {
		return groupServer{}, false, nil
	}
	if err != nil {
		return groupServer{}, false, fmt.Errorf("get server group by name: %w", err)
	}

	server, err := r.queries.GetServerByGroupAndNumericalID(ctx, group.ID, numericalID)
	if errors.Is(err, pgx.ErrNoRows) {
		return groupServer{}, false, nil
	}
	if err != nil {
		return groupServer{}, false, fmt.Errorf("get server by numerical ID: %w", err)
	}

	found := groupServer{group: group, server: server}
	return found, true, nil
}

func (r ConnectResolver) resolveServerGroup(
	ctx context.Context,
	group db.ServerGroup,
	selectionMode playerv2.ServerSelectionMode,
) (ConnectDestination, error) {
	servers, err := r.queries.GetServersForServerGroup(ctx, group.ID)
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get server group servers: %w", err)
	}

	candidates := collectConnectableCandidates(group, servers)
	if len(candidates) == 0 {
		return ConnectDestination{}, nil
	}
	if selectsByPlayerCount(selectionMode) {
		err := r.loadPlayerCounts(ctx, candidates)
		if err != nil {
			return ConnectDestination{}, err
		}
	}

	destination := ConnectDestination{candidates: candidates, selectionMode: selectionMode}
	return destination, nil
}

func (r ConnectResolver) resolvePersistentServer(
	ctx context.Context,
	persistentServer db.PersistentServer,
) (ConnectDestination, error) {
	instance, err := r.queries.GetServerForPersistentServer(ctx, persistentServer.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectDestination{}, nil
	}
	if err != nil {
		return ConnectDestination{}, fmt.Errorf("get persistent server instance: %w", err)
	}
	if !isConnectableServer(persistentServer.Type, instance.State) {
		return ConnectDestination{}, nil
	}

	candidate := connectCandidate{serverID: instance.ID.String(), serverName: persistentServer.Name}
	return buildSingleServerDestination(candidate), nil
}

// loadPlayerCounts reads each candidate's player count from the metrics store
// and sets it in place. A server that reported none recently counts as empty.
func (r ConnectResolver) loadPlayerCounts(ctx context.Context, candidates []connectCandidate) error {
	for i := range candidates {
		metrics, fresh, err := cache.LoadFreshServerMetrics(ctx, r.metricsStore, candidates[i].serverID, r.now)
		if err != nil {
			return err
		}
		if fresh {
			candidates[i].playerCount = metrics.PlayerCount
		}
	}
	return nil
}

func selectsByPlayerCount(selectionMode playerv2.ServerSelectionMode) bool {
	switch selectionMode {
	case playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS,
		playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS:
		return true
	default:
		return false
	}
}

// connectableServerDestination returns the server as the destination, or an
// empty destination when it is not connectable.
func connectableServerDestination(server db.GetServerWithDetailsByNetworkRow) ConnectDestination {
	serverType := server.ServerGroupType.String
	if server.PersistentServerID.Valid {
		serverType = server.PersistentServerType.String
	}
	if !isConnectableServer(serverType, server.State) {
		return ConnectDestination{}
	}

	serverName := networkutil.FormatServerName(
		server.ServerGroupName.String,
		server.PersistentServerName.String,
		server.NumericalID,
	)
	candidate := connectCandidate{serverID: server.ID.String(), serverName: serverName}
	return buildSingleServerDestination(candidate)
}

// connectableGroupServerDestination returns the group server as the
// destination, or an empty destination when it is not connectable.
func connectableGroupServerDestination(found groupServer) ConnectDestination {
	if !isConnectableServer(found.group.Type, found.server.State) {
		return ConnectDestination{}
	}
	candidate := buildGroupServerCandidate(found.group, found.server)
	return buildSingleServerDestination(candidate)
}

func buildSingleServerDestination(candidate connectCandidate) ConnectDestination {
	candidates := []connectCandidate{candidate}
	return ConnectDestination{candidates: candidates}
}

// collectConnectableCandidates keeps the order of servers. FIRST relies on
// it: GetServersForServerGroup returns them by ascending numerical ID.
func collectConnectableCandidates(group db.ServerGroup, servers []db.Server) []connectCandidate {
	var candidates []connectCandidate
	for _, server := range servers {
		if !isConnectableServer(group.Type, server.State) {
			continue
		}
		candidate := buildGroupServerCandidate(group, server)
		candidates = append(candidates, candidate)
	}
	return candidates
}

func buildGroupServerCandidate(group db.ServerGroup, server db.Server) connectCandidate {
	serverName := networkutil.FormatGroupServerName(group.Name, server.NumericalID)
	return connectCandidate{serverID: server.ID.String(), serverName: serverName}
}

// isConnectableServer reports whether a server of serverType in state is
// connectable: a game server (type SERVER) in state AVAILABLE. It does not
// check whether the server is full.
func isConnectableServer(serverType string, state string) bool {
	isPlayable := serverType == networkutil.ServerTypeServer
	isAvailable := state == networkutil.ServerStateAvailable
	return isPlayable && isAvailable
}
