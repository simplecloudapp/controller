//go:build integration

package dbscope

import (
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerReadsReturnExactOwnerRowsAndDenyCrossTenantIDs(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		server, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "own-network server must be readable")
		assertOwnerGroupServer(t, f, server)

		_, err = f.owner.GetServer(ctx, f.otherGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network server ID must be invisible")
		locked, err := f.owner.GetServerForUpdate(ctx, f.ownerGroupServer)
		require.NoError(t, err)
		assertOwnerGroupServer(t, f, locked)
		_, err = f.owner.GetServerForUpdate(ctx, f.otherGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows)
		details, err := f.owner.GetServerWithDetails(ctx, f.ownerGroupServer)
		require.NoError(t, err, "own-network detailed server must be readable")
		assertOwnerGroupServerDetails(t, f, details)
		_, err = f.owner.GetServerWithDetails(ctx, f.otherGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network detailed server ID must be invisible")

		wantSnapshot := db.GetServerStatusSnapshotByIDAndNetworkRow{
			ID: f.ownerGroupServer, McNetworkID: f.ownerNetwork, ServerGroupID: f.ownerGroup,
			ServerhostID: f.ownerHost, NumericalID: 2, State: "AVAILABLE",
		}
		snapshot, err := f.owner.GetServerStatusSnapshotFresh(ctx, f.ownerGroupServer)
		require.NoError(t, err, "own-network fresh status snapshot must be readable")
		assert.Equal(t, wantSnapshot, snapshot, "fresh snapshot must return every exact status field")
		_, err = f.owner.GetServerStatusSnapshotFresh(ctx, f.otherGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network status snapshot must be invisible")
		snapshot, err = f.owner.GetServerStatusSnapshot(ctx, f.ownerGroupServer)
		require.NoError(t, err, "own-network cached status path must be readable")
		assert.Equal(t, wantSnapshot, snapshot, "cached status path must return the exact owner snapshot")
		_, err = f.owner.GetServerStatusSnapshot(ctx, f.otherGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cached status path must deny cross-network IDs")

		groupServers, err := f.owner.GetServersForServerGroup(ctx, f.ownerGroup)
		require.NoError(t, err, "list own group servers")
		assert.Equal(t, []pgtype.UUID{f.ownerGroupServer}, serverModelIDs(groupServers), "group relation must stay scoped")
		crossGroupServers, err := f.owner.GetServersForServerGroup(ctx, f.otherGroup)
		require.NoError(t, err, "cross-network group lookup follows empty-list contract")
		assert.Empty(t, crossGroupServers, "cross-network group relation must be invisible")

		numberedServer, err := f.owner.GetServerByGroupAndNumericalID(ctx, f.ownerGroup, 2)
		require.NoError(t, err, "own group server must be readable by numerical ID")
		assertOwnerGroupServer(t, f, numberedServer)
		_, err = f.owner.GetServerByGroupAndNumericalID(ctx, f.ownerGroup, 3)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "an unused numerical ID has no server")
		_, err = f.other.GetServerByGroupAndNumericalID(ctx, f.ownerGroup, 2)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network group server must be invisible")

		persistentInstance, err := f.owner.GetServerForPersistentServer(ctx, f.ownerPersistent)
		require.NoError(t, err, "own persistent server instance must be readable")
		assert.Equal(t, f.ownerPersistentServer, persistentInstance.ID, "persistent server instance")
		_, err = f.other.GetServerForPersistentServer(ctx, f.ownerPersistent)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network persistent server instance must be invisible")
		_, err = f.owner.GetServerForPersistentServer(ctx, f.ownerGroup)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "a group ID has no persistent server instance")

		active, err := f.owner.GetActiveServers(ctx)
		require.NoError(t, err, "list active servers")
		assert.ElementsMatch(t,
			[]pgtype.UUID{f.ownerGroupServer, f.ownerPersistentServer},
			serverModelIDs(active),
			"active list must exclude stopped and cross-network servers",
		)
	})
}

func TestServerStatusCacheHelpersStoreKeyAndInvalidateAgainstRealPostgres(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		store := cache.NewMemoryStore(time.Minute, 10)
		defer store.Close()
		scope := NewNetworkQueriesWithServerStatusSnapshotCache(f.database, f.ownerNetwork, store)

		snapshot, err := scope.GetServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "load owner status through cached path")
		assert.Equal(t, "AVAILABLE", snapshot.State, "cache helper must return database state")
		key := scope.serverStatusSnapshotCacheKey(f.ownerGroupServer)
		assert.Equal(t, ServerStatusSnapshotCacheKey(f.ownerNetwork, f.ownerGroupServer), key,
			"private and public cache-key helpers must agree")
		assert.True(t, store.Exists(t.Context(), key), "cache helper must store stable server states")

		serverRecord, err := scope.GetServer(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "load server before cache-deferred patch")
		serverRecord, err = scope.PatchServerWithoutCacheInvalidation(t.Context(), db.PatchServerByNetworkParams{
			ID:         serverRecord.ID,
			MinMemory:  serverRecord.MinMemory,
			MaxMemory:  serverRecord.MaxMemory,
			MaxPlayers: serverRecord.MaxPlayers,
			Properties: serverRecord.Properties,
			State:      "STOPPING",
			UpdatedAt:  pgtype.Timestamptz{Time: time.Now(), Valid: true},
		})
		require.NoError(t, err, "patch server without external cache mutation")
		assert.Equal(t, "STOPPING", serverRecord.State, "cache-deferred patch returns the prospective row")
		assert.True(t, store.Exists(t.Context(), key), "cache-deferred patch leaves the snapshot untouched")

		fresh, err := scope.GetServerStatusSnapshotFresh(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "load fresh status after cache-deferred patch")
		assert.Equal(t, "STOPPING", fresh.State, "cache-deferred patch persists the requested state")
		cached, err := scope.GetServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "load the deliberately retained snapshot")
		assert.Equal(t, "AVAILABLE", cached.State, "cache-deferred patch preserves the prior snapshot until commit")

		scope.InvalidateServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		assert.False(t, store.Exists(t.Context(), key), "explicit invalidation removes the exact cached snapshot")

		require.NoError(t, scope.UpdateServerState(t.Context(), f.ownerGroupServer, "AVAILABLE"),
			"make the owner server stoppable again")
		_, err = scope.GetServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "cache the available state")
		transitioned, err := scope.TransitionServerToStoppingWithoutCacheInvalidation(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "transition without external cache mutation")
		assert.True(t, transitioned, "available server must transition to stopping")
		assert.True(t, store.Exists(t.Context(), key), "cache-deferred transition leaves the snapshot untouched")
		fresh, err = scope.GetServerStatusSnapshotFresh(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "load fresh status after cache-deferred transition")
		assert.Equal(t, "STOPPING", fresh.State, "cache-deferred transition persists STOPPING")
		scope.InvalidateServerStatusSnapshot(t.Context(), f.ownerGroupServer)

		_, err = scope.GetServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "repopulate status cache after explicit invalidation")
		require.NoError(t, scope.UpdateServerState(t.Context(), f.ownerGroupServer, "AVAILABLE"),
			"mutate owner state through cache-aware scope")
		assert.False(t, store.Exists(t.Context(), key), "mutation helper must invalidate the exact cached snapshot")

		_, err = scope.GetServerStatusSnapshot(t.Context(), f.ownerGroupServer)
		require.NoError(t, err, "cache the snapshot before the cache-deferred delete")
		require.NoError(t, scope.DeleteServerWithoutCacheInvalidation(t.Context(), f.ownerGroupServer),
			"delete without external cache mutation")
		assert.True(t, store.Exists(t.Context(), key), "cache-deferred delete leaves the snapshot untouched")
		_, err = scope.GetServer(t.Context(), f.ownerGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cache-deferred delete removes the row")
	})
}

func TestServerStateAndPropertiesMutationsPersistBeforeLaterPatches(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerGroupServer, "STOPPING"),
			"update owner server state")
		owner, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload owner state mutation")
		assert.Equal(t, "STOPPING", owner.State, "owner state mutation must persist")
		assert.JSONEq(t, `{"seed":2}`, string(owner.Properties), "state mutation must preserve properties")

		otherBefore, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other-network server before attempted state mutation")
		require.NoError(t, f.owner.UpdateServerState(ctx, f.otherGroupServer, "STOPPING"),
			"cross-network exec mutation follows zero-row success contract")
		other, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other-network server after attempted mutation")
		assert.Equal(t, otherBefore, other, "cross-network state mutation must leave the complete owner row unchanged")

		require.NoError(t, f.owner.UpdateServerProperties(ctx, f.ownerGroupServer, []byte(`{"empty":false}`)),
			"replace own server JSON properties")
		owner, err = f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "observe property result before any later server patch")
		assert.JSONEq(t, `{"empty":false}`, string(owner.Properties), "owner properties must persist immediately")
		assert.Equal(t, "STOPPING", owner.State, "property mutation must preserve the prior owner state")

		require.NoError(t, f.owner.UpdateServerProperties(ctx, f.otherGroupServer, []byte(`{"stolen":true}`)),
			"cross-network property mutation follows zero-row success contract")
		other, err = f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other-network server after attempted property mutation")
		assert.Equal(t, otherBefore, other, "cross-network property mutation must leave the complete owner row unchanged")
	})
}

func TestUpdateServerCloudAPIVersionChangesOnlyThatColumnInItsOwnNetwork(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		before, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err)

		require.NoError(t, f.other.UpdateServerCloudAPIVersion(ctx, f.ownerGroupServer, "0.1.0-other"))
		afterOtherNetwork, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err)
		assert.Equal(t, before, afterOtherNetwork)

		require.NoError(t, f.owner.UpdateServerCloudAPIVersion(ctx, f.ownerGroupServer, "0.1.0-platform.67"))
		afterOwnNetwork, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err)
		want := before
		want.CloudApiVersion = pgtype.Text{String: "0.1.0-platform.67", Valid: true}
		assert.Equal(t, want, afterOwnNetwork)
	})
}

func TestServerStartingTransitionsArePositiveScopedAndExact(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		otherBefore, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other server before starting mutation")
		_, transitioned, err := f.owner.UpdateServerToStarting(
			ctx, f.otherGroupServer, pgtype.Text{String: "stolen", Valid: true},
			pgtype.Int8{Int64: 1, Valid: true},
		)
		require.NoError(t, err, "cross-network starting mutation follows zero-row success contract")
		assert.False(t, transitioned, "cross-network starting mutation must affect zero rows")
		other, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other server after starting mutation")
		assert.Equal(t, otherBefore, other, "cross-network starting mutation must preserve the complete row")

		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerGroupServer, "PREPARING"),
			"put owner server in an accepted pre-start state")
		updated, transitioned, err := f.owner.UpdateServerToStarting(
			ctx,
			f.ownerGroupServer,
			pgtype.Text{String: "", Valid: true},
			pgtype.Int8{Int64: 0, Valid: true},
		)
		require.NoError(t, err, "update own server to starting")
		assert.True(t, transitioned, "early-state owner server must transition")
		starting, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload starting server")
		assert.Equal(t, starting, updated, "starting mutation must return its committed row")
		assert.Equal(t, "STARTING", starting.State, "owner server must enter STARTING")
		assert.Equal(t, pgtype.Text{String: "", Valid: true}, starting.Ip, "present empty IP must persist")
		assert.Equal(t, pgtype.Int8{Int64: 0, Valid: true}, starting.Port, "present zero port must persist")

		updated, transitioned, err = f.owner.UpdateServerToStarting(
			ctx,
			f.ownerGroupServer,
			pgtype.Text{String: "duplicate", Valid: true},
			pgtype.Int8{Int64: 2, Valid: true},
		)
		require.NoError(t, err, "repeat starting mutation")
		assert.True(t, transitioned, "duplicate starting event must remain accepted")
		starting, err = f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload duplicate starting server")
		assert.Equal(t, starting, updated, "duplicate mutation must return its refreshed row")
		assert.Equal(t, pgtype.Text{String: "duplicate", Valid: true}, starting.Ip,
			"duplicate starting event must refresh IP")
		assert.Equal(t, pgtype.Int8{Int64: 2, Valid: true}, starting.Port,
			"duplicate starting event must refresh port")

		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerPersistentServer, "CLEANUP"),
			"advance owner persistent server to cleanup")
		terminalBefore, err := f.owner.GetServer(ctx, f.ownerPersistentServer)
		require.NoError(t, err, "read terminal owner server")
		_, transitioned, err = f.owner.UpdateServerToStarting(
			ctx,
			f.ownerPersistentServer,
			pgtype.Text{String: "ignored", Valid: true},
			pgtype.Int8{Int64: 25565, Valid: true},
		)
		require.NoError(t, err, "terminal starting mutation follows zero-row success contract")
		assert.False(t, transitioned, "terminal server must not return to starting")
		terminalAfter, err := f.owner.GetServer(ctx, f.ownerPersistentServer)
		require.NoError(t, err, "reload terminal owner server")
		assert.Equal(t, terminalBefore, terminalAfter, "terminal starting mutation must preserve the complete row")

		transitioned, err = f.owner.TransitionServerStartingToAvailable(ctx, f.otherGroupServer)
		require.NoError(t, err, "cross-network transition follows zero-row contract")
		assert.False(t, transitioned, "cross-network transition must affect zero rows")
		other, err = f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other server after transition attempt")
		assert.Equal(t, otherBefore, other, "cross-network transition must preserve the complete row")

		transitioned, err = f.owner.TransitionServerStartingToAvailable(ctx, f.ownerGroupServer)
		require.NoError(t, err, "transition own starting server")
		assert.True(t, transitioned, "starting server must transition exactly once")
		available, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload transitioned owner server")
		assert.Equal(t, "AVAILABLE", available.State, "owner transition must persist AVAILABLE")
		assert.Equal(t, starting.Ip, available.Ip, "transition must preserve IP")
		assert.Equal(t, starting.Port, available.Port, "transition must preserve port")
		transitioned, err = f.owner.TransitionServerStartingToAvailable(ctx, f.ownerGroupServer)
		require.NoError(t, err, "repeat transition")
		assert.False(t, transitioned, "non-starting server must affect zero rows")
	})
}

func TestServerStoppingTransitionExcludesTerminalStatesAndOtherNetworks(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()

		transitioned, err := f.owner.TransitionServerToStopping(ctx, f.ownerGroupServer)
		require.NoError(t, err, "transition eligible owner server")
		assert.True(t, transitioned, "available server must transition to stopping")
		stopping, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload stopping server")
		assert.Equal(t, "STOPPING", stopping.State, "eligible transition must persist STOPPING")

		transitioned, err = f.owner.TransitionServerToStopping(ctx, f.ownerGroupServer)
		require.NoError(t, err, "repeat stopping transition")
		assert.False(t, transitioned, "already-stopping server must affect zero rows")

		require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerGroupServer, "CLEANUP"),
			"advance owner server to cleanup")
		transitioned, err = f.owner.TransitionServerToStopping(ctx, f.ownerGroupServer)
		require.NoError(t, err, "attempt cleanup transition")
		assert.False(t, transitioned, "cleanup server must affect zero rows")
		cleanup, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload cleanup server")
		assert.Equal(t, "CLEANUP", cleanup.State, "cleanup state must not be overwritten")

		transitioned, err = f.owner.TransitionServerToStopping(ctx, f.ownerInactiveServer)
		require.NoError(t, err, "attempt stopped transition")
		assert.False(t, transitioned, "stopped server must affect zero rows")
		stopped, err := f.owner.GetServer(ctx, f.ownerInactiveServer)
		require.NoError(t, err, "reload stopped server")
		assert.Equal(t, "STOPPED", stopped.State, "stopped state must not be overwritten")

		otherBefore, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other-network server before transition")
		transitioned, err = f.owner.TransitionServerToStopping(ctx, f.otherGroupServer)
		require.NoError(t, err, "cross-network transition follows zero-row contract")
		assert.False(t, transitioned, "cross-network server must affect zero rows")
		other, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "reload other-network server")
		assert.Equal(t, otherBefore, other, "cross-network row must remain unchanged")
	})
}

func TestServerPatchAndDeleteMutationsReturnExactScopedOutcomes(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		patched, err := f.owner.PatchServer(ctx, db.PatchServerByNetworkParams{
			ID:         f.ownerGroupServer,
			Properties: []byte(`{}`),
			State:      "INGAME",
			UpdatedAt:  pgtype.Timestamptz{Time: fixedFixtureTime().AddDate(0, 0, 1), Valid: true},
		})
		require.NoError(t, err, "patch own server while scope overrides caller network")
		assert.JSONEq(t, `{}`, string(patched.Properties), "empty JSON object must be stored, not treated as absent")
		assert.Equal(t, int64(0), patched.MinMemory, "zero scalar patch value is an explicit zero")
		assert.Equal(t, "INGAME", patched.State, "state patch must be returned")
		assert.Equal(t, f.ownerNetwork, patched.McNetworkID, "patch must return the owner row")
		reloaded, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reload patched owner server")
		assert.Equal(t, patched, reloaded, "returned patch row must equal the exact persisted row")

		otherBefore, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other row before cross-network patch")
		_, err = f.owner.PatchServer(ctx, db.PatchServerByNetworkParams{
			ID:        f.otherGroupServer,
			State:     "STOPPED",
			UpdatedAt: pgtype.Timestamptz{Time: fixedFixtureTime(), Valid: true},
		})
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network patch must expose no row")
		other, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other row after cross-network patch")
		assert.Equal(t, otherBefore, other, "cross-network patch must preserve the complete owner row")

		require.NoError(t, f.owner.DeleteServer(ctx, f.otherGroupServer),
			"cross-network delete follows zero-row success contract")
		other, err = f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "cross-network delete must not remove other tenant row")
		assert.Equal(t, otherBefore, other, "cross-network delete must preserve the exact other row")

		require.NoError(t, f.owner.DeleteServer(ctx, f.ownerInactiveServer), "delete owner server")
		_, err = f.owner.GetServer(ctx, f.ownerInactiveServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner delete must remove the exact target")
		survivor, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "owner delete must preserve non-target owner server")
		assert.Equal(t, patched, survivor, "owner delete must preserve the exact non-target row")
	})
}

func TestListServersWithFiltersCombinesFiltersPermissionsAndTenantScope(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		cases := []struct {
			name string
			arg  db.ListServersWithFiltersParams
			want []pgtype.UUID
		}{
			{
				name: "nil filters allow all owner rows",
				arg:  db.ListServersWithFiltersParams{AllowAll: true},
				want: []pgtype.UUID{f.ownerGroupServer, f.ownerInactiveServer, f.ownerPersistentServer},
			},
			{
				name: "combined duplicate filters and cross tenant IDs",
				arg: db.ListServersWithFiltersParams{
					ServerIds:      []pgtype.UUID{f.ownerGroupServer, f.ownerGroupServer, f.otherGroupServer},
					ServerGroupIds: []pgtype.UUID{f.ownerGroup, f.otherGroup},
					States:         []string{"AVAILABLE", "AVAILABLE"},
					ServerhostIds:  []pgtype.UUID{f.ownerHost, f.otherHost},
					Types:          []string{"GAME"},
					Tags:           []string{"lobby"},
					Names:          []string{"shared-group"},
					NumericalIds:   []int32{2, 2},
					AllowAll:       true,
				},
				want: []pgtype.UUID{f.ownerGroupServer},
			},
			{
				name: "explicit permissions cannot import cross tenant row",
				arg: db.ListServersWithFiltersParams{
					AllowedServerIds: []pgtype.UUID{f.ownerPersistentServer, f.otherGroupServer},
				},
				want: []pgtype.UUID{f.ownerPersistentServer},
			},
			{
				name: "group and persistent wildcards combine",
				arg: db.ListServersWithFiltersParams{
					GroupWildcard:      true,
					PersistentWildcard: true,
				},
				want: []pgtype.UUID{f.ownerGroupServer, f.ownerInactiveServer, f.ownerPersistentServer},
			},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				rows, err := f.owner.ListServersWithFilters(t.Context(), testCase.arg)
				require.NoError(t, err, "list servers with filters")
				assert.ElementsMatch(t, testCase.want, serverFilterIDs(rows), "filtered IDs must match")
				assertAllServerRowsInNetwork(t, rows, f.ownerNetwork)
			})
		}
	})
}

func TestListServersPaginationIsDeterministicAtEdges(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		firstPersistent := fixtureUUID(t, 301)
		secondPersistent := fixtureUUID(t, 302)
		firstServer := fixtureUUID(t, 119)
		secondServer := fixtureUUID(t, 120)
		f.clonePersistent(t, firstPersistent, "first-pagination-persistent")
		f.clonePersistent(t, secondPersistent, "second-pagination-persistent")
		insertionOrder := []pgtype.UUID{secondServer, firstServer}
		f.insertPersistentRuntime(t, secondServer, secondPersistent)
		f.insertPersistentRuntime(t, firstServer, firstPersistent)
		expected := []pgtype.UUID{
			f.ownerGroupServer, f.ownerInactiveServer, f.ownerPersistentServer, firstServer, secondServer,
		}
		assert.NotEqual(t, expected[3:], insertionOrder,
			"equal-created_at tied rows must be inserted opposite the documented UUID tie-break")

		base := db.ListServersWithFiltersParams{
			AllowAll:     true,
			SortBy:       "created_at",
			SortOrder:    "asc",
			LimitEnabled: true,
		}
		all, err := f.owner.ListServersWithFilters(t.Context(), db.ListServersWithFiltersParams{
			AllowAll:  true,
			SortBy:    "created_at",
			SortOrder: "asc",
		})
		require.NoError(t, err, "list full deterministic order")
		assert.Equal(t, expected, serverFilterIDs(all),
			"created_at asc contract falls back to server_group_id, numerical_id, then UUID")

		base.PageLimit = 0
		zero, err := f.owner.ListServersWithFilters(t.Context(), base)
		require.NoError(t, err, "zero limit")
		assert.Empty(t, zero, "enabled zero limit must return no rows")

		base.PageLimit = 1
		for offset, want := range expected {
			base.PageOffset = int32(offset)
			page, pageErr := f.owner.ListServersWithFilters(t.Context(), base)
			require.NoError(t, pageErr, "page offset %d", offset)
			assert.Equal(t, []pgtype.UUID{want}, serverFilterIDs(page), "offset %d must be stable", offset)
		}
		base.PageOffset = int32(len(expected) - 1)
		final, err := f.owner.ListServersWithFilters(t.Context(), base)
		require.NoError(t, err, "final populated offset")
		assert.Equal(t, []pgtype.UUID{expected[len(expected)-1]}, serverFilterIDs(final),
			"final page must contain the independent expected UUID")
		base.PageOffset = int32(len(expected))
		beyond, err := f.owner.ListServersWithFilters(t.Context(), base)
		require.NoError(t, err, "beyond-end offset")
		assert.Empty(t, beyond, "offset at end must return no rows")
	})
}

func TestServerStatsAndIDListsExcludeOtherNetworksAndStoppedRows(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		stats, err := f.owner.GetNetworkStats(ctx)
		require.NoError(t, err, "get owner network stats")
		assert.Equal(t, int64(3), stats.TotalServers, "total server count")
		assert.Equal(t, int64(2), stats.ActiveServers, "active server count")
		assert.Equal(t, int64(2), stats.TotalGroups, "group count excludes other network")
		assert.Equal(t, int64(1), stats.TotalPersistent, "persistent count excludes other network")
		assert.Equal(t, int64(1), stats.TotalHosts, "host count excludes other network")

		activeIDs, err := f.owner.GetActiveServerIDs(ctx)
		require.NoError(t, err, "get active server IDs")
		assert.ElementsMatch(t, []pgtype.UUID{f.ownerGroupServer, f.ownerPersistentServer}, activeIDs,
			"active IDs must be tenant scoped")
		nonProxyIDs, err := f.owner.GetActiveNonProxyServerIDs(ctx)
		require.NoError(t, err, "get active non-proxy server IDs")
		assert.ElementsMatch(t, activeIDs, nonProxyIDs, "both active GAME servers are non-proxy")

		persistentRows, err := f.owner.ListActiveServersForPersistentServerPlayerCount(
			ctx,
			[]pgtype.UUID{f.ownerPersistent, f.otherPersistent, f.ownerPersistent},
			[]string{"AVAILABLE", "AVAILABLE"},
		)
		require.NoError(t, err, "list active persistent servers")
		require.Len(t, persistentRows, 1, "duplicates and cross-network IDs must not duplicate/import rows")
		assert.Equal(t, f.ownerPersistentServer, persistentRows[0].ID, "persistent server relation")
	})
}

func serverModelIDs(rows []db.Server) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func serverFilterIDs(rows []db.ListServersWithFiltersRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func assertAllServerRowsInNetwork(t *testing.T, rows []db.ListServersWithFiltersRow, networkID pgtype.UUID) {
	t.Helper()
	for _, row := range rows {
		assert.Equal(t, networkID, row.McNetworkID, "server %s must belong to bound network", row.ID.String())
	}
}

func assertOwnerGroupServer(t *testing.T, f *queryFixture, server db.Server) {
	t.Helper()
	assert.Equal(t, f.ownerGroupServer, server.ID, "server ID")
	assert.Equal(t, f.ownerNetwork, server.McNetworkID, "server network")
	assert.Equal(t, f.ownerGroup, server.ServerGroupID, "server group")
	assert.False(t, server.PersistentServerID.Valid, "persistent relationship must be absent")
	assert.Equal(t, f.ownerHost, server.ServerhostID, "server host")
	assert.Equal(t, int32(2), server.NumericalID, "numerical ID")
	assert.False(t, server.Ip.Valid, "seed IP must be SQL NULL")
	assert.False(t, server.Port.Valid, "seed port must be SQL NULL")
	assert.Equal(t, int64(512), server.MinMemory, "minimum memory")
	assert.Equal(t, int64(1024), server.MaxMemory, "maximum memory")
	assert.Equal(t, int64(20), server.MaxPlayers, "maximum players")
	assert.JSONEq(t, `{"seed":2}`, string(server.Properties), "server properties")
	assert.Equal(t, "AVAILABLE", server.State, "server state")
	assert.True(t, server.CreatedAt.Time.Equal(fixedFixtureTime()), "created timestamp must match the fixture instant")
	assert.True(t, server.UpdatedAt.Time.Equal(fixedFixtureTime()), "updated timestamp must match the fixture instant")
}

func assertOwnerGroupServerDetails(
	t *testing.T,
	f *queryFixture,
	details db.GetServerWithDetailsByNetworkRow,
) {
	t.Helper()
	assert.Equal(t, f.ownerGroupServer, details.ID, "detail server ID")
	assert.Equal(t, f.ownerNetwork, details.McNetworkID, "detail server network")
	assert.Equal(t, f.ownerGroup, details.ServerGroupID, "detail group relationship")
	assert.False(t, details.PersistentServerID.Valid, "detail persistent relationship must be absent")
	assert.Equal(t, f.ownerHost, details.ServerhostID, "detail host relationship")
	assert.Equal(t, int32(2), details.NumericalID, "detail numerical ID")
	assert.False(t, details.Ip.Valid, "detail IP must be SQL NULL")
	assert.False(t, details.Port.Valid, "detail port must be SQL NULL")
	assert.Equal(t, int64(512), details.MinMemory, "detail minimum memory")
	assert.Equal(t, int64(1024), details.MaxMemory, "detail maximum memory")
	assert.Equal(t, int64(20), details.MaxPlayers, "detail maximum players")
	assert.JSONEq(t, `{"seed":2}`, string(details.Properties), "detail properties")
	assert.Equal(t, "AVAILABLE", details.State, "detail state")
	assert.True(t, details.CreatedAt.Time.Equal(fixedFixtureTime()), "detail created instant")
	assert.True(t, details.UpdatedAt.Time.Equal(fixedFixtureTime()), "detail updated instant")
	assert.Equal(t, f.ownerGroup, details.ServerGroupIDFull, "joined group ID")
	assert.Equal(t, pgtype.Text{String: "shared-group", Valid: true}, details.ServerGroupName, "joined group name")
	assert.Equal(t, pgtype.Text{String: "GAME", Valid: true}, details.ServerGroupType, "joined group type")
	assert.Equal(t, []string{"public", "lobby"}, details.ServerGroupTags, "joined group tags")
	assert.JSONEq(t, `{"motd":"owner"}`, string(details.ServerGroupProperties), "joined group properties")
	assert.Equal(t, pgtype.Text{String: "RECREATE", Valid: true}, details.ServerGroupDeploymentStrategy,
		"joined deployment strategy")
	assert.JSONEq(t, `{}`, string(details.ServerGroupDeploymentConfig), "joined deployment config")
	assert.JSONEq(t, `{}`, string(details.ServerGroupScalingConfig), "joined scaling config")
	assert.JSONEq(t, `{}`, string(details.ServerGroupWorkflowsConfig), "joined workflows config")
	assert.Equal(t, pgtype.Text{String: "image", Valid: true}, details.ServerGroupSourceType, "joined source type")
	assert.Equal(t, pgtype.Text{String: "owner:image", Valid: true}, details.ServerGroupImage, "joined image")
	assert.False(t, details.BlueprintIDFull.Valid, "image-backed group must not join a blueprint")
	assert.False(t, details.PersistentServerIDFull.Valid, "group server must not join a persistent server")
}

func TestServerPreparingTransitionRequiresQueuedStateAndMatchingNetwork(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		for _, state := range []string{"QUEUED", "PREPARING", "STARTING", "AVAILABLE", "STOPPING", "CLEANUP", "STOPPED"} {
			require.NoError(t, f.owner.UpdateServerState(ctx, f.ownerGroupServer, state))
			before, err := f.owner.GetServer(ctx, f.ownerGroupServer)
			require.NoError(t, err)
			transitioned, err := f.owner.TransitionServerQueuedToPreparing(ctx, f.ownerGroupServer)
			require.NoError(t, err)
			assert.Equal(t, state == "QUEUED", transitioned, "transition from %s", state)
			after, err := f.owner.GetServer(ctx, f.ownerGroupServer)
			require.NoError(t, err)
			if state == "QUEUED" {
				before.State = "PREPARING"
				before.UpdatedAt = after.UpdatedAt
			}
			assert.Equal(t, before, after, "transition from %s must preserve other fields", state)
		}

		_, err := f.database.Exec(ctx, "UPDATE servers SET state = 'QUEUED' WHERE id = $1", f.otherGroupServer)
		require.NoError(t, err)
		transitioned, err := f.owner.TransitionServerQueuedToPreparing(ctx, f.otherGroupServer)
		require.NoError(t, err)
		assert.False(t, transitioned, "another network's queued server must not transition")
		var otherState string
		require.NoError(t, f.database.QueryRow(ctx, "SELECT state FROM servers WHERE id = $1", f.otherGroupServer).Scan(&otherState))
		assert.Equal(t, "QUEUED", otherState)
	})
}

func TestDeleteServerUnchangedSinceDeletesOnlyTheServerAsItWasRead(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		read, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "read owner server")

		otherState := "QUEUED"
		require.NotEqual(t, otherState, read.State, "the fixture server must be in another state")
		deleted, err := f.owner.DeleteServerUnchangedSince(ctx, read.ID, otherState, read.UpdatedAt)
		require.NoError(t, err, "delete with another state")
		assert.False(t, deleted, "a server in another state must stay")

		require.NoError(t, f.owner.UpdateServerProperties(ctx, read.ID, []byte(`{"motd":"updated"}`)),
			"update the server without changing its state")
		deleted, err = f.owner.DeleteServerUnchangedSince(ctx, read.ID, read.State, read.UpdatedAt)
		require.NoError(t, err, "delete with the update time read before the update")
		assert.False(t, deleted, "a server updated after it was read must stay")
		reread, err := f.owner.GetServer(ctx, f.ownerGroupServer)
		require.NoError(t, err, "reread the updated server")

		other, err := f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "read other-network server")
		deleted, err = f.owner.DeleteServerUnchangedSince(ctx, other.ID, other.State, other.UpdatedAt)
		require.NoError(t, err, "cross-network delete")
		assert.False(t, deleted, "another network's server must stay")
		_, err = f.other.GetServer(ctx, f.otherGroupServer)
		require.NoError(t, err, "other-network server must still exist")

		deleted, err = f.owner.DeleteServerUnchangedSince(ctx, reread.ID, reread.State, reread.UpdatedAt)
		require.NoError(t, err, "delete the unchanged server")
		assert.True(t, deleted, "the unchanged server must be deleted")
		_, err = f.owner.GetServer(ctx, f.ownerGroupServer)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "the deleted server must be gone")
	})
}
