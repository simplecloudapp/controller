//go:build integration

package dbscope

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginQueriesEnforceScopedCRUDAndProviderVariantUniqueness(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		plugin, err := f.owner.GetPlugin(ctx, f.ownerPlugin)
		require.NoError(t, err, "get own plugin")
		assert.Equal(t, f.ownerNetwork, plugin.McNetworkID, "plugin network")
		_, err = f.owner.GetPlugin(ctx, f.otherPlugin)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network plugin must be invisible")
		byDetails, err := f.owner.GetPluginByDetails(ctx, "shared-plugin", "hangar", "owner")
		require.NoError(t, err, "get plugin by full provider identity")
		assert.Equal(t, f.ownerPlugin, byDetails.ID, "provider identity lookup")
		list, err := f.owner.ListPlugins(ctx)
		require.NoError(t, err, "list plugins")
		assert.Equal(t, []string{"alpha-plugin", "shared-plugin"}, pluginNames(list),
			"plugins must be scoped and alphabetically ordered")

		created, err := f.owner.CreatePlugin(ctx, db.CreatePluginParams{
			McNetworkID: f.otherNetwork,
			Name:        "shared-plugin",
			SourceType:  "url",
			SourceValue: "variant",
		})
		require.NoError(t, err, "same name with a distinct provider variant is allowed")
		assert.Equal(t, f.ownerNetwork, created.McNetworkID, "scope overrides caller network on create")
		assertConstraintCode(t, f.database, "23505", func() error {
			_, createErr := f.owner.CreatePlugin(ctx, db.CreatePluginParams{
				Name: "shared-plugin", SourceType: "url", SourceValue: "variant",
			})
			return createErr
		})

		updated, err := f.owner.UpdatePlugin(ctx, db.UpdatePluginByNetworkParams{
			ID: created.ID, Name: "updated-plugin", SourceType: "url", SourceValue: "variant",
		})
		require.NoError(t, err, "update own plugin")
		assert.Equal(t, "updated-plugin", updated.Name, "updated name")
		_, err = f.owner.UpdatePlugin(ctx, db.UpdatePluginByNetworkParams{
			ID: f.otherPlugin, Name: "stolen", SourceType: "url", SourceValue: "stolen",
		})
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network plugin update must expose no row")
		require.NoError(t, f.owner.DeletePlugin(ctx, f.otherPlugin), "cross-network plugin delete")
		_, err = f.other.GetPlugin(ctx, f.otherPlugin)
		assert.NoError(t, err, "other tenant plugin must remain")
		require.NoError(t, f.owner.DeletePlugin(ctx, created.ID), "delete owner plugin")
		_, err = f.owner.GetPlugin(ctx, created.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner plugin delete must remove the exact row")
	})
}

func TestPluginAssignmentsEnforceTargetScopeNullabilityAndIdempotency(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		assignment, err := f.owner.GetPluginAssignment(ctx, f.ownerGroupAssignment)
		require.NoError(t, err, "get own plugin assignment")
		assert.True(t, assignment.ServerGroupID.Valid, "group target must be present")
		assert.False(t, assignment.PersistentServerID.Valid, "persistent target must be absent")
		_, err = f.owner.GetPluginAssignment(ctx, f.otherGroupAssignment)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network assignment must be invisible")

		updated, err := f.owner.UpdatePluginAssignment(ctx, db.UpdatePluginAssignmentByNetworkParams{
			ID: f.ownerGroupAssignment, PluginID: f.ownerPlugin, Version: pgtype.Text{}, Required: true,
		})
		require.NoError(t, err, "update own assignment")
		assert.False(t, updated.Version.Valid, "invalid nullable text must store SQL NULL")
		assert.True(t, updated.Required, "required flag update")
		_, err = f.owner.UpdatePluginAssignment(ctx, db.UpdatePluginAssignmentByNetworkParams{
			ID: f.otherGroupAssignment, PluginID: f.ownerPlugin,
		})
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network assignment update must expose no row")
		require.NoError(t, f.owner.AcquirePluginTargetLock(ctx, "server_group", f.ownerGroup),
			"transaction-scoped advisory lock")

		args := db.CreatePluginAssignmentIfNotExistsParams{
			PluginID: f.ownerPluginTwo, ServerGroupID: f.ownerGroup,
			Version: pgtype.Text{String: "", Valid: true},
		}
		inserted, err := f.owner.CreatePluginAssignmentIfNotExists(ctx, args)
		require.NoError(t, err, "create missing assignment")
		require.Len(t, inserted, 1, "first idempotent insert")
		assert.Equal(t, f.ownerNetwork, inserted[0].McNetworkID, "inserted assignment network")
		assert.Equal(t, f.ownerPluginTwo, inserted[0].PluginID, "inserted assignment plugin")
		assert.Equal(t, f.ownerGroup, inserted[0].ServerGroupID, "inserted assignment target")
		inserted, err = f.owner.CreatePluginAssignmentIfNotExists(ctx, args)
		require.NoError(t, err, "repeat assignment insert")
		assert.Empty(t, inserted, "duplicate assignment must insert no row")
	})
}

func TestPluginAssignmentListsReturnExactScopedJoinedRowsInOrder(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		wantGroup := pluginAssignmentEvidence{
			id: f.ownerGroupAssignment, networkID: f.ownerNetwork, pluginID: f.ownerPlugin,
			serverGroupID: f.ownerGroup, pluginName: "shared-plugin",
			sourceType: "hangar", sourceValue: "owner",
		}
		wantPersistent := pluginAssignmentEvidence{
			id: f.ownerPersistentAssignment, networkID: f.ownerNetwork, pluginID: f.ownerPluginTwo,
			persistentServerID: f.ownerPersistent, version: pgtype.Text{String: "", Valid: true},
			required: true, pluginName: "alpha-plugin", sourceType: "url", sourceValue: "owner-two",
		}
		all, err := f.owner.ListPluginAssignmentsWithDetails(ctx)
		require.NoError(t, err, "list owner assignments with joined plugin details")
		assert.Equal(t, []pluginAssignmentEvidence{wantGroup, wantPersistent},
			pluginAssignmentListEvidence(all), "assignment list must return exact owner rows in created_at/ID order")
		otherRows, err := f.other.ListPluginAssignmentsWithDetails(ctx)
		require.NoError(t, err, "list collision rows in other tenant")
		assert.Len(t, otherRows, len(all), "other tenant fixture must have equal cardinality")

		groupRows, err := f.owner.GetPluginAssignmentsForServerGroup(ctx, f.ownerGroup)
		require.NoError(t, err, "list owner group assignments")
		assert.Equal(t, []pluginAssignmentEvidence{wantGroup}, pluginAssignmentGroupEvidence(groupRows),
			"group relation must return the exact owner assignment and joined plugin")
		persistentRows, err := f.owner.GetPluginAssignmentsForPersistentServer(ctx, f.ownerPersistent)
		require.NoError(t, err, "list owner persistent assignments")
		assert.Equal(t, []pluginAssignmentEvidence{wantPersistent}, pluginAssignmentPersistentEvidence(persistentRows),
			"persistent relation must return the exact owner assignment and joined plugin")
		crossRows, err := f.owner.GetPluginAssignmentsForServerGroup(ctx, f.otherGroup)
		require.NoError(t, err, "cross-network target follows empty-list contract")
		assert.Empty(t, crossRows, "cross-network group relation must be invisible")
	})
}

func TestPluginAssignmentBulkDeleteAndConstraintsCannotCrossNetworks(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		created, err := f.owner.CreatePluginAssignment(ctx, db.CreatePluginAssignmentParams{
			McNetworkID:   f.otherNetwork,
			PluginID:      f.ownerPluginTwo,
			ServerGroupID: f.ownerGroup,
			Version:       pgtype.Text{String: "", Valid: true},
		})
		require.NoError(t, err, "create owner assignment with overridden scope")
		assert.Equal(t, f.ownerNetwork, created.McNetworkID, "create scope")
		deleted, err := f.owner.BulkDeletePluginAssignments(
			ctx,
			[]pgtype.UUID{created.ID, created.ID, f.otherGroupAssignment},
		)
		require.NoError(t, err, "bulk delete owner and cross-network IDs")
		assert.Equal(t, []db.PluginAssignment{created}, deleted, "only the owner row may be deleted and returned")
		_, err = f.other.GetPluginAssignment(ctx, f.otherGroupAssignment)
		assert.NoError(t, err, "other tenant assignment must remain")
		require.NoError(t, f.owner.DeletePluginAssignment(ctx, f.otherGroupAssignment),
			"single cross-network delete follows zero-row success contract")
		owned, err := f.owner.CreatePluginAssignment(ctx, db.CreatePluginAssignmentParams{
			PluginID: f.ownerPluginTwo, ServerGroupID: f.ownerInactiveGroup,
		})
		require.NoError(t, err, "create owner assignment for single-delete evidence")
		assert.Equal(t, f.ownerNetwork, owned.McNetworkID, "single-delete fixture network")
		assert.Equal(t, f.ownerInactiveGroup, owned.ServerGroupID, "single-delete fixture target")
		require.NoError(t, f.owner.DeletePluginAssignment(ctx, owned.ID), "delete owner assignment")
		_, err = f.owner.GetPluginAssignment(ctx, owned.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "single delete must remove the exact owner assignment")

		assertConstraintCode(t, f.database, "23514", func() error {
			_, createErr := f.owner.CreatePluginAssignment(ctx, db.CreatePluginAssignmentParams{
				PluginID: f.ownerPlugin,
			})
			return createErr
		})
		assertConstraintCode(t, f.database, "23514", func() error {
			_, createErr := f.owner.CreatePluginAssignment(ctx, db.CreatePluginAssignmentParams{
				PluginID: f.ownerPlugin, ServerGroupID: f.ownerGroup, PersistentServerID: f.ownerPersistent,
			})
			return createErr
		})
		assertConstraintCode(t, f.database, "23503", func() error {
			_, createErr := f.owner.CreatePluginAssignment(ctx, db.CreatePluginAssignmentParams{
				PluginID: f.otherPlugin, ServerGroupID: f.ownerGroup,
			})
			return createErr
		})
	})
}

func TestPluginCollectionQueriesKeepMembershipAndAssignmentsScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		collection, err := f.owner.GetPluginCollection(ctx, f.ownerCollection)
		require.NoError(t, err, "get own collection")
		assert.Equal(t, f.ownerNetwork, collection.McNetworkID, "collection network")
		_, err = f.owner.GetPluginCollection(ctx, f.otherCollection)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network collection must be invisible")

		zeta, err := f.owner.CreatePluginCollection(ctx, db.CreatePluginCollectionParams{
			McNetworkID: f.otherNetwork, Name: "zeta-collection",
		})
		require.NoError(t, err, "create zeta collection")
		assert.Equal(t, f.ownerNetwork, zeta.McNetworkID, "collection create scope")
		_, err = f.owner.CreatePluginCollection(ctx, db.CreatePluginCollectionParams{Name: "alpha-collection"})
		require.NoError(t, err, "create alpha collection")
		collections, err := f.owner.ListPluginCollections(ctx)
		require.NoError(t, err, "list collections")
		assert.Equal(t,
			[]string{"alpha-collection", "shared-collection", "zeta-collection"},
			collectionNames(collections),
			"collection list must be scoped and ordered by name",
		)
		updated, err := f.owner.UpdatePluginCollection(ctx, db.UpdatePluginCollectionByNetworkParams{
			ID: f.ownerCollection, Name: "updated-collection",
		})
		require.NoError(t, err, "update own collection")
		assert.Equal(t, "updated-collection", updated.Name, "updated collection name")
		_, err = f.owner.UpdatePluginCollection(ctx, db.UpdatePluginCollectionByNetworkParams{
			ID: f.otherCollection, Name: "stolen",
		})
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network collection update must expose no row")
		require.NoError(t, f.owner.DeletePluginCollection(ctx, f.otherCollection),
			"cross-network collection delete follows zero-row success contract")
		_, err = f.other.GetPluginCollection(ctx, f.otherCollection)
		assert.NoError(t, err, "other tenant collection must remain")
		require.NoError(t, f.owner.DeletePluginCollection(ctx, zeta.ID), "delete owner collection")
		_, err = f.owner.GetPluginCollection(ctx, zeta.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner collection delete must remove the exact row")

		member, err := f.owner.GetPluginCollectionPlugin(ctx, f.ownerCollectionPlugin)
		require.NoError(t, err, "get own collection member")
		assert.False(t, member.Version.Valid, "nullable version starts absent")
		_, err = f.owner.GetPluginCollectionPlugin(ctx, f.otherCollectionPlugin)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network collection member must be invisible")
		crossMembers, err := f.owner.ListPluginCollectionPlugins(ctx, f.otherCollection)
		require.NoError(t, err, "cross collection follows empty-list contract")
		assert.Empty(t, crossMembers, "cross-network collection membership must be invisible")
	})
}

func TestPluginCollectionAssignmentTargetsAndDeletesStayScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		assignment, err := f.owner.GetPluginCollectionAssignment(ctx, f.ownerCollectionGroup)
		require.NoError(t, err, "get owner collection assignment")
		assert.Equal(t, f.ownerNetwork, assignment.McNetworkID, "assignment network")
		assert.Equal(t, f.ownerCollection, assignment.PluginCollectionID, "assignment collection")
		assert.Equal(t, f.ownerGroup, assignment.ServerGroupID, "assignment target")
		assert.False(t, assignment.PersistentServerID.Valid, "assignment persistent target must be absent")
		_, err = f.owner.GetPluginCollectionAssignment(ctx, f.otherCollectionGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network collection assignment must be invisible")

		all, err := f.owner.ListPluginCollectionAssignments(ctx)
		require.NoError(t, err, "list collection assignments")
		assert.ElementsMatch(t, ownerCollectionAssignmentEvidence(f), collectionAssignmentListEvidence(all),
			"list must return exact owner collection assignment identities and joined names")
		otherRows, err := f.other.ListPluginCollectionAssignments(ctx)
		require.NoError(t, err, "list other collision assignments")
		assert.Len(t, otherRows, len(all), "other tenant assignment fixture must have equal cardinality")
		groupRows, err := f.owner.GetPluginCollectionAssignmentsForServerGroup(ctx, f.ownerGroup)
		require.NoError(t, err, "list group collection assignments")
		assert.Equal(t, ownerCollectionAssignmentEvidence(f)[:1], collectionAssignmentGroupEvidence(groupRows),
			"owner group relation must include exact collection and target details")
		persistentRows, err := f.owner.GetPluginCollectionAssignmentsForPersistentServer(ctx, f.ownerPersistent)
		require.NoError(t, err, "list persistent collection assignments")
		assert.Equal(t, ownerCollectionAssignmentEvidence(f)[1:], collectionAssignmentPersistentEvidence(persistentRows),
			"owner persistent relation must include exact collection and target details")

		args := db.CreatePluginCollectionAssignmentIfNotExistsParams{
			PluginCollectionID: f.ownerCollection,
			ServerGroupID:      f.ownerInactiveGroup,
		}
		inserted, err := f.owner.CreatePluginCollectionAssignmentIfNotExists(ctx, args)
		require.NoError(t, err, "create missing collection assignment")
		require.Len(t, inserted, 1, "first collection assignment insert")
		assert.Equal(t, f.ownerNetwork, inserted[0].McNetworkID, "inserted collection assignment network")
		assert.Equal(t, f.ownerCollection, inserted[0].PluginCollectionID, "inserted collection")
		assert.Equal(t, f.ownerInactiveGroup, inserted[0].ServerGroupID, "inserted collection assignment target")
		inserted, err = f.owner.CreatePluginCollectionAssignmentIfNotExists(ctx, args)
		require.NoError(t, err, "repeat collection assignment")
		assert.Empty(t, inserted, "duplicate collection assignment must insert no row")

		require.NoError(t, f.owner.DeletePluginCollectionAssignment(ctx, f.otherCollectionGroup),
			"cross-network collection assignment delete")
		_, err = f.other.GetPluginCollectionAssignment(ctx, f.otherCollectionGroup)
		assert.NoError(t, err, "other tenant collection assignment must remain")
		require.NoError(t, f.owner.DeletePluginCollectionPlugin(ctx, f.otherCollectionPlugin),
			"cross-network member delete")
		_, err = f.other.GetPluginCollectionPlugin(ctx, f.otherCollectionPlugin)
		assert.NoError(t, err, "other tenant member must remain")
	})
}

func TestPluginCollectionAssignmentListUsesIDAsDeterministicTieBreak(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		lowerID := fixtureUUID(t, 4001)
		higherID := fixtureUUID(t, 4002)
		f.exec(t, "DELETE FROM plugin_collection_assignments WHERE mc_network_id = $1", f.ownerNetwork)
		f.exec(t, `INSERT INTO plugin_collection_assignments
			(id, mc_network_id, plugin_collection_id, server_group_id, persistent_server_id, created_at)
			VALUES ($1, $2, $3, $4, NULL, $5),
			       ($6, $2, $3, NULL, $7, $5)`,
			higherID, f.ownerNetwork, f.ownerCollection, f.ownerGroup, fixedFixtureTime(),
			lowerID, f.ownerPersistent)

		rows, err := f.owner.ListPluginCollectionAssignments(t.Context())
		require.NoError(t, err, "list deliberately scrambled collection assignments")
		require.Len(t, rows, 2, "list must contain the two owner assignments only")
		want := []collectionAssignmentEvidence{
			{
				id: lowerID, networkID: f.ownerNetwork, collectionID: f.ownerCollection,
				persistentServerID: f.ownerPersistent, collectionName: "shared-collection",
			},
			{
				id: higherID, networkID: f.ownerNetwork, collectionID: f.ownerCollection,
				serverGroupID: f.ownerGroup, collectionName: "shared-collection",
			},
		}
		assert.Equal(t, want, collectionAssignmentListEvidence(rows),
			"equal collection names and creation times must use assignment ID ascending as the final order")
	})
}

func TestPluginCollectionRelationshipCreatesAndSingleDeletesAreScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		createdAssignment, err := f.owner.CreatePluginCollectionAssignment(
			ctx,
			db.CreatePluginCollectionAssignmentParams{
				PluginCollectionID: f.ownerCollection, ServerGroupID: f.ownerInactiveGroup,
			},
		)
		require.NoError(t, err, "create owner collection assignment")
		assert.Equal(t, f.ownerNetwork, createdAssignment.McNetworkID, "assignment create network")
		assert.Equal(t, f.ownerCollection, createdAssignment.PluginCollectionID, "assignment create collection")
		assert.Equal(t, f.ownerInactiveGroup, createdAssignment.ServerGroupID, "assignment create target")
		require.NoError(t, f.owner.DeletePluginCollectionAssignment(ctx, createdAssignment.ID),
			"delete owner collection assignment")
		_, err = f.owner.GetPluginCollectionAssignment(ctx, createdAssignment.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner assignment delete must remove the exact row")

		temporaryCollection, err := f.owner.CreatePluginCollection(ctx, db.CreatePluginCollectionParams{
			Name: "temporary-member-collection",
		})
		require.NoError(t, err, "create owner collection for member delete")
		member, err := f.owner.CreatePluginCollectionPlugin(ctx, db.CreatePluginCollectionPluginParams{
			PluginCollectionID: temporaryCollection.ID, PluginID: f.ownerPlugin,
		})
		require.NoError(t, err, "create owner collection member")
		assert.Equal(t, f.ownerNetwork, member.McNetworkID, "member create network")
		assert.Equal(t, temporaryCollection.ID, member.PluginCollectionID, "member create collection")
		assert.Equal(t, f.ownerPlugin, member.PluginID, "member create plugin")
		require.NoError(t, f.owner.DeletePluginCollectionPlugin(ctx, member.ID), "delete owner member")
		_, err = f.owner.GetPluginCollectionPlugin(ctx, member.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner member delete must remove the exact row")
	})
}

func TestPluginCollectionConstraintsRejectAmbiguousAndCrossTenantRelations(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		assertConstraintCode(t, f.database, "23514", func() error {
			_, err := f.owner.CreatePluginCollectionAssignment(ctx, db.CreatePluginCollectionAssignmentParams{
				PluginCollectionID: f.ownerCollection,
			})
			return err
		})
		assertConstraintCode(t, f.database, "23514", func() error {
			_, err := f.owner.CreatePluginCollectionAssignment(ctx, db.CreatePluginCollectionAssignmentParams{
				PluginCollectionID: f.ownerCollection,
				ServerGroupID:      f.ownerGroup,
				PersistentServerID: f.ownerPersistent,
			})
			return err
		})
		assertConstraintCode(t, f.database, "23503", func() error {
			_, err := f.owner.CreatePluginCollectionPlugin(ctx, db.CreatePluginCollectionPluginParams{
				PluginCollectionID: f.ownerCollection,
				PluginID:           f.otherPlugin,
			})
			return err
		})
		assertConstraintCode(t, f.database, "23503", func() error {
			_, err := f.owner.CreatePluginCollectionAssignment(ctx, db.CreatePluginCollectionAssignmentParams{
				PluginCollectionID: f.otherCollection,
				ServerGroupID:      f.ownerGroup,
			})
			return err
		})
	})
}

func pluginNames(rows []db.Plugin) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

func collectionNames(rows []db.PluginCollection) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}
