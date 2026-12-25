//go:build integration

package dbscope

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// TestPluginBlueprintLockLookupsBlockConcurrentWrites checks that the locking
// lookups audited plugin and blueprint writes use to read a row's values hold
// the row until their transaction ends, so a concurrent write cannot change it
// between the read and the audited write.
func TestPluginBlueprintLockLookupsBlockConcurrentWrites(t *testing.T) {
	database := pluginBlueprintLockDatabase(t)
	var (
		networkID              = fixtureUUID(t, 5001)
		blueprintID            = fixtureUUID(t, 5002)
		pluginID               = fixtureUUID(t, 5003)
		collectionID           = fixtureUUID(t, 5004)
		memberID               = fixtureUUID(t, 5005)
		groupID                = fixtureUUID(t, 5006)
		assignmentID           = fixtureUUID(t, 5007)
		collectionAssignmentID = fixtureUUID(t, 5008)
	)
	for _, seed := range []struct {
		sql       string
		arguments []any
	}{
		{`INSERT INTO mc_networks (id, name) VALUES ($1, 'lock-network')`, []any{networkID}},
		{`INSERT INTO blueprints
			(id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version)
			VALUES ($1, $2, 'lock-blueprint', 'paper', '1.21', 'https://example.test/server.jar', 'paper', 'latest')`,
			[]any{blueprintID, networkID}},
		{`INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
			VALUES ($1, $2, 'lock-plugin', 'URL', 'https://example.test/plugin.jar')`, []any{pluginID, networkID}},
		{`INSERT INTO plugin_collections (id, mc_network_id, name) VALUES ($1, $2, 'lock-collection')`,
			[]any{collectionID, networkID}},
		{`INSERT INTO plugin_collection_plugins (id, mc_network_id, plugin_collection_id, plugin_id, version, required)
			VALUES ($1, $2, $3, $4, '1.0', false)`, []any{memberID, networkID, collectionID, pluginID}},
		{`INSERT INTO server_groups
			(id, mc_network_id, name, type, min_memory, max_memory, max_players, priority, tags, properties,
			 deployment_strategy, deployment_config, scaling_config, workflows_config, source_type, image, active)
			VALUES ($1, $2, 'lock-group', 'GAME', 512, 1024, 20, 0, ARRAY[]::text[], '{}',
			 'RECREATE', '{}', '{}', '{}', 'image', 'example/server:v1', false)`, []any{groupID, networkID}},
		{`INSERT INTO plugin_assignments (id, mc_network_id, plugin_id, server_group_id, version, required)
			VALUES ($1, $2, $3, $4, '1.0', false)`, []any{assignmentID, networkID, pluginID, groupID}},
		{`INSERT INTO plugin_collection_assignments (id, mc_network_id, plugin_collection_id, server_group_id)
			VALUES ($1, $2, $3, $4)`, []any{collectionAssignmentID, networkID, collectionID, groupID}},
	} {
		_, err := database.Pool().Exec(t.Context(), seed.sql, seed.arguments...)
		require.NoError(t, err, "seed %s", seed.sql)
	}

	for _, test := range []struct {
		name  string
		lock  func(context.Context, NetworkQueries) error
		write func(context.Context, NetworkQueries) error
	}{
		{
			name: "blueprint",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetBlueprintForUpdate(ctx, blueprintID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdateBlueprint(ctx, db.UpdateBlueprintByNetworkParams{
					ID: blueprintID, Name: "renamed-blueprint", Configurator: "paper", MinecraftVersion: "1.21",
					ServerUrl: "https://example.test/server.jar", ServerSoftware: "paper", SoftwareVersion: "latest",
					RuntimeConfig: []byte(`{}`), WorkflowSteps: []string{},
				})
				return err
			},
		},
		{
			name: "plugin",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetPluginForUpdate(ctx, pluginID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdatePlugin(ctx, db.UpdatePluginByNetworkParams{
					ID: pluginID, Name: "renamed-plugin", SourceType: "URL", SourceValue: "https://example.test/plugin.jar",
				})
				return err
			},
		},
		{
			name: "plugin collection",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetPluginCollectionForUpdate(ctx, collectionID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdatePluginCollection(ctx, db.UpdatePluginCollectionByNetworkParams{
					ID: collectionID, Name: "renamed-collection",
				})
				return err
			},
		},
		{
			name: "plugin assignment",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetPluginAssignmentForUpdate(ctx, assignmentID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdatePluginAssignment(ctx, db.UpdatePluginAssignmentByNetworkParams{
					ID: assignmentID, PluginID: pluginID, Version: pgtype.Text{String: "2.0", Valid: true},
				})
				return err
			},
		},
		{
			name: "plugin collection member",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetPluginCollectionPluginForUpdate(ctx, memberID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				return queries.DeletePluginCollectionPlugin(ctx, memberID)
			},
		},
		{
			name: "plugin collection assignment",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetPluginCollectionAssignmentForUpdate(ctx, collectionAssignmentID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				return queries.DeletePluginCollectionAssignment(ctx, collectionAssignmentID)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			pluginBlueprintLockRequireBlocks(t, database, networkID, test.lock, test.write)
		})
	}
}

// pluginBlueprintLockDatabase returns a cloned database, so rows can be
// committed and seen by more than one connection.
func pluginBlueprintLockDatabase(t *testing.T) *testsupport.Database {
	t.Helper()
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err, "clone database")
	t.Cleanup(func() { require.NoError(t, cleanup(), "drop cloned database") })
	return database
}

// pluginBlueprintLockRequireBlocks runs lock in one transaction and checks
// that write, run on another connection, waits for that transaction and then
// succeeds once it ends.
func pluginBlueprintLockRequireBlocks(
	t *testing.T,
	database *testsupport.Database,
	networkID pgtype.UUID,
	lock, write func(context.Context, NetworkQueries) error,
) {
	t.Helper()
	holder, err := database.Pool().Begin(t.Context())
	require.NoError(t, err, "begin lock holder")
	t.Cleanup(func() { _ = rollbackLockTransaction(holder) })
	require.NoError(t, lock(t.Context(), NewNetworkQueries(holder, networkID)), "take the row lock")

	written := make(chan error, 1)
	go func() { written <- write(t.Context(), NewNetworkQueries(database.Pool(), networkID)) }()

	holderPID := holder.Conn().PgConn().PID()
	deadline := time.After(5 * time.Second)
	for blocked := false; !blocked; {
		select {
		case err := <-written:
			t.Fatalf("the write did not wait for the row lock (err: %v)", err)
		case <-deadline:
			t.Fatal("the write never waited for the row lock")
		case <-time.After(10 * time.Millisecond):
		}
		var waiters int
		require.NoError(t, database.Pool().QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND $1 = ANY(pg_blocking_pids(pid))`,
			holderPID).Scan(&waiters))
		blocked = waiters > 0
	}

	rollbackTransaction(t, holder)
	select {
	case err := <-written:
		require.NoError(t, err, "the write proceeds once the lock is released")
	case <-time.After(5 * time.Second):
		t.Fatal("the write did not finish after the lock was released")
	}
}
