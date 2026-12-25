package audit

// Every audited action. An action's name is stored in each event and is what
// the dashboard filters by, so a name is permanent: renaming one splits its
// history between the old name and the new. The part before the dot is also
// stored as the event's resource_type. The names are written out here rather
// than built from auth.Resource so that renaming a permission cannot rename
// an action or a resource type. Add new actions to Actions as well.
const (
	ActionServerGroupsCreate               Action = "server_groups.create"
	ActionServerGroupsUpdate               Action = "server_groups.update"
	ActionServerGroupsDelete               Action = "server_groups.delete"
	ActionServerGroupsStopAll              Action = "server_groups.stop_all"
	ActionServerGroupsRunWorkflow          Action = "server_groups.run_workflow"
	ActionServerGroupsQueueStart           Action = "server_groups.queue_start"
	ActionServerGroupsClearStartQueue      Action = "server_groups.clear_start_queue"
	ActionServerGroupsStartRollingRestart  Action = "server_groups.start_rolling_restart"
	ActionServerGroupsCancelRollingRestart Action = "server_groups.cancel_rolling_restart"
	ActionServerGroupsConvertToPersistent  Action = "server_groups.convert_to_persistent"

	ActionServersUpdate      Action = "servers.update"
	ActionServersDelete      Action = "servers.delete"
	ActionServersStop        Action = "servers.stop"
	ActionServersRunWorkflow Action = "servers.run_workflow"
	ActionServersSendCommand Action = "servers.send_command"

	ActionPersistentServersCreate         Action = "persistent_servers.create"
	ActionPersistentServersUpdate         Action = "persistent_servers.update"
	ActionPersistentServersDelete         Action = "persistent_servers.delete"
	ActionPersistentServersRunWorkflow    Action = "persistent_servers.run_workflow"
	ActionPersistentServersConvertToGroup Action = "persistent_servers.convert_to_group"

	ActionBlueprintsCreate Action = "blueprints.create"
	ActionBlueprintsUpdate Action = "blueprints.update"
	ActionBlueprintsDelete Action = "blueprints.delete"

	// Plugin collections have no resource type of their own: their events are
	// plugins actions on the collection.
	ActionPluginsCreate                 Action = "plugins.create"
	ActionPluginsUpdate                 Action = "plugins.update"
	ActionPluginsDelete                 Action = "plugins.delete"
	ActionPluginsCreateCollection       Action = "plugins.create_collection"
	ActionPluginsUpdateCollection       Action = "plugins.update_collection"
	ActionPluginsDeleteCollection       Action = "plugins.delete_collection"
	ActionPluginsAddCollectionPlugin    Action = "plugins.add_collection_plugin"
	ActionPluginsRemoveCollectionPlugin Action = "plugins.remove_collection_plugin"

	ActionPluginAssignmentsCreate              Action = "plugin_assignments.create"
	ActionPluginAssignmentsUpdate              Action = "plugin_assignments.update"
	ActionPluginAssignmentsDelete              Action = "plugin_assignments.delete"
	ActionPluginAssignmentsInstallCollection   Action = "plugin_assignments.install_collection"
	ActionPluginAssignmentsUninstallCollection Action = "plugin_assignments.uninstall_collection"
	ActionPluginAssignmentsReapplyCollection   Action = "plugin_assignments.reapply_collection"

	ActionEnvironmentVariablesCreate Action = "environment_variables.create"
	ActionEnvironmentVariablesUpdate Action = "environment_variables.update"
	ActionEnvironmentVariablesDelete Action = "environment_variables.delete"

	ActionSecretsCreate              Action = "secrets.create"
	ActionSecretsUpdate              Action = "secrets.update"
	ActionSecretsDelete              Action = "secrets.delete"
	ActionSecretsDeleteEncryptionKey Action = "secrets.delete_encryption_key"

	// API keys have no resource type of their own: their events are networks
	// actions on the key's network.
	ActionNetworksCreate       Action = "networks.create"
	ActionNetworksUpdate       Action = "networks.update"
	ActionNetworksDelete       Action = "networks.delete"
	ActionNetworksCreateAPIKey Action = "networks.create_api_key"
	ActionNetworksDeleteAPIKey Action = "networks.delete_api_key"

	ActionServerhostsRegister              Action = "serverhosts.register"
	ActionServerhostsUpdate                Action = "serverhosts.update"
	ActionServerhostsDeactivate            Action = "serverhosts.deactivate"
	ActionServerhostsReactivate            Action = "serverhosts.reactivate"
	ActionServerhostsDelete                Action = "serverhosts.delete"
	ActionServerhostsRegisterEncryptionKey Action = "serverhosts.register_encryption_key"
	ActionServerhostsRestart               Action = "serverhosts.restart"
)

// Actions returns every audited action. Tests use it to pin the names and to
// check that a route declares each one.
func Actions() []Action {
	return []Action{
		ActionServerGroupsCreate,
		ActionServerGroupsUpdate,
		ActionServerGroupsDelete,
		ActionServerGroupsStopAll,
		ActionServerGroupsRunWorkflow,
		ActionServerGroupsQueueStart,
		ActionServerGroupsClearStartQueue,
		ActionServerGroupsStartRollingRestart,
		ActionServerGroupsCancelRollingRestart,
		ActionServerGroupsConvertToPersistent,

		ActionServersUpdate,
		ActionServersDelete,
		ActionServersStop,
		ActionServersRunWorkflow,
		ActionServersSendCommand,

		ActionPersistentServersCreate,
		ActionPersistentServersUpdate,
		ActionPersistentServersDelete,
		ActionPersistentServersRunWorkflow,
		ActionPersistentServersConvertToGroup,

		ActionBlueprintsCreate,
		ActionBlueprintsUpdate,
		ActionBlueprintsDelete,

		ActionPluginsCreate,
		ActionPluginsUpdate,
		ActionPluginsDelete,
		ActionPluginsCreateCollection,
		ActionPluginsUpdateCollection,
		ActionPluginsDeleteCollection,
		ActionPluginsAddCollectionPlugin,
		ActionPluginsRemoveCollectionPlugin,

		ActionPluginAssignmentsCreate,
		ActionPluginAssignmentsUpdate,
		ActionPluginAssignmentsDelete,
		ActionPluginAssignmentsInstallCollection,
		ActionPluginAssignmentsUninstallCollection,
		ActionPluginAssignmentsReapplyCollection,

		ActionEnvironmentVariablesCreate,
		ActionEnvironmentVariablesUpdate,
		ActionEnvironmentVariablesDelete,

		ActionSecretsCreate,
		ActionSecretsUpdate,
		ActionSecretsDelete,
		ActionSecretsDeleteEncryptionKey,

		ActionNetworksCreate,
		ActionNetworksUpdate,
		ActionNetworksDelete,
		ActionNetworksCreateAPIKey,
		ActionNetworksDeleteAPIKey,

		ActionServerhostsRegister,
		ActionServerhostsUpdate,
		ActionServerhostsDeactivate,
		ActionServerhostsReactivate,
		ActionServerhostsDelete,
		ActionServerhostsRegisterEncryptionKey,
		ActionServerhostsRestart,
	}
}
