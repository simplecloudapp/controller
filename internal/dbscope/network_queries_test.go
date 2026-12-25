package dbscope

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestTransitionServerToStoppingCacheInvalidation(t *testing.T) {
	t.Parallel()

	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	serverID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000002")
	for _, test := range []struct {
		name            string
		transition      func(NetworkQueries) (bool, error)
		wantInvalidated bool
	}{
		{
			name: "transition invalidates the snapshot",
			transition: func(queries NetworkQueries) (bool, error) {
				return queries.TransitionServerToStopping(t.Context(), serverID)
			},
			wantInvalidated: true,
		},
		{
			name: "transition without cache invalidation leaves it",
			transition: func(queries NetworkQueries) (bool, error) {
				return queries.TransitionServerToStoppingWithoutCacheInvalidation(t.Context(), serverID)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := cache.NewMemoryStore(time.Minute, 10)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			key := ServerStatusSnapshotCacheKey(networkID, serverID)
			require.NoError(t, store.Set(t.Context(), key, "cached", time.Minute))
			dbtx := &stoppingTransitionDBTX{commandTag: pgconn.NewCommandTag("UPDATE 1")}

			transitioned, err := test.transition(NewNetworkQueriesWithServerStatusSnapshotCache(dbtx, networkID, store))

			require.NoError(t, err)
			require.True(t, transitioned)
			require.Equal(t, !test.wantInvalidated, store.Exists(t.Context(), key))
		})
	}
}

func TestDeleteServerCacheInvalidation(t *testing.T) {
	t.Parallel()

	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	serverID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000002")
	for _, test := range []struct {
		name            string
		delete          func(NetworkQueries) error
		wantInvalidated bool
	}{
		{
			name: "delete invalidates the snapshot",
			delete: func(queries NetworkQueries) error {
				return queries.DeleteServer(t.Context(), serverID)
			},
			wantInvalidated: true,
		},
		{
			name: "delete without cache invalidation leaves it",
			delete: func(queries NetworkQueries) error {
				return queries.DeleteServerWithoutCacheInvalidation(t.Context(), serverID)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := cache.NewMemoryStore(time.Minute, 10)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			key := ServerStatusSnapshotCacheKey(networkID, serverID)
			require.NoError(t, store.Set(t.Context(), key, "cached", time.Minute))
			dbtx := &stoppingTransitionDBTX{commandTag: pgconn.NewCommandTag("DELETE 1")}

			err := test.delete(NewNetworkQueriesWithServerStatusSnapshotCache(dbtx, networkID, store))

			require.NoError(t, err)
			require.Equal(t, !test.wantInvalidated, store.Exists(t.Context(), key))
		})
	}
}

func TestUpdateServerToStartingInvalidatesTheStatusCacheOnlyOnTransition(t *testing.T) {
	t.Parallel()

	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	serverID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000002")
	ip := pgtype.Text{String: "192.0.2.10", Valid: true}
	port := pgtype.Int8{Int64: 25565, Valid: true}
	for _, test := range []struct {
		name             string
		commandTag       pgconn.CommandTag
		execErr          error
		wantTransitioned bool
		wantCached       bool
	}{
		{name: "one row transitions", commandTag: pgconn.NewCommandTag("UPDATE 1"), wantTransitioned: true},
		{name: "zero rows is a stale event", commandTag: pgconn.NewCommandTag("UPDATE 0"), wantCached: true},
		{name: "database error", execErr: errors.New("database unavailable"), wantCached: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			store := cache.NewMemoryStore(time.Minute, 10)
			t.Cleanup(func() {
				require.NoError(t, store.Close())
			})
			cacheKey := ServerStatusSnapshotCacheKey(networkID, serverID)
			require.NoError(t, store.Set(t.Context(), cacheKey, "cached", time.Minute))

			dbtx := &stoppingTransitionDBTX{commandTag: test.commandTag, err: test.execErr}
			updated, transitioned, err := NewNetworkQueriesWithServerStatusSnapshotCache(dbtx, networkID, store).
				UpdateServerToStarting(t.Context(), serverID, ip, port)

			if test.execErr != nil {
				require.ErrorIs(t, err, test.execErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, test.wantTransitioned, transitioned)
			if !test.wantTransitioned {
				require.Equal(t, db.Server{}, updated)
			}
			require.Equal(t, test.wantCached, store.Exists(t.Context(), cacheKey))
			require.Equal(t, []interface{}{serverID, networkID, ip, port}, dbtx.arguments)
		})
	}
}

func TestGetServerStatusSnapshotDoesNotCacheEarlyStates(t *testing.T) {
	ctx := context.Background()
	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	serverID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000002")
	store := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	dbtx := &scriptedStatusSnapshotDBTX{
		snapshots: []db.GetServerStatusSnapshotByIDAndNetworkRow{
			serverStatusSnapshot(networkID, serverID, util.ServerStatePreparing),
			serverStatusSnapshot(networkID, serverID, util.ServerStateStarting),
		},
	}
	queries := NewNetworkQueriesWithServerStatusSnapshotCache(dbtx, networkID, store)

	first, err := queries.GetServerStatusSnapshot(ctx, serverID)
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if first.State != util.ServerStatePreparing {
		t.Fatalf("first state = %q, want %q", first.State, util.ServerStatePreparing)
	}
	if store.Exists(ctx, ServerStatusSnapshotCacheKey(networkID, serverID)) {
		t.Fatal("preparing snapshot was cached")
	}

	second, err := queries.GetServerStatusSnapshot(ctx, serverID)
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if second.State != util.ServerStateStarting {
		t.Fatalf("second state = %q, want %q", second.State, util.ServerStateStarting)
	}
	if dbtx.calls != 2 {
		t.Fatalf("db calls = %d, want 2", dbtx.calls)
	}
}

func TestGetServerStatusSnapshotCachesStartingState(t *testing.T) {
	ctx := context.Background()
	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	serverID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000002")
	store := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	dbtx := &scriptedStatusSnapshotDBTX{
		snapshots: []db.GetServerStatusSnapshotByIDAndNetworkRow{
			serverStatusSnapshot(networkID, serverID, util.ServerStateStarting),
		},
	}
	queries := NewNetworkQueriesWithServerStatusSnapshotCache(dbtx, networkID, store)

	first, err := queries.GetServerStatusSnapshot(ctx, serverID)
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	second, err := queries.GetServerStatusSnapshot(ctx, serverID)
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if first.State != util.ServerStateStarting || second.State != util.ServerStateStarting {
		t.Fatalf("states = %q/%q, want %q", first.State, second.State, util.ServerStateStarting)
	}
	if dbtx.calls != 1 {
		t.Fatalf("db calls = %d, want 1", dbtx.calls)
	}
}

type stoppingTransitionDBTX struct {
	commandTag pgconn.CommandTag
	err        error
	arguments  []interface{}
}

func (f *stoppingTransitionDBTX) Exec(
	_ context.Context,
	_ string,
	_ ...interface{},
) (pgconn.CommandTag, error) {
	return f.commandTag, f.err
}

func (f *stoppingTransitionDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (f *stoppingTransitionDBTX) QueryRow(_ context.Context, _ string, arguments ...interface{}) pgx.Row {
	f.arguments = arguments
	if f.err != nil {
		return startingTransitionRow{err: f.err}
	}
	if f.commandTag.RowsAffected() == 0 {
		return startingTransitionRow{err: pgx.ErrNoRows}
	}
	return startingTransitionRow{}
}

// startingTransitionRow stands in for the row UpdateServerToStarting scans.
// The tests only check whether a row came back, so it scans no values.
type startingTransitionRow struct {
	err error
}

func (r startingTransitionRow) Scan(destinations ...interface{}) error {
	if r.err != nil {
		return r.err
	}
	if len(destinations) != 17 {
		return errors.New("unexpected starting transition scan destination count")
	}
	return nil
}

type scriptedStatusSnapshotDBTX struct {
	snapshots []db.GetServerStatusSnapshotByIDAndNetworkRow
	calls     int
}

func (f *scriptedStatusSnapshotDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (f *scriptedStatusSnapshotDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (f *scriptedStatusSnapshotDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	if f.calls >= len(f.snapshots) {
		return serverStatusSnapshotRow{err: errors.New("unexpected query row")}
	}
	snapshot := f.snapshots[f.calls]
	f.calls++
	return serverStatusSnapshotRow{snapshot: snapshot}
}

type serverStatusSnapshotRow struct {
	snapshot db.GetServerStatusSnapshotByIDAndNetworkRow
	err      error
}

func (r serverStatusSnapshotRow) Scan(dest ...interface{}) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 7 {
		return errors.New("unexpected scan destination count")
	}

	*(dest[0].(*pgtype.UUID)) = r.snapshot.ID
	*(dest[1].(*pgtype.UUID)) = r.snapshot.McNetworkID
	*(dest[2].(*pgtype.UUID)) = r.snapshot.ServerGroupID
	*(dest[3].(*pgtype.UUID)) = r.snapshot.PersistentServerID
	*(dest[4].(*pgtype.UUID)) = r.snapshot.ServerhostID
	*(dest[5].(*int32)) = r.snapshot.NumericalID
	*(dest[6].(*string)) = r.snapshot.State
	return nil
}

func serverStatusSnapshot(networkID, serverID pgtype.UUID, state string) db.GetServerStatusSnapshotByIDAndNetworkRow {
	return db.GetServerStatusSnapshotByIDAndNetworkRow{
		ID:          serverID,
		McNetworkID: networkID,
		NumericalID: 1,
		State:       state,
	}
}

func uuidToPgUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()

	parsed, err := uuid.Parse(value)
	if err != nil {
		t.Fatalf("parse uuid: %v", err)
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}
