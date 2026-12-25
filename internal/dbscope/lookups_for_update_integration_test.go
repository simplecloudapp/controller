//go:build integration

package dbscope

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginAndBlueprintLookupsForUpdateReturnOnlyOwnerRows(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()

		blueprint, err := f.owner.GetBlueprint(ctx, f.ownerBlueprint)
		require.NoError(t, err)
		lockedBlueprint, err := f.owner.GetBlueprintForUpdate(ctx, f.ownerBlueprint)
		require.NoError(t, err)
		assert.Equal(t, blueprint, lockedBlueprint)
		_, err = f.owner.GetBlueprintForUpdate(ctx, f.otherBlueprint)
		assert.ErrorIs(t, err, pgx.ErrNoRows)

		plugin, err := f.owner.GetPlugin(ctx, f.ownerPlugin)
		require.NoError(t, err)
		lockedPlugin, err := f.owner.GetPluginForUpdate(ctx, f.ownerPlugin)
		require.NoError(t, err)
		assert.Equal(t, plugin, lockedPlugin)
		_, err = f.owner.GetPluginForUpdate(ctx, f.otherPlugin)
		assert.ErrorIs(t, err, pgx.ErrNoRows)

		assignment, err := f.owner.GetPluginAssignment(ctx, f.ownerGroupAssignment)
		require.NoError(t, err)
		lockedAssignment, err := f.owner.GetPluginAssignmentForUpdate(ctx, f.ownerGroupAssignment)
		require.NoError(t, err)
		assert.Equal(t, assignment, lockedAssignment)
		_, err = f.owner.GetPluginAssignmentForUpdate(ctx, f.otherGroupAssignment)
		assert.ErrorIs(t, err, pgx.ErrNoRows)

		collection, err := f.owner.GetPluginCollection(ctx, f.ownerCollection)
		require.NoError(t, err)
		lockedCollection, err := f.owner.GetPluginCollectionForUpdate(ctx, f.ownerCollection)
		require.NoError(t, err)
		assert.Equal(t, collection, lockedCollection)
		_, err = f.owner.GetPluginCollectionForUpdate(ctx, f.otherCollection)
		assert.ErrorIs(t, err, pgx.ErrNoRows)

		member, err := f.owner.GetPluginCollectionPlugin(ctx, f.ownerCollectionPlugin)
		require.NoError(t, err)
		lockedMember, err := f.owner.GetPluginCollectionPluginForUpdate(ctx, f.ownerCollectionPlugin)
		require.NoError(t, err)
		assert.Equal(t, member, lockedMember)
		_, err = f.owner.GetPluginCollectionPluginForUpdate(ctx, f.otherCollectionPlugin)
		assert.ErrorIs(t, err, pgx.ErrNoRows)

		collectionAssignment, err := f.owner.GetPluginCollectionAssignment(ctx, f.ownerCollectionGroup)
		require.NoError(t, err)
		lockedCollectionAssignment, err := f.owner.GetPluginCollectionAssignmentForUpdate(ctx, f.ownerCollectionGroup)
		require.NoError(t, err)
		assert.Equal(t, collectionAssignment, lockedCollectionAssignment)
		_, err = f.owner.GetPluginCollectionAssignmentForUpdate(ctx, f.otherCollectionGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows)
	})
}
