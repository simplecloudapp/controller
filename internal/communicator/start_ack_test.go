package communicator

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestUpdateServerStateToPreparingReportsTransitionAndInvalidatesOnlyOnSuccess(t *testing.T) {
	t.Parallel()

	const networkID = "00000000-0000-0000-0000-000000000001"
	const serverID = "00000000-0000-0000-0000-000000000002"
	networkUUID, err := parseUUID(networkID)
	require.NoError(t, err)
	serverUUID, err := parseUUID(serverID)
	require.NoError(t, err)
	databaseErr := errors.New("database unavailable")

	for _, test := range []struct {
		name             string
		serverID         string
		commandTag       string
		execErr          error
		wantErr          string
		wantExecCalls    int
		wantTransitioned bool
	}{
		{name: "queued server transitions", serverID: serverID, commandTag: "UPDATE 1", wantExecCalls: 1, wantTransitioned: true},
		{name: "stale ACK skips transition", serverID: serverID, commandTag: "UPDATE 0", wantExecCalls: 1},
		{name: "database failure is preserved", serverID: serverID, execErr: databaseErr, wantErr: "failed to update server state", wantExecCalls: 1},
		{name: "invalid identity never reaches database", serverID: "invalid", wantErr: "invalid server ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store := cache.NewMemoryStore(time.Minute, 10)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			cacheKey := dbscope.ServerStatusSnapshotCacheKey(networkUUID, serverUUID)
			require.NoError(t, store.Set(t.Context(), cacheKey, "cached status", time.Minute))
			database := &startTransitionExecutor{commandTag: pgconn.NewCommandTag(test.commandTag), err: test.execErr}
			scope, err := networkscope.NewFactory(database, store).ForNetwork(networkID)
			require.NoError(t, err)

			communicator := &NatsServerHostCommunicator{}
			transitioned, err := communicator.updateServerStateToPreparing(t.Context(), scope, test.serverID)

			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
			} else {
				require.NoError(t, err)
			}
			if test.execErr != nil {
				require.ErrorIs(t, err, test.execErr)
			}
			require.Equal(t, test.wantTransitioned, transitioned)
			require.Equal(t, test.wantExecCalls, database.calls)
			if test.wantExecCalls > 0 {
				require.Equal(t, []interface{}{serverUUID, networkUUID}, database.arguments)
			}
			require.Equal(t, !test.wantTransitioned, store.Exists(t.Context(), cacheKey),
				"a skipped or failed ACK must preserve the cached lifecycle state")
		})
	}
}

type startTransitionExecutor struct {
	db.DBTX
	commandTag pgconn.CommandTag
	err        error
	calls      int
	arguments  []interface{}
}

func (e *startTransitionExecutor) Exec(_ context.Context, _ string, arguments ...interface{}) (pgconn.CommandTag, error) {
	e.calls++
	e.arguments = arguments
	return e.commandTag, e.err
}
