package audit

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestActionNamesAreStable pins every action name as stored text. A failure
// here means stored events and dashboard filters would stop matching: add a
// new action to this list, but do not change or remove an existing one
// without deciding what happens to the rows that already carry it.
func TestActionNamesAreStable(t *testing.T) {
	t.Parallel()

	want := []string{
		"server_groups.create",
		"server_groups.update",
		"server_groups.delete",
		"server_groups.stop_all",
		"server_groups.run_workflow",
		"server_groups.queue_start",
		"server_groups.clear_start_queue",
		"server_groups.start_rolling_restart",
		"server_groups.cancel_rolling_restart",
		"server_groups.convert_to_persistent",

		"servers.update",
		"servers.delete",
		"servers.stop",
		"servers.run_workflow",
		"servers.send_command",

		"persistent_servers.create",
		"persistent_servers.update",
		"persistent_servers.delete",
		"persistent_servers.run_workflow",
		"persistent_servers.convert_to_group",

		"blueprints.create",
		"blueprints.update",
		"blueprints.delete",

		"plugins.create",
		"plugins.update",
		"plugins.delete",
		"plugins.create_collection",
		"plugins.update_collection",
		"plugins.delete_collection",
		"plugins.add_collection_plugin",
		"plugins.remove_collection_plugin",

		"plugin_assignments.create",
		"plugin_assignments.update",
		"plugin_assignments.delete",
		"plugin_assignments.install_collection",
		"plugin_assignments.uninstall_collection",
		"plugin_assignments.reapply_collection",

		"environment_variables.create",
		"environment_variables.update",
		"environment_variables.delete",

		"secrets.create",
		"secrets.update",
		"secrets.delete",
		"secrets.delete_encryption_key",

		"networks.create",
		"networks.update",
		"networks.delete",
		"networks.create_api_key",
		"networks.delete_api_key",

		"serverhosts.register",
		"serverhosts.update",
		"serverhosts.deactivate",
		"serverhosts.reactivate",
		"serverhosts.delete",
		"serverhosts.register_encryption_key",
		"serverhosts.restart",
	}

	got := make([]string, 0, len(want))
	for _, action := range Actions() {
		require.True(t, action.valid(), "%q is not <resource>.<verb>", action)
		got = append(got, string(action))
	}
	require.Equal(t, want, got)
}
