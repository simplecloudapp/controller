package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/metrics"
	"controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/player"
	"controller-v2/internal/server"
	"controller-v2/internal/serverhost"
	"errors"
	"net/http"
	"net/netip"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// HTTPNetworkScopedRequest represents a single network-scoped HTTP request context.
// It intentionally exposes only network-scoped query access.
type HTTPNetworkScopedRequest struct {
	networkID  string
	scope      networkscope.NetworkScope
	queries    dbscope.NetworkQueries
	authResult AuthResult
	txBeginner networkTransactionBeginner
	publisher  *events.EventPublisher

	metricsStore                cache.MetricsStore
	metadataStore               cache.MetadataStore
	stopService                 *server.StopService
	manualWorkflowService       *server.ManualWorkflowService
	serverhostRestartDispatcher serverhost.RestartDispatcher
	logsRepository              *clickhouse.LogsRepository
	natsManager                 *nats.ConnectionManager
	metricsBackend              metrics.Backend
	responseCache               cache.Store
	networkAuthenticator        *auth.NetworkCredentialAuthenticator
	playerService               *player.Service
	networkStateLoader          *networkstate.NetworkStateLoader
	clock                       Clock
	idGenerator                 IDGenerator
	environmentVariableCipher   EnvironmentVariableCipher

	// requestID and clientIP describe the request's origin for audit events.
	requestID string
	clientIP  *netip.Addr
	// auditActor is the caller once an audit event resolved it.
	auditActor *audit.Actor
}

// NetworkID returns the request's network scope.
func (s HTTPNetworkScopedRequest) NetworkID() string {
	return s.networkID
}

func (s *HTTPServer) loadNetworkScopedRequest(w http.ResponseWriter, r *http.Request) (HTTPNetworkScopedRequest, bool) {
	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return HTTPNetworkScopedRequest{}, false
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return HTTPNetworkScopedRequest{}, false
	}
	if authResult == nil {
		respondWithError(w, http.StatusInternalServerError, "Authentication context is missing")
		return HTTPNetworkScopedRequest{}, false
	}

	scope, ok := s.loadNetworkScope(networkID, w)
	if !ok {
		return HTTPNetworkScopedRequest{}, false
	}
	return s.newNetworkScopedRequest(r, scope, *authResult), true
}

// newNetworkScopedRequest returns the scoped request in scope for r, whose
// caller authResult describes. The caller must already be authenticated and
// authorized for scope's network.
func (s *HTTPServer) newNetworkScopedRequest(
	r *http.Request,
	scope networkscope.NetworkScope,
	authResult AuthResult,
) HTTPNetworkScopedRequest {
	requestID, clientIP := requestAuditOrigin(r)

	return HTTPNetworkScopedRequest{
		networkID:  scope.NetworkID(),
		scope:      scope,
		queries:    scope.Queries(),
		authResult: authResult,
		txBeginner: s.networkTransactionBeginner(),
		publisher:  s.publisher,

		metricsStore:                s.metricsStore,
		metadataStore:               s.metadataStore,
		stopService:                 s.stopService,
		manualWorkflowService:       s.manualWorkflowService,
		serverhostRestartDispatcher: s.serverhostRestartDispatcher,
		logsRepository:              s.logsRepository,
		natsManager:                 s.natsManager,
		metricsBackend:              s.metricsBackend,
		responseCache:               s.responseCache,
		networkAuthenticator:        s.networkAuthenticator,
		playerService:               s.playerService,
		networkStateLoader:          s.networkStateLoader,
		clock:                       s.clock,
		idGenerator:                 s.idGenerator,
		environmentVariableCipher:   s.environmentVariableCipher,

		requestID: requestID,
		clientIP:  clientIP,
	}
}

func (s *HTTPNetworkScopedRequest) requirePermission(
	w http.ResponseWriter,
	resource auth.Resource,
	action auth.Action,
	resourceID string,
) error {
	return requirePermission(w, &s.authResult, s.networkID, resource, action, resourceID)
}

func (s *HTTPNetworkScopedRequest) requireServerPermission(
	w http.ResponseWriter,
	action auth.Action,
	serverGroupID string,
	persistentServerID string,
) error {
	return requireServerPermission(w, &s.authResult, s.networkID, action, serverGroupID, persistentServerID)
}

func (s *HTTPNetworkScopedRequest) requireListPermission(
	w http.ResponseWriter,
	resource auth.Resource,
	action auth.Action,
) (*auth.ResourceFilter, error) {
	return requireListPermission(w, &s.authResult, s.networkID, resource, action)
}

func (s *HTTPNetworkScopedRequest) respondScopedLookupError(w http.ResponseWriter, err error, notFoundMessage, internalErrorMessage string) {
	if errors.Is(err, pgx.ErrNoRows) {
		respondWithError(w, http.StatusNotFound, notFoundMessage)
		return
	}
	respondWithInternalError(w, err, internalErrorMessage)
}

func serverPermissionScope(serverRecord *db.Server) (serverGroupID string, persistentServerID string) {
	if serverRecord.ServerGroupID.Valid {
		serverGroupID = serverRecord.ServerGroupID.String()
	}
	if serverRecord.PersistentServerID.Valid {
		persistentServerID = serverRecord.PersistentServerID.String()
	}
	return serverGroupID, persistentServerID
}

func (s *HTTPNetworkScopedRequest) requireServerPermissionForRecord(
	w http.ResponseWriter,
	action auth.Action,
	serverRecord *db.Server,
) error {
	serverGroupID, persistentServerID := serverPermissionScope(serverRecord)
	return s.requireServerPermission(w, action, serverGroupID, persistentServerID)
}

func loadResourceForNetwork[T any](
	ctx context.Context,
	w http.ResponseWriter,
	scopedRequest *HTTPNetworkScopedRequest,
	resourceID pgtype.UUID,
	load func(context.Context, pgtype.UUID) (T, error),
	notFoundMessage string,
	internalErrorMessage string,
) (*T, bool) {
	resource, err := load(ctx, resourceID)
	if err != nil {
		scopedRequest.respondScopedLookupError(w, err, notFoundMessage, internalErrorMessage)
		return nil, false
	}

	return &resource, true
}

func (s *HTTPNetworkScopedRequest) loadServerForNetwork(ctx context.Context, w http.ResponseWriter, serverID pgtype.UUID) (*db.Server, bool) {
	return loadResourceForNetwork(ctx, w, s, serverID, s.queries.GetServer,
		"Server not found", "Failed to retrieve server")
}

func (s *HTTPNetworkScopedRequest) loadServerGroupForNetwork(ctx context.Context, w http.ResponseWriter, serverGroupID pgtype.UUID) (*db.ServerGroup, bool) {
	return loadResourceForNetwork(ctx, w, s, serverGroupID, s.queries.GetServerGroup,
		"Server group not found", "Failed to retrieve server group")
}

func (s *HTTPNetworkScopedRequest) loadPersistentServerForNetwork(ctx context.Context, w http.ResponseWriter, persistentServerID pgtype.UUID) (*db.PersistentServer, bool) {
	return loadResourceForNetwork(ctx, w, s, persistentServerID, s.queries.GetPersistentServer,
		"Persistent server not found", "Failed to retrieve persistent server")
}

func (s *HTTPNetworkScopedRequest) loadBlueprintForNetwork(ctx context.Context, w http.ResponseWriter, blueprintID pgtype.UUID) (*db.Blueprint, bool) {
	return loadResourceForNetwork(ctx, w, s, blueprintID, s.queries.GetBlueprint,
		"Blueprint not found", "Failed to retrieve blueprint")
}

func (s *HTTPNetworkScopedRequest) loadPluginForNetwork(ctx context.Context, w http.ResponseWriter, pluginID pgtype.UUID) (*db.Plugin, bool) {
	return loadResourceForNetwork(ctx, w, s, pluginID, s.queries.GetPlugin,
		"Plugin not found", "Failed to retrieve plugin")
}

func (s *HTTPNetworkScopedRequest) loadPluginCollectionForNetwork(ctx context.Context, w http.ResponseWriter, pluginCollectionID pgtype.UUID) (*db.PluginCollection, bool) {
	return loadResourceForNetwork(ctx, w, s, pluginCollectionID, s.queries.GetPluginCollection,
		"Plugin collection not found", "Failed to retrieve plugin collection")
}

func (s *HTTPNetworkScopedRequest) loadServerhostForNetwork(ctx context.Context, w http.ResponseWriter, serverhostID pgtype.UUID) (*db.Serverhost, bool) {
	return loadResourceForNetwork(ctx, w, s, serverhostID, s.queries.GetServerhost,
		"Serverhost not found", "Failed to retrieve serverhost")
}
