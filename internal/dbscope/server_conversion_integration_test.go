//go:build integration

package dbscope

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversionSourceLookupStaysScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		source, err := f.owner.GetServerGroupForConversion(t.Context(), f.ownerGroup)
		require.NoError(t, err)
		expected, err := f.owner.GetServerGroup(t.Context(), f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, expected, source)
		_, err = f.owner.GetServerGroupForConversion(t.Context(), f.otherGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows)
		_, err = f.owner.GetServerGroupForConversion(t.Context(), fixtureUUID(t, 999))
		assert.ErrorIs(t, err, pgx.ErrNoRows)
	})
}

func TestConversionBlockersIncludeCleanupAndStayScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerGroupServer, "CLEANUP"))
		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerPersistentServer, "CLEANUP"))
		group, err := f.owner.GetGroupConversionBlockers(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{Servers: true}, group)
		persistent, err := f.owner.HasPersistentConversionServers(ctx, f.ownerPersistent)
		require.NoError(t, err)
		assert.True(t, persistent)
		hiddenPersistent, err := f.other.HasPersistentConversionServers(ctx, f.ownerPersistent)
		require.NoError(t, err)
		assert.False(t, hiddenPersistent, "another network's cleanup record must be invisible")

		require.NoError(t, f.owner.DeleteServer(ctx, f.ownerGroupServer))
		require.NoError(t, f.owner.DeleteServer(ctx, f.ownerPersistentServer))
		group, err = f.owner.GetGroupConversionBlockers(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{}, group)
		persistent, err = f.owner.HasPersistentConversionServers(ctx, f.ownerPersistent)
		require.NoError(t, err)
		assert.False(t, persistent)

		_, err = f.owner.CreateManualServerStart(ctx, db.CreateManualServerStartParams{ServerGroupID: f.ownerGroup})
		require.NoError(t, err)
		group, err = f.owner.GetGroupConversionBlockers(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{QueuedStarts: true}, group)
		require.NoError(t, f.owner.DeleteManualServerStartsForGroup(ctx, f.ownerGroup))
		require.NoError(t, f.owner.StartRollingRestart(ctx, f.ownerGroup))
		group, err = f.owner.GetGroupConversionBlockers(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{RollingRestart: true}, group)

		hidden, err := f.other.GetGroupConversionBlockers(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{}, hidden)
		hidden, err = f.owner.GetGroupConversionBlockers(ctx, f.otherGroup)
		require.NoError(t, err)
		assert.Equal(t, db.GetGroupConversionBlockersRow{}, hidden)
		persistent, err = f.owner.HasPersistentConversionServers(ctx, f.otherPersistent)
		require.NoError(t, err)
		assert.False(t, persistent)
	})
}

func TestConversionAssignmentsMoveBothWaysWithoutCrossingNetworks(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		require.NoError(t, f.owner.DeletePluginAssignment(ctx, f.ownerPersistentAssignment))
		require.NoError(t, f.owner.DeletePluginCollectionAssignment(ctx, f.ownerCollectionPersist))
		plugin, err := f.owner.GetPluginAssignment(ctx, f.ownerGroupAssignment)
		require.NoError(t, err)
		collection, err := f.owner.GetPluginCollectionAssignment(ctx, f.ownerCollectionGroup)
		require.NoError(t, err)
		foreignPlugin, err := f.other.GetPluginAssignment(ctx, f.otherGroupAssignment)
		require.NoError(t, err)

		require.NoError(t, f.owner.MoveGroupToPersistentAssignments(ctx, f.otherGroup, f.ownerPersistent))
		unchanged, err := f.other.GetPluginAssignment(ctx, f.otherGroupAssignment)
		require.NoError(t, err)
		assert.Equal(t, foreignPlugin, unchanged)
		assertConstraintCode(t, f.database, "23503", func() error {
			return f.owner.MoveGroupToPersistentAssignments(ctx, f.ownerGroup, f.otherPersistent)
		})
		require.NoError(t, f.owner.MoveGroupToPersistentAssignments(ctx, f.ownerGroup, f.ownerPersistent))
		movedPlugin, err := f.owner.GetPluginAssignment(ctx, plugin.ID)
		require.NoError(t, err)
		movedCollection, err := f.owner.GetPluginCollectionAssignment(ctx, collection.ID)
		require.NoError(t, err)
		assert.False(t, movedPlugin.ServerGroupID.Valid)
		assert.False(t, movedCollection.ServerGroupID.Valid)
		assert.Equal(t, f.ownerPersistent, movedPlugin.PersistentServerID)
		assert.Equal(t, f.ownerPersistent, movedCollection.PersistentServerID)
		// Apart from ownership and update time, moving must preserve every column.
		movedPlugin.ServerGroupID, movedPlugin.PersistentServerID, movedPlugin.UpdatedAt = plugin.ServerGroupID, plugin.PersistentServerID, plugin.UpdatedAt
		movedCollection.ServerGroupID, movedCollection.PersistentServerID, movedCollection.UpdatedAt = collection.ServerGroupID, collection.PersistentServerID, collection.UpdatedAt
		assert.Equal(t, plugin, movedPlugin)
		assert.Equal(t, collection, movedCollection)

		require.NoError(t, f.owner.MovePersistentToGroupAssignments(ctx, f.otherPersistent, f.ownerGroup))
		assertConstraintCode(t, f.database, "23503", func() error {
			return f.owner.MovePersistentToGroupAssignments(ctx, f.ownerPersistent, f.otherGroup)
		})
		require.NoError(t, f.owner.MovePersistentToGroupAssignments(ctx, f.ownerPersistent, f.ownerGroup))
		restoredPlugin, err := f.owner.GetPluginAssignment(ctx, plugin.ID)
		require.NoError(t, err)
		restoredCollection, err := f.owner.GetPluginCollectionAssignment(ctx, collection.ID)
		require.NoError(t, err)
		restoredPlugin.UpdatedAt = plugin.UpdatedAt
		restoredCollection.UpdatedAt = collection.UpdatedAt
		assert.Equal(t, plugin, restoredPlugin)
		assert.Equal(t, collection, restoredCollection)
	})
}
