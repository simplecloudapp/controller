package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/events"
	"controller-v2/internal/logger"
	"controller-v2/internal/metrics"
	"controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/player"
	"controller-v2/internal/readiness"
	"controller-v2/internal/server"
	"controller-v2/internal/serverhost"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgxpool"
)

// HTTPServer serves the controller HTTP API.
type HTTPServer struct {
	dbPool                      *pgxpool.Pool
	txBeginner                  networkTransactionBeginner
	database                    HTTPServerDatabaseDependencies
	scopeFactory                networkscope.Factory
	publisher                   *events.EventPublisher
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
	networkRegistration         networkRegistrationUnitOfWork
	playerService               *player.Service
	networkStateLoader          *networkstate.NetworkStateLoader
	commitReporter              networkstate.CommitReporter
	clock                       Clock
	idGenerator                 IDGenerator
	readinessChecks             map[string]readiness.CheckFunc
	readiness                   *readiness.Monitor
	environmentVariableCipher   EnvironmentVariableCipher
}

// NewHTTPServer constructs a controller HTTP API server.
func NewHTTPServer(
	dbPool *pgxpool.Pool,
	database HTTPServerDatabaseDependencies,
	scopeFactory networkscope.Factory,
	natsManager *nats.ConnectionManager,
	metricsStore cache.MetricsStore,
	metadataStore cache.MetadataStore,
	logsRepository *clickhouse.LogsRepository,
	metricsBackend metrics.Backend,
	responseCache cache.Store,
	networkAuthenticator *auth.NetworkCredentialAuthenticator,
	playerService *player.Service,
	publisher *events.EventPublisher,
	stopDispatcher server.StopRequestDispatcher,
	manualWorkflowDispatcher server.ManualWorkflowDispatcher,
	serverhostRestartDispatcher serverhost.RestartDispatcher,
	options ...HTTPServerOption,
) *HTTPServer {
	stopService := server.NewStopService(stopDispatcher, metadataStore, publisher)
	manualWorkflowService := server.NewManualWorkflowService(manualWorkflowDispatcher)
	httpServer := &HTTPServer{
		dbPool:                      dbPool,
		txBeginner:                  dbPool,
		database:                    database,
		scopeFactory:                scopeFactory,
		publisher:                   publisher,
		metricsStore:                metricsStore,
		metadataStore:               metadataStore,
		stopService:                 stopService,
		manualWorkflowService:       manualWorkflowService,
		serverhostRestartDispatcher: serverhostRestartDispatcher,
		logsRepository:              logsRepository,
		natsManager:                 natsManager,
		metricsBackend:              metricsBackend,
		responseCache:               responseCache,
		networkAuthenticator:        networkAuthenticator,
		networkRegistration: transactionalNetworkRegistrationUnitOfWork{
			beginner: dbPool,
		},
		playerService:   playerService,
		commitReporter:  networkstate.NewPrimaryCommitReporter(dbPool, natsManager),
		clock:           defaultClock(),
		idGenerator:     defaultIDGenerator(),
		readinessChecks: newReadinessChecks(dbPool, natsManager),
	}
	for _, option := range options {
		option(httpServer)
	}
	httpServer.networkStateLoader = networkstate.NewNetworkStateLoader(
		dbPool,
		metricsStore,
		func() time.Time { return currentTime(httpServer.clock) },
	)
	httpServer.readiness = readiness.NewMonitor(
		httpServer.readinessChecks,
		func() time.Time { return currentTime(httpServer.clock) },
	)
	return httpServer
}

type networkScopedHandlerFunc func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)

func (s *HTTPServer) networkScoped(route scopedRoute) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sr, ok := s.loadNetworkScopedRequest(w, r)
		if !ok {
			return
		}

		if route.operation != "" {
			if event := wideevent.FromContext(r.Context()); event != nil {
				event.Operation = route.operation
			}
		}

		if route.permission != nil {
			resourceID := ""
			if route.permission.resolveResourceID != nil {
				resolvedID, ok := route.permission.resolveResourceID(r)
				if !ok {
					respondWithError(w, http.StatusBadRequest, "Missing or invalid resource identifier")
					return
				}
				resourceID = resolvedID
			}
			if err := sr.requirePermission(w, route.permission.resource, route.permission.action, resourceID); err != nil {
				return
			}
		}

		if isWriteMethod(r.Method) {
			w = newRevisionHeaderWriter(r, w, s.commitReporter, sr.queries.NetworkID())
		}
		route.handler(&sr, w, r)
	}
}

// plainRoutes returns public routes and routes that authenticate themselves
// rather than going through the network-scoped wrapper.
func (s *HTTPServer) plainRoutes() []plainRoute {
	return []plainRoute{
		{pattern: "GET /v0/ip", handler: s.handleClientIP},
		{pattern: "POST /v0/networks/register", handler: s.RegisterNetwork},
		{pattern: "POST /v0/networks/verify", handler: s.VerifyNetwork},
		{pattern: "PATCH /v0/networks", handler: s.HandleUpdateNetwork},
		{pattern: "GET /v0/networks/passwords", handler: s.listNetworkPasswords},
		{pattern: "POST /v0/networks/passwords", handler: s.createNetworkPassword},
		{pattern: "DELETE /v0/networks/passwords", handler: s.deleteNetworkPassword},
		// Deprecated: pre-rename aliases, removed once all clients use /v0/networks/passwords.
		{pattern: "GET /v0/networks/secrets", handler: s.listNetworkPasswords},
		{pattern: "POST /v0/networks/secrets", handler: s.createNetworkPassword},
		{pattern: "DELETE /v0/networks/secrets", handler: s.deleteNetworkPassword},
		{pattern: "DELETE /v0/networks", handler: s.HandleDeleteNetwork},
		{pattern: "GET /v0/admin/networks", handler: s.ListAllNetworks},
	}
}

var networkScopedRoutes = []scopedRoute{
	// Serverhosts
	{
		pattern:    "GET /v0/serverhosts",
		operation:  "list_serverhosts",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleServerhosts,
	},
	{
		pattern:    "PUT /v0/serverhosts",
		operation:  "update_serverhost",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateServerhost,
	},
	{
		pattern:    "DELETE /v0/serverhosts",
		operation:  "delete_serverhost",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteServerhost,
	},
	{
		pattern:    "POST /v0/serverhosts/register",
		operation:  "register_serverhost",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).RegisterServerhost,
	},
	{
		pattern:    "POST /v0/serverhosts/verify",
		operation:  "verify_serverhost",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).VerifyServerhost,
	},
	{
		pattern:    "POST /v0/serverhost-gateway/resolve",
		operation:  "resolve_serverhost_gateway",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).ResolveServerhostGateway,
	},
	{
		pattern:    "PATCH /v0/serverhosts/deactivate",
		operation:  "deactivate_serverhost",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).DeactivateServerhost,
	},
	{
		pattern:    "POST /v0/serverhosts/restart",
		operation:  "restart_serverhosts",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleRestartServerhosts,
	},

	// Audit Log
	{
		pattern:    "GET /v0/audit-events",
		operation:  "list_audit_events",
		permission: scopedPermission(auth.ResourceAuditLog, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListAuditEvents,
	},

	// Environment Variable Store
	{
		pattern:    "GET /v0/environment-variables",
		operation:  "list_environment_variables",
		permission: scopedPermission(auth.ResourceEnvironmentVariables, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListEnvironmentVariables,
	},
	{
		pattern:    "POST /v0/environment-variables",
		operation:  "create_environment_variable",
		permission: scopedPermission(auth.ResourceEnvironmentVariables, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreateEnvironmentVariable,
	},
	{
		pattern:    "PUT /v0/environment-variables",
		operation:  "update_environment_variable",
		permission: scopedPermission(auth.ResourceEnvironmentVariables, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateEnvironmentVariable,
	},
	{
		pattern:    "DELETE /v0/environment-variables",
		operation:  "delete_environment_variable",
		permission: scopedPermission(auth.ResourceEnvironmentVariables, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteEnvironmentVariable,
	},

	// Secret Store
	{
		pattern:    "GET /v0/secrets",
		operation:  "list_secrets",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListSecrets,
	},
	{
		pattern:    "DELETE /v0/secrets",
		operation:  "delete_secret",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteSecret,
	},
	{
		pattern:    "GET /v0/secrets/encrypted",
		operation:  "list_encrypted_secrets",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListEncryptedSecrets,
	},
	{
		pattern:    "POST /v0/secrets/encrypted",
		operation:  "create_encrypted_secret",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreateEncryptedSecret,
	},
	{
		pattern:    "PUT /v0/secrets/encrypted",
		operation:  "update_encrypted_secret",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateEncryptedSecret,
	},
	{
		pattern:    "GET /v0/secrets/encryption-key",
		operation:  "get_encryption_key",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetEncryptionKey,
	},
	{
		pattern:    "POST /v0/secrets/encryption-key",
		operation:  "register_encryption_key",
		permission: scopedPermission(auth.ResourceServerhosts, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleRegisterEncryptionKey,
	},
	{
		pattern:    "DELETE /v0/secrets/encryption-key",
		operation:  "delete_encryption_key",
		permission: scopedPermission(auth.ResourceSecrets, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteEncryptionKey,
	},

	// Server configuration conversions
	{
		pattern:    "POST /v0/server-groups/convert-to-persistent",
		operation:  "convert_group_to_persistent",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionDelete, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleConvertGroupToPersistent,
	},
	{
		pattern:    "POST /v0/persistent-servers/convert-to-group",
		operation:  "convert_persistent_to_group",
		permission: scopedPermissionWithResolver(auth.ResourcePersistentServers, auth.ActionDelete, requiredUUIDQueryResourceID("persistent_server_id")),
		handler:    (*HTTPNetworkScopedRequest).handleConvertPersistentToGroup,
	},

	// Server Groups
	{
		pattern:   "GET /v0/server-groups",
		operation: "list_server_groups",
		handler:   (*HTTPNetworkScopedRequest).handleListServerGroups,
	},
	{
		pattern:    "POST /v0/server-groups",
		operation:  "create_server_group",
		permission: scopedPermission(auth.ResourceServerGroups, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreateServerGroup,
	},
	{
		pattern:    "PUT /v0/server-groups",
		operation:  "update_server_group",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionWrite, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateServerGroup,
	},
	{
		pattern:    "PATCH /v0/server-groups",
		operation:  "patch_server_group",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionWrite, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handlePatchServerGroup,
	},
	{
		pattern:    "DELETE /v0/server-groups",
		operation:  "delete_server_group",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionDelete, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteServerGroup,
	},

	// Server Group Properties
	{
		pattern:    "PUT /v0/server-groups/properties",
		operation:  "update_server_group_properties",
		permission: scopedPermission(auth.ResourceServerGroups, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties,
	},
	{
		pattern:    "PATCH /v0/server-groups/properties",
		operation:  "patch_server_group_properties",
		permission: scopedPermission(auth.ResourceServerGroups, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties,
	},
	{
		pattern:    "DELETE /v0/server-groups/properties",
		operation:  "delete_server_group_properties",
		permission: scopedPermission(auth.ResourceServerGroups, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties,
	},

	// Server Group Actions
	{
		pattern:    "POST /v0/server-groups/stop-all",
		operation:  "stop_all_servers",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionExecute, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleStopAllServers,
	},
	{
		pattern:    "POST /v0/server-groups/workflows/manual",
		operation:  "execute_server_group_workflow",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionExecute, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleExecuteServerGroupWorkflow,
	},
	{
		pattern:   "POST /v0/server-groups/start-queue",
		operation: "queue_server_group_start",
		handler:   (*HTTPNetworkScopedRequest).handleQueueServerGroupStart,
	},
	{
		pattern:   "GET /v0/server-groups/start-queue",
		operation: "list_server_group_start_queue",
		handler:   (*HTTPNetworkScopedRequest).handleListServerGroupStartQueue,
	},
	{
		pattern:    "DELETE /v0/server-groups/start-queue",
		operation:  "clear_server_group_start_queue",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionExecute, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleClearServerGroupStartQueue,
	},
	{
		pattern:   "POST /v0/server-groups/rolling-restart",
		operation: "start_rolling_restart",
		handler:   (*HTTPNetworkScopedRequest).handleStartRollingRestart,
	},
	{
		pattern:    "GET /v0/server-groups/rolling-restart",
		operation:  "get_rolling_restart_status",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionExecute, requiredUUIDQueryResourceID("group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleGetRollingRestartStatus,
	},
	{
		pattern:    "DELETE /v0/server-groups/rolling-restart",
		operation:  "cancel_rolling_restart",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionExecute, requiredUUIDQueryResourceID("group_id")),
		handler:    (*HTTPNetworkScopedRequest).handleCancelRollingRestart,
	},

	// Network state
	{
		pattern:   "GET /v0/network-state",
		operation: "get_network_state",
		handler:   (*HTTPNetworkScopedRequest).handleGetNetworkState,
	},

	// Servers
	// NOTE: Permission checks for server-scoped actions are handled inside server handlers.
	// They depend on loaded server context (parent server_group/persistent_server inheritance),
	// so they are not yet expressed as route-level scopedPermission entries.
	{
		pattern:   "GET /v0/servers",
		operation: "list_servers",
		handler:   (*HTTPNetworkScopedRequest).handleListServers,
	},
	{
		pattern:   "DELETE /v0/servers",
		operation: "stop_server",
		handler:   (*HTTPNetworkScopedRequest).handleStopServer,
	},
	{
		pattern:   "DELETE /v0/servers/database",
		operation: "delete_server",
		handler:   (*HTTPNetworkScopedRequest).handleDeleteServer,
	},
	{
		pattern:   "PATCH /v0/servers",
		operation: "patch_server",
		handler:   (*HTTPNetworkScopedRequest).handlePatchServer,
	},
	{
		pattern:   "POST /v0/servers/workflows/manual",
		operation: "execute_server_workflow",
		handler:   (*HTTPNetworkScopedRequest).handleExecuteServerWorkflow,
	},

	// Server Properties
	{
		pattern:   "PUT /v0/servers/properties",
		operation: "update_server_properties",
		handler:   (*HTTPNetworkScopedRequest).handleUpdateServerProperties,
	},
	{
		pattern:   "PATCH /v0/servers/properties",
		operation: "patch_server_properties",
		handler:   (*HTTPNetworkScopedRequest).handlePatchServerProperties,
	},
	{
		pattern:   "DELETE /v0/servers/properties",
		operation: "delete_server_properties",
		handler:   (*HTTPNetworkScopedRequest).handleDeleteServerProperties,
	},

	// Server Commands
	{
		pattern:   "POST /v0/servers/command",
		operation: "send_command",
		handler:   (*HTTPNetworkScopedRequest).handleServerCommand,
	},

	// Persistent Servers
	{
		pattern:   "GET /v0/persistent-servers",
		operation: "list_persistent_servers",
		handler:   (*HTTPNetworkScopedRequest).handleListPersistentServers,
	},
	{
		pattern:    "POST /v0/persistent-servers",
		operation:  "create_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
	},
	{
		pattern:    "PUT /v0/persistent-servers",
		operation:  "update_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePersistentServer,
	},
	{
		pattern:    "PATCH /v0/persistent-servers",
		operation:  "patch_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchPersistentServer,
	},
	{
		pattern:    "DELETE /v0/persistent-servers",
		operation:  "delete_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePersistentServer,
	},
	{
		pattern:    "POST /v0/persistent-servers/workflows/manual",
		operation:  "execute_persistent_server_workflow",
		permission: scopedPermissionWithResolver(auth.ResourcePersistentServers, auth.ActionExecute, requiredUUIDQueryResourceID("persistent_server_id")),
		handler:    (*HTTPNetworkScopedRequest).handleExecutePersistentServerWorkflow,
	},

	// Persistent Server Properties
	{
		pattern:    "PUT /v0/persistent-servers/properties",
		operation:  "update_persistent_server_properties",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePersistentServerProperties,
	},
	{
		pattern:    "PATCH /v0/persistent-servers/properties",
		operation:  "patch_persistent_server_properties",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties,
	},
	{
		pattern:    "DELETE /v0/persistent-servers/properties",
		operation:  "delete_persistent_server_properties",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties,
	},

	// Blueprints
	{
		pattern:    "GET /v0/blueprints",
		operation:  "list_blueprints",
		permission: scopedPermission(auth.ResourceBlueprints, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListBlueprints,
	},
	{
		pattern:    "POST /v0/blueprints",
		operation:  "create_blueprint",
		permission: scopedPermission(auth.ResourceBlueprints, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreateBlueprint,
	},
	{
		pattern:    "PUT /v0/blueprints",
		operation:  "update_blueprint",
		permission: scopedPermission(auth.ResourceBlueprints, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateBlueprint,
	},
	{
		pattern:    "PATCH /v0/blueprints",
		operation:  "patch_blueprint",
		permission: scopedPermission(auth.ResourceBlueprints, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchBlueprint,
	},
	{
		pattern:    "DELETE /v0/blueprints",
		operation:  "delete_blueprint",
		permission: scopedPermission(auth.ResourceBlueprints, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeleteBlueprint,
	},

	// Plugins
	{
		pattern:    "GET /v0/plugins",
		operation:  "list_plugins",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPlugins,
	},
	{
		pattern:    "POST /v0/plugins",
		operation:  "create_plugin",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePlugin,
	},
	{
		pattern:    "PUT /v0/plugins",
		operation:  "update_plugin",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePlugin,
	},
	{
		pattern:    "DELETE /v0/plugins",
		operation:  "delete_plugin",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePlugin,
	},

	// Plugin Assignments
	{
		pattern:    "GET /v0/plugin-assignments",
		operation:  "list_plugin_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPluginAssignments,
	},
	{
		pattern:    "POST /v0/plugin-assignments",
		operation:  "create_plugin_assignment",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePluginAssignment,
	},
	{
		pattern:    "PUT /v0/plugin-assignments",
		operation:  "update_plugin_assignment",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePluginAssignment,
	},
	{
		pattern:    "POST /v0/plugin-assignments/bulk-create",
		operation:  "bulk_create_plugin_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleBulkCreatePluginAssignments,
	},
	{
		pattern:    "DELETE /v0/plugin-assignments",
		operation:  "delete_plugin_assignment",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePluginAssignment,
	},
	{
		pattern:    "POST /v0/plugin-assignments/bulk-delete",
		operation:  "bulk_delete_plugin_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleBulkDeletePluginAssignments,
	},
	// Plugin Collections
	{
		pattern:    "GET /v0/plugin-collections",
		operation:  "list_plugin_collections",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPluginCollections,
	},
	{
		pattern:    "POST /v0/plugin-collections",
		operation:  "create_plugin_collection",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePluginCollection,
	},
	{
		pattern:    "PUT /v0/plugin-collections",
		operation:  "update_plugin_collection",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePluginCollection,
	},
	{
		pattern:    "DELETE /v0/plugin-collections",
		operation:  "delete_plugin_collection",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePluginCollection,
	},

	// Plugin Collection Plugins
	{
		pattern:    "GET /v0/plugin-collection-plugins",
		operation:  "list_plugin_collection_plugins",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPluginCollectionPlugins,
	},
	{
		pattern:    "POST /v0/plugin-collection-plugins",
		operation:  "create_plugin_collection_plugin",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePluginCollectionPlugin,
	},
	{
		pattern:    "DELETE /v0/plugin-collection-plugins",
		operation:  "delete_plugin_collection_plugin",
		permission: scopedPermission(auth.ResourcePlugins, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePluginCollectionPlugin,
	},

	// Plugin Collection Assignments
	{
		pattern:    "GET /v0/plugin-collection-assignments",
		operation:  "list_plugin_collection_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPluginCollectionAssignments,
	},
	{
		pattern:    "POST /v0/plugin-collection-assignments",
		operation:  "create_plugin_collection_assignment",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePluginCollectionAssignment,
	},
	{
		pattern:    "POST /v0/plugin-collection-assignments/bulk-create",
		operation:  "bulk_create_plugin_collection_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleBulkCreatePluginCollectionAssignments,
	},
	{
		pattern:    "POST /v0/plugin-collection-assignments/reapply",
		operation:  "reapply_plugin_collection_assignments",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleReapplyPluginCollectionAssignments,
	},
	{
		pattern:    "DELETE /v0/plugin-collection-assignments",
		operation:  "delete_plugin_collection_assignment",
		permission: scopedPermission(auth.ResourcePluginAssignments, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePluginCollectionAssignment,
	},

	// Metrics & Logs
	{
		pattern:    "POST /v0/metrics/logs/query",
		operation:  "query_logs",
		permission: scopedPermission(auth.ResourceMetrics, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleMetricsLogsQuery,
	},
	{
		pattern:    "GET /v0/metrics/query",
		operation:  "query_metrics",
		permission: scopedPermission(auth.ResourceMetrics, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleMetricsQuery,
	},
	{
		pattern:    "GET /v0/metrics/query_range",
		operation:  "query_metrics_range",
		permission: scopedPermission(auth.ResourceMetrics, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleMetricsQueryRange,
	},

	// Stats
	{
		pattern:    "GET /v0/stats",
		operation:  "get_stats",
		permission: scopedPermission(auth.ResourceStats, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleStats,
	},

	// Players
	{
		pattern:    "GET /v0/players",
		operation:  "list_players",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPlayers,
	},
	{
		pattern:    "GET /v0/players/id",
		operation:  "get_player",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetPlayer,
	},
	{
		pattern:    "GET /v0/players/name",
		operation:  "get_player_by_name",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetPlayerByName,
	},
	{
		pattern:    "GET /v0/players/online",
		operation:  "list_online_players",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListOnlinePlayers,
	},
	{
		pattern:    "GET /v0/players/online/count",
		operation:  "get_online_player_count",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetOnlinePlayerCount,
	},
	{
		pattern:    "POST /v0/players/kick",
		operation:  "kick_player",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionExecute),
		handler:    (*HTTPNetworkScopedRequest).handleKickPlayer,
	},
	{
		pattern:    "POST /v0/players/connect",
		operation:  "connect_player",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionExecute),
		handler:    (*HTTPNetworkScopedRequest).handleConnectPlayer,
	},

	// Player Properties
	{
		pattern:    "GET /v0/players/properties",
		operation:  "get_player_properties",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetPlayerProperties,
	},
	{
		pattern:    "PUT /v0/players/properties",
		operation:  "update_player_properties",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdatePlayerProperties,
	},
	{
		pattern:    "PATCH /v0/players/properties",
		operation:  "patch_player_properties",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchPlayerProperties,
	},
	{
		pattern:    "DELETE /v0/players/properties",
		operation:  "delete_player_properties",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionDelete),
		handler:    (*HTTPNetworkScopedRequest).handleDeletePlayerProperties,
	},

	// Player Profiles
	{
		pattern:    "GET /v0/players/profiles",
		operation:  "list_player_profiles",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPlayerProfiles,
	},
	{
		pattern:    "GET /v0/players/profiles/latest",
		operation:  "get_latest_player_profile",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetLatestPlayerProfile,
	},

	// Player Sessions
	{
		pattern:    "GET /v0/players/client-versions",
		operation:  "count_players_by_client_version",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleCountPlayersByClientVersion,
	},
	{
		pattern:    "GET /v0/players/sessions",
		operation:  "list_player_sessions",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleListPlayerSessions,
	},
	{
		pattern:    "GET /v0/players/sessions/current",
		operation:  "get_current_session",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetCurrentSession,
	},
	{
		pattern:    "GET /v0/players/sessions/settings",
		operation:  "get_client_settings",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetClientSettings,
	},
	{
		pattern:    "PUT /v0/players/sessions/settings",
		operation:  "update_client_settings",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleUpdateClientSettings,
	},

	// Player Online Time
	{
		pattern:    "GET /v0/players/online-time",
		operation:  "get_player_online_time",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleGetPlayerOnlineTime,
	},
	{
		pattern:    "PATCH /v0/players",
		operation:  "patch_player",
		permission: scopedPermission(auth.ResourcePlayers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchPlayer,
	},
}

// Start serves HTTP requests on port until the context is canceled or serving
// fails. After cancellation it returns once in-flight requests have finished,
// or with an error when they did not finish within the shutdown timeout.
func (s *HTTPServer) Start(ctx context.Context, port string) error {
	mux := http.NewServeMux()
	defaultRequestTimeout := 30 * time.Second
	withTimeout := func(handler http.HandlerFunc) http.HandlerFunc {
		return WideEventMiddleware(RecoverMiddleware(RequestTimeoutMiddleware(defaultRequestTimeout, handler)))
	}
	withoutTimeout := func(handler http.HandlerFunc) http.HandlerFunc {
		// A live log stream would otherwise keep shutdown waiting for the full timeout.
		return WideEventMiddleware(RecoverMiddleware(endOnShutdown(ctx, handler)))
	}
	networkScoped := func(route scopedRoute) http.HandlerFunc {
		return withTimeout(s.networkScoped(route))
	}

	go s.readiness.Run(ctx)

	// Health probes — no auth, no middleware.
	// Must be accessible by load balancers (Cloudflare) and Kubernetes probes.
	mux.HandleFunc("GET /livez", handleLivez)
	mux.HandleFunc("GET /readyz", s.handleReadyz)

	registerPlainRoutes(mux, s.plainRoutes(), withTimeout)

	registerScopedRoutes(mux, networkScopedRoutes, networkScoped)

	networkScopedNoTimeoutRoutes := []scopedRoute{
		{pattern: "GET /v0/metrics/logs/stream", operation: "stream_logs", permission: scopedPermission(auth.ResourceMetrics, auth.ActionRead), handler: (*HTTPNetworkScopedRequest).handleMetricsLogsStream},
	}
	registerScopedRoutes(mux, networkScopedNoTimeoutRoutes, func(route scopedRoute) http.HandlerFunc {
		return withoutTimeout(s.networkScoped(route))
	})

	// Setup Swagger UI and OpenAPI specs
	s.SetupSwagger(mux)

	// Redirect root to Swagger UI
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/swagger/index.html", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	if strings.TrimSpace(port) == "" {
		return fmt.Errorf("port is required")
	}
	if port[0] != ':' {
		port = ":" + port
	}

	logger.Info("Starting HTTP server on port " + port)
	server := &http.Server{
		Addr:              port,
		Handler:           withReadOnlyCORS(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", port)
	if err != nil {
		return err
	}
	return serveUntilCanceled(ctx, server, listener, httpShutdownTimeout)
}

const httpShutdownTimeout = 15 * time.Second

func serveUntilCanceled(ctx context.Context, server *http.Server, listener net.Listener, shutdownTimeout time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		// Close cuts the connections still open; their handlers may run on.
		_ = server.Close()
		return fmt.Errorf("HTTP requests did not finish within %s: %w", shutdownTimeout, err)
	}
	return nil
}

func endOnShutdown(serverCtx context.Context, handler http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithCancel(request.Context())
		defer cancel()
		stopWatching := context.AfterFunc(serverCtx, cancel)
		defer stopWatching()
		handler(writer, request.WithContext(ctx))
	}
}
