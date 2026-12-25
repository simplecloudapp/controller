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

func TestServerGroupQueriesCoverScopedCRUDFiltersAndUsage(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		group, err := f.owner.GetServerGroup(ctx, f.ownerGroup)
		require.NoError(t, err, "get own server group")
		assert.Equal(t, "shared-group", group.Name, "own group value")
		locked, err := f.owner.GetServerGroupForUpdate(ctx, f.ownerGroup)
		require.NoError(t, err)
		assert.Equal(t, group, locked)
		_, err = f.owner.GetServerGroupForUpdate(ctx, f.otherGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows)
		byName, err := f.owner.GetServerGroupByName(ctx, "SHARED-GROUP")
		require.NoError(t, err, "case-insensitive scoped group lookup")
		assert.Equal(t, f.ownerGroup, byName.ID, "name lookup must resolve owner group")
		_, err = f.owner.GetServerGroup(ctx, f.otherGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network group must be invisible")

		all, err := f.owner.ListServerGroups(ctx)
		require.NoError(t, err, "list owner groups")
		assert.ElementsMatch(t, []pgtype.UUID{f.ownerGroup, f.ownerInactiveGroup}, groupIDs(all),
			"list must exclude other network")
		directActive, err := f.owner.ListServerGroupsByActive(ctx, true)
		require.NoError(t, err, "list active groups through direct scoped method")
		assert.Equal(t, []pgtype.UUID{f.ownerGroup}, groupIDs(directActive),
			"direct active list must return the exact owner group")
		active, err := f.owner.ListServerGroupsFiltered(ctx, boolPointer(true), nil)
		require.NoError(t, err, "list active groups with nil permissions")
		assert.Equal(t, []pgtype.UUID{f.ownerGroup}, groupIDs(active), "active filter")
		allowed, err := f.owner.ListServerGroupsFiltered(
			ctx,
			nil,
			[]pgtype.UUID{f.ownerInactiveGroup, f.ownerInactiveGroup, f.otherGroup},
		)
		require.NoError(t, err, "list duplicate/cross-network allowed IDs")
		assert.Equal(t, []pgtype.UUID{f.ownerInactiveGroup}, groupIDs(allowed), "allowed IDs stay scoped")

		usage, err := f.owner.GetServerGroupTotalUsage(ctx, f.ownerGroup)
		require.NoError(t, err, "get group usage")
		assert.Equal(t, int64(1), usage, "own group usage")
		crossUsage, err := f.owner.GetServerGroupTotalUsage(ctx, f.otherGroup)
		require.NoError(t, err, "cross-network usage follows zero contract")
		assert.Zero(t, crossUsage, "other tenant usage must not leak")
		stats, err := f.owner.GetServerGroupStats(
			ctx,
			[]pgtype.UUID{f.ownerGroup, f.ownerGroup, f.otherGroup},
		)
		require.NoError(t, err, "get scoped group stats with duplicate/cross-network IDs")
		require.Len(t, stats, 1, "only owner group state aggregate is visible")
		assert.Equal(t, f.ownerGroup, stats[0].ServerGroupID, "owner group aggregate")
		running, err := f.owner.GetRunningServersByGroups(
			ctx,
			[]pgtype.UUID{f.ownerGroup, f.otherGroup},
		)
		require.NoError(t, err, "get scoped running servers")
		require.Len(t, running, 1, "cross-network running server must be excluded")
		assert.Equal(t, f.ownerGroupServer, running[0].ID, "owner running server")
	})
}

func TestServerGroupMutationsAndNullableCollectionsStayScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		update := groupUpdateParams(f.ownerGroup)
		update.Name = "updated-group"
		updated, err := f.owner.UpdateServerGroup(ctx, update)
		require.NoError(t, err, "update own group")
		assert.Equal(t, f.ownerNetwork, updated.McNetworkID, "scope must override caller network")
		assert.Equal(t, "updated-group", updated.Name, "update result must contain the deliberate name change")
		reloaded, err := f.owner.GetServerGroup(ctx, f.ownerGroup)
		require.NoError(t, err, "reload updated owner group")
		assert.Equal(t, "updated-group", reloaded.Name, "updated name must persist in PostgreSQL")
		assert.Equal(t, f.ownerNetwork, reloaded.McNetworkID, "updated group must retain its owner")

		cross := groupUpdateParams(f.otherGroup)
		cross.Name = "stolen"
		_, err = f.owner.UpdateServerGroup(ctx, cross)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network update must expose no row")
		other, err := f.other.GetServerGroup(ctx, f.otherGroup)
		require.NoError(t, err, "read cross-network group")
		assert.Equal(t, "shared-group", other.Name, "cross-network group must remain unchanged")
		assert.Equal(t, f.otherNetwork, other.McNetworkID, "cross-network group must retain its owner")

		patch := groupPatchParams(f.ownerGroup)
		patch.Name = "updated-group"
		patch.Tags = []string{}
		patch.Properties = nil
		patched, err := f.owner.PatchServerGroup(ctx, patch)
		require.NoError(t, err, "patch own group")
		assert.Empty(t, patched.Tags, "empty array must clear tags")
		assert.JSONEq(t, `{"motd":"owner"}`, string(patched.Properties), "nil JSON must preserve existing value")
		assert.False(t, patched.BlueprintID.Valid, "image source keeps nullable blueprint absent")
		assert.Equal(t, "owner:image", patched.Image.String, "image relationship must remain present")

		require.NoError(t, f.owner.DeleteServerGroup(ctx, f.otherGroup),
			"cross-network delete follows zero-row success contract")
		_, err = f.other.GetServerGroup(ctx, f.otherGroup)
		assert.NoError(t, err, "cross-network delete must not remove other tenant group")
	})
}

func TestResourceSingleDeletesRemoveOnlyExactOwnerRows(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		group, err := f.owner.CreateServerGroup(ctx, createGroupParams("delete-group"))
		require.NoError(t, err, "create owner group to delete")
		require.NoError(t, f.owner.DeleteServerGroup(ctx, group.ID), "delete owner group")
		_, err = f.owner.GetServerGroup(ctx, group.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "group delete must remove the exact owner row")

		persistent, err := f.owner.CreatePersistentServer(ctx, createPersistentParams("delete-persistent"))
		require.NoError(t, err, "create owner persistent server to delete")
		deletedRows, err := f.owner.DeletePersistentServer(ctx, persistent.ID)
		require.NoError(t, err, "delete owner persistent server")
		assert.EqualValues(t, 1, deletedRows, "owner delete reports the removed row")
		_, err = f.owner.GetPersistentServer(ctx, persistent.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "persistent delete must remove the exact owner row")

		blueprint, err := f.owner.CreateBlueprint(ctx, db.CreateBlueprintParams{
			Name: "delete-blueprint", Configurator: "TEST", MinecraftVersion: "1.21",
			ServerUrl: "url", ServerSoftware: "PAPER", SoftwareVersion: "1",
			RuntimeConfig: []byte(`{}`), WorkflowSteps: []string{},
		})
		require.NoError(t, err, "create owner blueprint to delete")
		require.NoError(t, f.owner.DeleteBlueprint(ctx, blueprint.ID), "delete owner blueprint")
		_, err = f.owner.GetBlueprint(ctx, blueprint.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "blueprint delete must remove the exact owner row")
	})
}

func TestServerGroupCombinedFiltersAndPaginationHaveStableTieBreaks(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		rows, err := f.owner.ListServerGroupsWithFilters(ctx, db.ListServerGroupsWithFiltersParams{
			ServerGroupIds: []pgtype.UUID{f.ownerGroup, f.ownerGroup, f.otherGroup},
			Names:          []string{"shared-group", "shared-group"},
			Types:          []string{"GAME"},
			Tags:           []string{"lobby"},
			ActiveSet:      true,
			Active:         true,
			SourceTypes:    []string{"image"},
			AllowAll:       true,
		})
		require.NoError(t, err, "combine group filters")
		assert.Equal(t, []pgtype.UUID{f.ownerGroup}, groupIDs(rows), "combined filters must intersect")

		all, err := f.owner.ListServerGroupsWithFilters(ctx, db.ListServerGroupsWithFiltersParams{AllowAll: true})
		require.NoError(t, err, "list all groups with duplicate created_at")
		require.Len(t, all, 2, "owner group count")
		assert.Less(t, all[0].ID.String(), all[1].ID.String(), "ID must break duplicate created_at ties")

		zero, err := f.owner.ListServerGroupsWithFilters(ctx, db.ListServerGroupsWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 0,
		})
		require.NoError(t, err, "zero group page limit")
		assert.Empty(t, zero, "zero limit")
		final, err := f.owner.ListServerGroupsWithFilters(ctx, db.ListServerGroupsWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 1, PageOffset: 1,
		})
		require.NoError(t, err, "final group page")
		assert.Equal(t, []pgtype.UUID{all[1].ID}, groupIDs(final), "final page must be deterministic")
		beyond, err := f.owner.ListServerGroupsWithFilters(ctx, db.ListServerGroupsWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 1, PageOffset: 2,
		})
		require.NoError(t, err, "beyond group page")
		assert.Empty(t, beyond, "offset beyond end")
	})
}

func TestPersistentServerQueriesCoverScopedCRUDFiltersAndNullableRelationships(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		persistent, err := f.owner.GetPersistentServer(ctx, f.ownerPersistent)
		require.NoError(t, err, "get own persistent server")
		assert.True(t, persistent.ServerhostID.Valid, "seeded host relationship must be present")
		locked, err := f.owner.GetPersistentServerForUpdate(ctx, f.ownerPersistent)
		require.NoError(t, err, "lock own persistent server")
		assert.Equal(t, f.ownerPersistent, locked.ID, "locked persistent server belongs to owner")
		byName, err := f.owner.GetPersistentServerByName(ctx, "SHARED-PERSISTENT")
		require.NoError(t, err, "case-insensitive scoped persistent lookup")
		assert.Equal(t, f.ownerPersistent, byName.ID, "owner name lookup")
		_, err = f.owner.GetPersistentServer(ctx, f.otherPersistent)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network persistent server must be invisible")
		_, err = f.owner.GetPersistentServerForUpdate(ctx, f.otherPersistent)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network persistent server lock must be invisible")

		all, err := f.owner.ListPersistentServers(ctx)
		require.NoError(t, err, "list all owner persistent servers")
		assert.Equal(t, []pgtype.UUID{f.ownerPersistent}, persistentIDs(all), "unfiltered list stays scoped")
		filtered, err := f.owner.ListPersistentServersFiltered(
			ctx,
			[]pgtype.UUID{f.ownerPersistent, f.ownerPersistent, f.otherPersistent},
		)
		require.NoError(t, err, "filter allowed persistent IDs")
		assert.Equal(t, []pgtype.UUID{f.ownerPersistent}, persistentIDs(filtered), "allowed IDs stay scoped")
		combined, err := f.owner.ListPersistentServersWithFilters(ctx, db.ListPersistentServersWithFiltersParams{
			PersistentServerIds: []pgtype.UUID{f.ownerPersistent, f.otherPersistent},
			Names:               []string{"shared-persistent"},
			Types:               []string{"GAME"},
			Tags:                []string{"private"},
			ActiveSet:           true,
			Active:              true,
			SourceTypes:         []string{"blueprint"},
			BlueprintIds:        []pgtype.UUID{f.ownerBlueprint, f.otherBlueprint},
			ServerhostIds:       []pgtype.UUID{f.ownerHost, f.otherHost},
			AllowAll:            true,
		})
		require.NoError(t, err, "combine persistent filters")
		assert.Equal(t, []pgtype.UUID{f.ownerPersistent}, persistentIDs(combined), "combined filters")
	})
}

func TestPersistentServerPaginationIsDeterministicAtEdges(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		firstID := fixtureUUID(t, 301)
		secondID := fixtureUUID(t, 302)
		f.clonePersistent(t, secondID, "zeta-persistent")
		f.clonePersistent(t, firstID, "alpha-persistent")

		all, err := f.owner.ListPersistentServersWithFilters(
			t.Context(),
			db.ListPersistentServersWithFiltersParams{AllowAll: true},
		)
		require.NoError(t, err, "list persistent servers with duplicate created_at")
		require.Len(t, all, 3, "fixture persistent count")
		assert.Equal(t,
			[]pgtype.UUID{f.ownerPersistent, firstID, secondID},
			persistentIDs(all),
			"ID must deterministically break duplicate created_at ties",
		)
		zero, err := f.owner.ListPersistentServersWithFilters(t.Context(), db.ListPersistentServersWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 0,
		})
		require.NoError(t, err, "zero persistent page limit")
		assert.Empty(t, zero, "enabled zero limit")
		final, err := f.owner.ListPersistentServersWithFilters(t.Context(), db.ListPersistentServersWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 1, PageOffset: 2,
		})
		require.NoError(t, err, "final persistent page")
		assert.Equal(t, []pgtype.UUID{secondID}, persistentIDs(final), "final stable page")
		beyond, err := f.owner.ListPersistentServersWithFilters(t.Context(), db.ListPersistentServersWithFiltersParams{
			AllowAll: true, LimitEnabled: true, PageLimit: 1, PageOffset: 3,
		})
		require.NoError(t, err, "beyond persistent page")
		assert.Empty(t, beyond, "offset beyond end")
	})
}

func TestPersistentServerMutationsDistinguishAbsentAndEmptyValues(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		update := persistentUpdateParams(f.ownerPersistent, f.ownerBlueprint)
		update.Name = "updated-persistent"
		updated, err := f.owner.UpdatePersistentServer(ctx, update)
		require.NoError(t, err, "update own persistent server")
		assert.False(t, updated.ServerhostID.Valid, "invalid nullable host ID must clear relationship")

		cross := persistentUpdateParams(f.otherPersistent, f.ownerBlueprint)
		_, err = f.owner.UpdatePersistentServer(ctx, cross)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network persistent update must expose no row")

		patch := persistentPatchParams(f.ownerPersistent, f.ownerBlueprint)
		patch.Name = "updated-persistent"
		patch.Tags = []string{}
		patch.Properties = nil
		patched, err := f.owner.PatchPersistentServer(ctx, patch)
		require.NoError(t, err, "patch persistent collections")
		assert.Empty(t, patched.Tags, "empty array must clear tags")
		assert.JSONEq(t, `{"mode":"owner"}`, string(patched.Properties), "nil JSON must preserve value")
		assert.False(t, patched.ServerhostID.Valid, "invalid UUID must keep host relationship absent")

		updatedRows, err := f.owner.UpdatePersistentServerProperties(ctx, f.ownerPersistent, []byte(`{}`))
		require.NoError(t, err,
			"empty JSON object is a present replacement")
		assert.Equal(t, int64(1), updatedRows, "owned persistent update reports its affected row")
		reloaded, err := f.owner.GetPersistentServer(ctx, f.ownerPersistent)
		require.NoError(t, err, "reload persistent server")
		assert.JSONEq(t, `{}`, string(reloaded.Properties), "empty JSON object must persist")
		deletedRows, err := f.owner.DeletePersistentServer(ctx, f.otherPersistent)
		require.NoError(t, err, "cross-network delete follows zero-row success contract")
		assert.Zero(t, deletedRows, "cross-network delete reports that it removed no rows")
		_, err = f.other.GetPersistentServer(ctx, f.otherPersistent)
		assert.NoError(t, err, "other tenant persistent server must remain")
	})
}

func TestBlueprintQueriesCoverScopedCRUDCollectionsAndUsage(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		blueprint, err := f.owner.GetBlueprint(ctx, f.ownerBlueprint)
		require.NoError(t, err, "get own blueprint")
		assert.JSONEq(t, `{"owner":true}`, string(blueprint.RuntimeConfig), "seed JSON")
		_, err = f.owner.GetBlueprint(ctx, f.otherBlueprint)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network blueprint must be invisible")
		list, err := f.owner.ListBlueprints(ctx)
		require.NoError(t, err, "list blueprints")
		assert.Equal(t, []pgtype.UUID{f.ownerBlueprint}, blueprintIDs(list), "list stays scoped")
		usage, err := f.owner.GetBlueprintTotalUsage(ctx, f.ownerBlueprint)
		require.NoError(t, err, "get blueprint usage")
		assert.Equal(t, int32(2), usage, "owner group and persistent use blueprint")
		crossUsage, err := f.owner.GetBlueprintTotalUsage(ctx, f.otherBlueprint)
		require.NoError(t, err, "cross-network blueprint usage")
		assert.Zero(t, crossUsage, "other tenant usage must not leak")

		update := blueprintUpdateParams(f.ownerBlueprint)
		update.Configurator = "UPDATED"
		updated, err := f.owner.UpdateBlueprint(ctx, update)
		require.NoError(t, err, "update own blueprint")
		assert.Equal(t, "UPDATED", updated.Configurator, "updated configurator")
		_, err = f.owner.UpdateBlueprint(ctx, blueprintUpdateParams(f.otherBlueprint))
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network blueprint update must expose no row")

		patch := blueprintPatchParams(f.ownerBlueprint)
		patch.Configurator = "UPDATED"
		patch.RuntimeConfig = []byte(`{}`)
		patch.WorkflowSteps = []string{}
		patched, err := f.owner.PatchBlueprint(ctx, patch)
		require.NoError(t, err, "patch blueprint collections")
		assert.JSONEq(t, `{}`, string(patched.RuntimeConfig), "empty JSON object must replace")
		assert.Empty(t, patched.WorkflowSteps, "empty array must replace")
		_, err = f.owner.PatchBlueprint(ctx, blueprintPatchParams(f.otherBlueprint))
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network blueprint patch must expose no row")
		require.NoError(t, f.owner.DeleteBlueprint(ctx, f.otherBlueprint), "cross-network delete")
		_, err = f.other.GetBlueprint(ctx, f.otherBlueprint)
		assert.NoError(t, err, "other tenant blueprint must remain")
	})
}

func groupUpdateParams(id pgtype.UUID) db.UpdateServerGroupByNetworkParams {
	return db.UpdateServerGroupByNetworkParams{
		ID: id, Name: "shared-group", Type: "GAME", MinMemory: 512, MaxMemory: 1024,
		MaxPlayers: 20, Priority: 5, Tags: []string{"public", "lobby"},
		Properties: []byte(`{"motd":"owner"}`), DeploymentStrategy: "RECREATE",
		DeploymentConfig: []byte(`{}`), ScalingConfig: []byte(`{}`), WorkflowsConfig: []byte(`{}`),
		SourceType: "image", Image: pgtype.Text{String: "owner:image", Valid: true}, Active: true,
	}
}

func groupPatchParams(id pgtype.UUID) db.PatchServerGroupByNetworkParams {
	update := groupUpdateParams(id)
	return db.PatchServerGroupByNetworkParams{
		ID: update.ID, Name: update.Name, Type: update.Type, MinMemory: update.MinMemory,
		MaxMemory: update.MaxMemory, MaxPlayers: update.MaxPlayers, Priority: update.Priority,
		Tags: update.Tags, Properties: update.Properties, DeploymentStrategy: update.DeploymentStrategy,
		DeploymentConfig: update.DeploymentConfig, ScalingConfig: update.ScalingConfig,
		WorkflowsConfig: update.WorkflowsConfig, SourceType: update.SourceType, Image: update.Image,
		Active: update.Active, UpdatedAt: pgtype.Timestamptz{Time: fixedFixtureTime(), Valid: true},
	}
}

func persistentUpdateParams(id, blueprintID pgtype.UUID) db.UpdatePersistentServerByNetworkParams {
	return db.UpdatePersistentServerByNetworkParams{
		ID: id, Name: "shared-persistent", Type: "GAME", MinMemory: 512, MaxMemory: 1024,
		MaxPlayers: 20, Priority: 3, Tags: []string{"private"}, Properties: []byte(`{"mode":"owner"}`),
		WorkflowsConfig: []byte(`{}`), SourceType: "blueprint", BlueprintID: blueprintID, Active: true,
	}
}

func persistentPatchParams(id, blueprintID pgtype.UUID) db.PatchPersistentServerByNetworkParams {
	update := persistentUpdateParams(id, blueprintID)
	return db.PatchPersistentServerByNetworkParams{
		ID: update.ID, Name: update.Name, Type: update.Type, MinMemory: update.MinMemory,
		MaxMemory: update.MaxMemory, MaxPlayers: update.MaxPlayers, Priority: update.Priority,
		Tags: update.Tags, Properties: update.Properties, WorkflowsConfig: update.WorkflowsConfig,
		SourceType: update.SourceType, BlueprintID: update.BlueprintID, Active: update.Active,
		UpdatedAt: pgtype.Timestamptz{Time: fixedFixtureTime(), Valid: true},
	}
}

func blueprintPatchParams(id pgtype.UUID) db.PatchBlueprintByNetworkParams {
	return db.PatchBlueprintByNetworkParams{
		ID: id, Name: "shared-blueprint", Configurator: "OWNER", MinecraftVersion: "1.21",
		ServerUrl: "owner-url", ServerSoftware: "PAPER", SoftwareVersion: "1",
	}
}

func blueprintUpdateParams(id pgtype.UUID) db.UpdateBlueprintByNetworkParams {
	patch := blueprintPatchParams(id)
	return db.UpdateBlueprintByNetworkParams{
		ID: patch.ID, Name: patch.Name, Configurator: patch.Configurator,
		MinecraftVersion: patch.MinecraftVersion, ServerUrl: patch.ServerUrl,
		ServerSoftware: patch.ServerSoftware, SoftwareVersion: patch.SoftwareVersion,
		RuntimeConfig: []byte(`{"owner":true}`), WorkflowSteps: []string{"owner"},
	}
}

func boolPointer(value bool) *bool {
	return &value
}

func groupIDs(rows []db.ServerGroup) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func persistentIDs(rows []db.PersistentServer) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func blueprintIDs(rows []db.Blueprint) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestServerGroupPropertyWritesStayScoped(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		before, err := f.owner.GetServerGroup(t.Context(), f.ownerGroup)
		require.NoError(t, err)
		updated, err := f.owner.UpdateServerGroupProperties(t.Context(), f.ownerGroup, []byte(`{"updated":true}`))
		require.NoError(t, err)
		assert.JSONEq(t, `{"updated":true}`, string(updated.Properties))
		updated.Properties, updated.UpdatedAt = before.Properties, before.UpdatedAt
		assert.Equal(t, before, updated)
		otherBefore, err := f.other.GetServerGroup(t.Context(), f.otherGroup)
		require.NoError(t, err)
		_, err = f.owner.UpdateServerGroupProperties(t.Context(), f.otherGroup, []byte(`{"stolen":true}`))
		assert.ErrorIs(t, err, pgx.ErrNoRows)
		otherAfter, err := f.other.GetServerGroup(t.Context(), f.otherGroup)
		require.NoError(t, err)
		assert.Equal(t, otherBefore, otherAfter)
	})
}
