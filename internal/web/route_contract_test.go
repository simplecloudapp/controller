package web

import "testing"

// expectedRouteContract names every route property that middleware and clients
// rely on. Keep entries sorted by group, method, and path so contract changes
// are easy to review.
var expectedRouteContract = []routeInventoryEntry{
	{group: "plain", method: "DELETE", path: "/v0/networks", handler: "HTTPServer.HandleDeleteNetwork"},
	{group: "plain", method: "DELETE", path: "/v0/networks/passwords", handler: "HTTPServer.deleteNetworkPassword"},
	{group: "plain", method: "DELETE", path: "/v0/networks/secrets", handler: "HTTPServer.deleteNetworkPassword"},
	{group: "plain", method: "GET", path: "/v0/admin/networks", handler: "HTTPServer.ListAllNetworks"},
	{group: "plain", method: "GET", path: "/v0/ip", handler: "HTTPServer.handleClientIP"},
	{group: "plain", method: "GET", path: "/v0/networks/passwords", handler: "HTTPServer.listNetworkPasswords"},
	{group: "plain", method: "GET", path: "/v0/networks/secrets", handler: "HTTPServer.listNetworkPasswords"},
	{group: "plain", method: "PATCH", path: "/v0/networks", handler: "HTTPServer.HandleUpdateNetwork"},
	{group: "plain", method: "POST", path: "/v0/networks/passwords", handler: "HTTPServer.createNetworkPassword"},
	{group: "plain", method: "POST", path: "/v0/networks/register", handler: "HTTPServer.RegisterNetwork"},
	{group: "plain", method: "POST", path: "/v0/networks/secrets", handler: "HTTPServer.createNetworkPassword"},
	{group: "plain", method: "POST", path: "/v0/networks/verify", handler: "HTTPServer.VerifyNetwork"},
	{group: "scoped", method: "DELETE", path: "/v0/blueprints", handler: "HTTPNetworkScopedRequest.handleDeleteBlueprint", operation: "delete_blueprint", permissionResource: "ResourceBlueprints", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/environment-variables", handler: "HTTPNetworkScopedRequest.handleDeleteEnvironmentVariable", operation: "delete_environment_variable", permissionResource: "ResourceEnvironmentVariables", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/persistent-servers", handler: "HTTPNetworkScopedRequest.handleDeletePersistentServer", operation: "delete_persistent_server", permissionResource: "ResourcePersistentServers", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/persistent-servers/properties", handler: "HTTPNetworkScopedRequest.handleDeletePersistentServerProperties", operation: "delete_persistent_server_properties", permissionResource: "ResourcePersistentServers", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/players/properties", handler: "HTTPNetworkScopedRequest.handleDeletePlayerProperties", operation: "delete_player_properties", permissionResource: "ResourcePlayers", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/plugin-assignments", handler: "HTTPNetworkScopedRequest.handleDeletePluginAssignment", operation: "delete_plugin_assignment", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/plugin-collection-assignments", handler: "HTTPNetworkScopedRequest.handleDeletePluginCollectionAssignment", operation: "delete_plugin_collection_assignment", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/plugin-collection-plugins", handler: "HTTPNetworkScopedRequest.handleDeletePluginCollectionPlugin", operation: "delete_plugin_collection_plugin", permissionResource: "ResourcePlugins", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/plugin-collections", handler: "HTTPNetworkScopedRequest.handleDeletePluginCollection", operation: "delete_plugin_collection", permissionResource: "ResourcePlugins", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/plugins", handler: "HTTPNetworkScopedRequest.handleDeletePlugin", operation: "delete_plugin", permissionResource: "ResourcePlugins", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/secrets", handler: "HTTPNetworkScopedRequest.handleDeleteSecret", operation: "delete_secret", permissionResource: "ResourceSecrets", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/secrets/encryption-key", handler: "HTTPNetworkScopedRequest.handleDeleteEncryptionKey", operation: "delete_encryption_key", permissionResource: "ResourceSecrets", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/server-groups", handler: "HTTPNetworkScopedRequest.handleDeleteServerGroup", operation: "delete_server_group", permissionResource: "ResourceServerGroups", permissionAction: "ActionDelete", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "DELETE", path: "/v0/server-groups/properties", handler: "HTTPNetworkScopedRequest.handleDeleteServerGroupProperties", operation: "delete_server_group_properties", permissionResource: "ResourceServerGroups", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/server-groups/rolling-restart", handler: "HTTPNetworkScopedRequest.handleCancelRollingRestart", operation: "cancel_rolling_restart", permissionResource: "ResourceServerGroups", permissionAction: "ActionExecute", permissionResourceIDParam: "group_id"},
	{group: "scoped", method: "DELETE", path: "/v0/server-groups/start-queue", handler: "HTTPNetworkScopedRequest.handleClearServerGroupStartQueue", operation: "clear_server_group_start_queue", permissionResource: "ResourceServerGroups", permissionAction: "ActionExecute", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "DELETE", path: "/v0/serverhosts", handler: "HTTPNetworkScopedRequest.handleDeleteServerhost", operation: "delete_serverhost", permissionResource: "ResourceServerhosts", permissionAction: "ActionDelete"},
	{group: "scoped", method: "DELETE", path: "/v0/servers", handler: "HTTPNetworkScopedRequest.handleStopServer", operation: "stop_server"},
	{group: "scoped", method: "DELETE", path: "/v0/servers/database", handler: "HTTPNetworkScopedRequest.handleDeleteServer", operation: "delete_server"},
	{group: "scoped", method: "DELETE", path: "/v0/servers/properties", handler: "HTTPNetworkScopedRequest.handleDeleteServerProperties", operation: "delete_server_properties"},
	{group: "scoped", method: "GET", path: "/v0/audit-events", handler: "HTTPNetworkScopedRequest.handleListAuditEvents", operation: "list_audit_events", permissionResource: "ResourceAuditLog", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/blueprints", handler: "HTTPNetworkScopedRequest.handleListBlueprints", operation: "list_blueprints", permissionResource: "ResourceBlueprints", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/environment-variables", handler: "HTTPNetworkScopedRequest.handleListEnvironmentVariables", operation: "list_environment_variables", permissionResource: "ResourceEnvironmentVariables", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/metrics/query", handler: "HTTPNetworkScopedRequest.handleMetricsQuery", operation: "query_metrics", permissionResource: "ResourceMetrics", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/metrics/query_range", handler: "HTTPNetworkScopedRequest.handleMetricsQueryRange", operation: "query_metrics_range", permissionResource: "ResourceMetrics", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/persistent-servers", handler: "HTTPNetworkScopedRequest.handleListPersistentServers", operation: "list_persistent_servers"},
	{group: "scoped", method: "GET", path: "/v0/players", handler: "HTTPNetworkScopedRequest.handleListPlayers", operation: "list_players", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/client-versions", handler: "HTTPNetworkScopedRequest.handleCountPlayersByClientVersion", operation: "count_players_by_client_version", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/id", handler: "HTTPNetworkScopedRequest.handleGetPlayer", operation: "get_player", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/name", handler: "HTTPNetworkScopedRequest.handleGetPlayerByName", operation: "get_player_by_name", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/online", handler: "HTTPNetworkScopedRequest.handleListOnlinePlayers", operation: "list_online_players", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/online-time", handler: "HTTPNetworkScopedRequest.handleGetPlayerOnlineTime", operation: "get_player_online_time", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/online/count", handler: "HTTPNetworkScopedRequest.handleGetOnlinePlayerCount", operation: "get_online_player_count", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/profiles", handler: "HTTPNetworkScopedRequest.handleListPlayerProfiles", operation: "list_player_profiles", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/profiles/latest", handler: "HTTPNetworkScopedRequest.handleGetLatestPlayerProfile", operation: "get_latest_player_profile", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/properties", handler: "HTTPNetworkScopedRequest.handleGetPlayerProperties", operation: "get_player_properties", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/sessions", handler: "HTTPNetworkScopedRequest.handleListPlayerSessions", operation: "list_player_sessions", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/sessions/current", handler: "HTTPNetworkScopedRequest.handleGetCurrentSession", operation: "get_current_session", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/players/sessions/settings", handler: "HTTPNetworkScopedRequest.handleGetClientSettings", operation: "get_client_settings", permissionResource: "ResourcePlayers", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/plugin-assignments", handler: "HTTPNetworkScopedRequest.handleListPluginAssignments", operation: "list_plugin_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/plugin-collection-assignments", handler: "HTTPNetworkScopedRequest.handleListPluginCollectionAssignments", operation: "list_plugin_collection_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/plugin-collection-plugins", handler: "HTTPNetworkScopedRequest.handleListPluginCollectionPlugins", operation: "list_plugin_collection_plugins", permissionResource: "ResourcePlugins", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/plugin-collections", handler: "HTTPNetworkScopedRequest.handleListPluginCollections", operation: "list_plugin_collections", permissionResource: "ResourcePlugins", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/plugins", handler: "HTTPNetworkScopedRequest.handleListPlugins", operation: "list_plugins", permissionResource: "ResourcePlugins", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/secrets", handler: "HTTPNetworkScopedRequest.handleListSecrets", operation: "list_secrets", permissionResource: "ResourceSecrets", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/secrets/encrypted", handler: "HTTPNetworkScopedRequest.handleListEncryptedSecrets", operation: "list_encrypted_secrets", permissionResource: "ResourceSecrets", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/secrets/encryption-key", handler: "HTTPNetworkScopedRequest.handleGetEncryptionKey", operation: "get_encryption_key", permissionResource: "ResourceSecrets", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/server-groups", handler: "HTTPNetworkScopedRequest.handleListServerGroups", operation: "list_server_groups"},
	{group: "scoped", method: "GET", path: "/v0/server-groups/rolling-restart", handler: "HTTPNetworkScopedRequest.handleGetRollingRestartStatus", operation: "get_rolling_restart_status", permissionResource: "ResourceServerGroups", permissionAction: "ActionExecute", permissionResourceIDParam: "group_id"},
	{group: "scoped", method: "GET", path: "/v0/server-groups/start-queue", handler: "HTTPNetworkScopedRequest.handleListServerGroupStartQueue", operation: "list_server_group_start_queue"},
	{group: "scoped", method: "GET", path: "/v0/serverhosts", handler: "HTTPNetworkScopedRequest.handleServerhosts", operation: "list_serverhosts", permissionResource: "ResourceServerhosts", permissionAction: "ActionRead"},
	{group: "scoped", method: "GET", path: "/v0/network-state", handler: "HTTPNetworkScopedRequest.handleGetNetworkState", operation: "get_network_state"},
	{group: "scoped", method: "GET", path: "/v0/servers", handler: "HTTPNetworkScopedRequest.handleListServers", operation: "list_servers"},
	{group: "scoped", method: "GET", path: "/v0/stats", handler: "HTTPNetworkScopedRequest.handleStats", operation: "get_stats", permissionResource: "ResourceStats", permissionAction: "ActionRead"},
	{group: "scoped", method: "PATCH", path: "/v0/blueprints", handler: "HTTPNetworkScopedRequest.handlePatchBlueprint", operation: "patch_blueprint", permissionResource: "ResourceBlueprints", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/persistent-servers", handler: "HTTPNetworkScopedRequest.handlePatchPersistentServer", operation: "patch_persistent_server", permissionResource: "ResourcePersistentServers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/persistent-servers/properties", handler: "HTTPNetworkScopedRequest.handlePatchPersistentServerProperties", operation: "patch_persistent_server_properties", permissionResource: "ResourcePersistentServers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/players", handler: "HTTPNetworkScopedRequest.handlePatchPlayer", operation: "patch_player", permissionResource: "ResourcePlayers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/players/properties", handler: "HTTPNetworkScopedRequest.handlePatchPlayerProperties", operation: "patch_player_properties", permissionResource: "ResourcePlayers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/server-groups", handler: "HTTPNetworkScopedRequest.handlePatchServerGroup", operation: "patch_server_group", permissionResource: "ResourceServerGroups", permissionAction: "ActionWrite", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "PATCH", path: "/v0/server-groups/properties", handler: "HTTPNetworkScopedRequest.handlePatchServerGroupProperties", operation: "patch_server_group_properties", permissionResource: "ResourceServerGroups", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/serverhosts/deactivate", handler: "HTTPNetworkScopedRequest.DeactivateServerhost", operation: "deactivate_serverhost", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PATCH", path: "/v0/servers", handler: "HTTPNetworkScopedRequest.handlePatchServer", operation: "patch_server"},
	{group: "scoped", method: "PATCH", path: "/v0/servers/properties", handler: "HTTPNetworkScopedRequest.handlePatchServerProperties", operation: "patch_server_properties"},
	{group: "scoped", method: "POST", path: "/v0/blueprints", handler: "HTTPNetworkScopedRequest.handleCreateBlueprint", operation: "create_blueprint", permissionResource: "ResourceBlueprints", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/environment-variables", handler: "HTTPNetworkScopedRequest.handleCreateEnvironmentVariable", operation: "create_environment_variable", permissionResource: "ResourceEnvironmentVariables", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/metrics/logs/query", handler: "HTTPNetworkScopedRequest.handleMetricsLogsQuery", operation: "query_logs", permissionResource: "ResourceMetrics", permissionAction: "ActionRead"},
	{group: "scoped", method: "POST", path: "/v0/persistent-servers", handler: "HTTPNetworkScopedRequest.handleCreatePersistentServer", operation: "create_persistent_server", permissionResource: "ResourcePersistentServers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/persistent-servers/convert-to-group", handler: "HTTPNetworkScopedRequest.handleConvertPersistentToGroup", operation: "convert_persistent_to_group", permissionResource: "ResourcePersistentServers", permissionAction: "ActionDelete", permissionResourceIDParam: "persistent_server_id"},
	{group: "scoped", method: "POST", path: "/v0/persistent-servers/workflows/manual", handler: "HTTPNetworkScopedRequest.handleExecutePersistentServerWorkflow", operation: "execute_persistent_server_workflow", permissionResource: "ResourcePersistentServers", permissionAction: "ActionExecute", permissionResourceIDParam: "persistent_server_id"},
	{group: "scoped", method: "POST", path: "/v0/players/connect", handler: "HTTPNetworkScopedRequest.handleConnectPlayer", operation: "connect_player", permissionResource: "ResourcePlayers", permissionAction: "ActionExecute"},
	{group: "scoped", method: "POST", path: "/v0/players/kick", handler: "HTTPNetworkScopedRequest.handleKickPlayer", operation: "kick_player", permissionResource: "ResourcePlayers", permissionAction: "ActionExecute"},
	{group: "scoped", method: "POST", path: "/v0/plugin-assignments", handler: "HTTPNetworkScopedRequest.handleCreatePluginAssignment", operation: "create_plugin_assignment", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-assignments/bulk-create", handler: "HTTPNetworkScopedRequest.handleBulkCreatePluginAssignments", operation: "bulk_create_plugin_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-assignments/bulk-delete", handler: "HTTPNetworkScopedRequest.handleBulkDeletePluginAssignments", operation: "bulk_delete_plugin_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionDelete"},
	{group: "scoped", method: "POST", path: "/v0/plugin-collection-assignments", handler: "HTTPNetworkScopedRequest.handleCreatePluginCollectionAssignment", operation: "create_plugin_collection_assignment", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-collection-assignments/bulk-create", handler: "HTTPNetworkScopedRequest.handleBulkCreatePluginCollectionAssignments", operation: "bulk_create_plugin_collection_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-collection-assignments/reapply", handler: "HTTPNetworkScopedRequest.handleReapplyPluginCollectionAssignments", operation: "reapply_plugin_collection_assignments", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-collection-plugins", handler: "HTTPNetworkScopedRequest.handleCreatePluginCollectionPlugin", operation: "create_plugin_collection_plugin", permissionResource: "ResourcePlugins", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugin-collections", handler: "HTTPNetworkScopedRequest.handleCreatePluginCollection", operation: "create_plugin_collection", permissionResource: "ResourcePlugins", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/plugins", handler: "HTTPNetworkScopedRequest.handleCreatePlugin", operation: "create_plugin", permissionResource: "ResourcePlugins", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/secrets/encrypted", handler: "HTTPNetworkScopedRequest.handleCreateEncryptedSecret", operation: "create_encrypted_secret", permissionResource: "ResourceSecrets", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/secrets/encryption-key", handler: "HTTPNetworkScopedRequest.handleRegisterEncryptionKey", operation: "register_encryption_key", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/server-groups", handler: "HTTPNetworkScopedRequest.handleCreateServerGroup", operation: "create_server_group", permissionResource: "ResourceServerGroups", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/server-groups/convert-to-persistent", handler: "HTTPNetworkScopedRequest.handleConvertGroupToPersistent", operation: "convert_group_to_persistent", permissionResource: "ResourceServerGroups", permissionAction: "ActionDelete", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "POST", path: "/v0/server-groups/rolling-restart", handler: "HTTPNetworkScopedRequest.handleStartRollingRestart", operation: "start_rolling_restart"},
	{group: "scoped", method: "POST", path: "/v0/server-groups/start-queue", handler: "HTTPNetworkScopedRequest.handleQueueServerGroupStart", operation: "queue_server_group_start"},
	{group: "scoped", method: "POST", path: "/v0/server-groups/stop-all", handler: "HTTPNetworkScopedRequest.handleStopAllServers", operation: "stop_all_servers", permissionResource: "ResourceServerGroups", permissionAction: "ActionExecute", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "POST", path: "/v0/server-groups/workflows/manual", handler: "HTTPNetworkScopedRequest.handleExecuteServerGroupWorkflow", operation: "execute_server_group_workflow", permissionResource: "ResourceServerGroups", permissionAction: "ActionExecute", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "POST", path: "/v0/serverhost-gateway/resolve", handler: "HTTPNetworkScopedRequest.ResolveServerhostGateway", operation: "resolve_serverhost_gateway", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/serverhosts/register", handler: "HTTPNetworkScopedRequest.RegisterServerhost", operation: "register_serverhost", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/serverhosts/restart", handler: "HTTPNetworkScopedRequest.handleRestartServerhosts", operation: "restart_serverhosts", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "POST", path: "/v0/serverhosts/verify", handler: "HTTPNetworkScopedRequest.VerifyServerhost", operation: "verify_serverhost", permissionResource: "ResourceServerhosts", permissionAction: "ActionRead"},
	{group: "scoped", method: "POST", path: "/v0/servers/command", handler: "HTTPNetworkScopedRequest.handleServerCommand", operation: "send_command"},
	{group: "scoped", method: "POST", path: "/v0/servers/workflows/manual", handler: "HTTPNetworkScopedRequest.handleExecuteServerWorkflow", operation: "execute_server_workflow"},
	{group: "scoped", method: "PUT", path: "/v0/blueprints", handler: "HTTPNetworkScopedRequest.handleUpdateBlueprint", operation: "update_blueprint", permissionResource: "ResourceBlueprints", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/environment-variables", handler: "HTTPNetworkScopedRequest.handleUpdateEnvironmentVariable", operation: "update_environment_variable", permissionResource: "ResourceEnvironmentVariables", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/persistent-servers", handler: "HTTPNetworkScopedRequest.handleUpdatePersistentServer", operation: "update_persistent_server", permissionResource: "ResourcePersistentServers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/persistent-servers/properties", handler: "HTTPNetworkScopedRequest.handleUpdatePersistentServerProperties", operation: "update_persistent_server_properties", permissionResource: "ResourcePersistentServers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/players/properties", handler: "HTTPNetworkScopedRequest.handleUpdatePlayerProperties", operation: "update_player_properties", permissionResource: "ResourcePlayers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/players/sessions/settings", handler: "HTTPNetworkScopedRequest.handleUpdateClientSettings", operation: "update_client_settings", permissionResource: "ResourcePlayers", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/plugin-assignments", handler: "HTTPNetworkScopedRequest.handleUpdatePluginAssignment", operation: "update_plugin_assignment", permissionResource: "ResourcePluginAssignments", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/plugin-collections", handler: "HTTPNetworkScopedRequest.handleUpdatePluginCollection", operation: "update_plugin_collection", permissionResource: "ResourcePlugins", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/plugins", handler: "HTTPNetworkScopedRequest.handleUpdatePlugin", operation: "update_plugin", permissionResource: "ResourcePlugins", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/secrets/encrypted", handler: "HTTPNetworkScopedRequest.handleUpdateEncryptedSecret", operation: "update_encrypted_secret", permissionResource: "ResourceSecrets", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/server-groups", handler: "HTTPNetworkScopedRequest.handleUpdateServerGroup", operation: "update_server_group", permissionResource: "ResourceServerGroups", permissionAction: "ActionWrite", permissionResourceIDParam: "server_group_id"},
	{group: "scoped", method: "PUT", path: "/v0/server-groups/properties", handler: "HTTPNetworkScopedRequest.handleUpdateServerGroupProperties", operation: "update_server_group_properties", permissionResource: "ResourceServerGroups", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/serverhosts", handler: "HTTPNetworkScopedRequest.handleUpdateServerhost", operation: "update_serverhost", permissionResource: "ResourceServerhosts", permissionAction: "ActionWrite"},
	{group: "scoped", method: "PUT", path: "/v0/servers/properties", handler: "HTTPNetworkScopedRequest.handleUpdateServerProperties", operation: "update_server_properties"},
	{group: "scoped-no-timeout", method: "GET", path: "/v0/metrics/logs/stream", handler: "HTTPNetworkScopedRequest.handleMetricsLogsStream", operation: "stream_logs", permissionResource: "ResourceMetrics", permissionAction: "ActionRead"},
}

func assertRouteContract(t *testing.T, want, got []routeInventoryEntry) {
	t.Helper()

	actual := make(map[string]routeInventoryEntry, len(got))
	for _, route := range got {
		key := route.method + " " + route.path
		if previous, exists := actual[key]; exists {
			t.Errorf("registered route %q is duplicated:\nfirst:  %+v\nsecond: %+v", key, previous, route)
			continue
		}
		actual[key] = route
	}

	expected := make(map[string]struct{}, len(want))
	for _, route := range want {
		key := route.method + " " + route.path
		if _, exists := expected[key]; exists {
			t.Fatalf("expected route contract duplicates %q", key)
		}
		expected[key] = struct{}{}

		registered, exists := actual[key]
		if !exists {
			t.Errorf("required route %q is not registered; want %+v", key, route)
			continue
		}
		if registered != route {
			t.Errorf("route %q contract changed:\nwant: %+v\ngot:  %+v", key, route, registered)
		}
	}

	for key, route := range actual {
		if _, exists := expected[key]; !exists {
			t.Errorf("unexpected route %q is registered: %+v", key, route)
		}
	}
}
