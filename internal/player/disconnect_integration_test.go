//go:build integration

package player

import (
	"testing"

	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	"controller-v2/internal/testsupport"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func newTransactionalPlayerService(database testsupport.DBTX, store cache.PlayerStore, publisher *events.EventPublisher) *Service {
	service := newTestPlayerService(database, store, publisher)
	service.database.Transactions = database
	return service
}

func TestDisconnectHandlerAcceptsAnOfflinePlayerButReportsAFailedPlaytimeUpdate(t *testing.T) {
	networkID, playerID := uuid.NewString(), uuid.NewString()
	request, err := proto.Marshal(&playerv2.PlayerDisconnectRequest{PlayerId: playerID})
	require.NoError(t, err)
	connection := playerIntegrationEnvironment.NATS()

	err = playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		service := newTransactionalPlayerService(database, cache.NewMemoryPlayerStore(), nil)
		scope := &playerNatsScopedRequest{networkID: networkID, playerService: service}
		response, err := requestHandlerResponse(t, connection, scope.handleDisconnect, request)
		require.NoError(t, err)
		var offline playerv2.PlayerDisconnectResponse
		require.NoError(t, proto.Unmarshal(response, &offline))
		require.True(t, offline.GetSuccess())

		// This player has a session but no network_players row to credit.
		_, err = seedActiveSession(t.Context(), database, networkID, playerID)
		require.NoError(t, err)
		response, err = requestHandlerResponse(t, connection, scope.handleDisconnect, request)
		require.ErrorIs(t, err, pgx.ErrNoRows)
		var failed playerv2.PlayerDisconnectResponse
		require.NoError(t, proto.Unmarshal(response, &failed))
		require.False(t, failed.GetSuccess())
		return nil
	})
	require.NoError(t, err)
}

func TestForceDisconnectClearsCachedPlayerWithoutAnActiveSession(t *testing.T) {
	ctx := t.Context()
	params := DisconnectParams{NetworkID: uuid.NewString(), PlayerID: uuid.NewString()}
	store := cache.NewMemoryPlayerStore()
	presence := cache.OnlinePlayerData{PlayerID: params.PlayerID, SessionID: uuid.NewString()}
	err := store.SetOnlinePlayer(ctx, params.NetworkID, params.PlayerID, presence)
	require.NoError(t, err)
	service := newTransactionalPlayerService(playerIntegrationEnvironment.DB(), store, nil)

	err = service.ForceDisconnect(ctx, params)
	require.NoError(t, err)
	_, err = store.GetOnlinePlayer(ctx, params.NetworkID, params.PlayerID)
	require.ErrorIs(t, err, cache.ErrKeyNotFound)
}

func TestFailedPlaytimeUpdateLeavesSessionOpenForDisconnect(t *testing.T) {
	ctx := t.Context()
	networkID, playerID := uuid.NewString(), uuid.NewString()
	params := DisconnectParams{NetworkID: networkID, PlayerID: playerID}

	err := playerIntegrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		// The session exists, but there is no network_players row to credit.
		sessionID, err := seedActiveSession(ctx, database, networkID, playerID)
		require.NoError(t, err)
		moveSessionStartBack(ctx, t, database, sessionID)
		store := cache.NewMemoryPlayerStore()
		presence := cache.OnlinePlayerData{PlayerID: playerID, SessionID: sessionID}
		err = store.SetOnlinePlayer(ctx, networkID, playerID, presence)
		require.NoError(t, err)
		service := newTransactionalPlayerService(database, store, nil)

		err = service.ForceDisconnect(ctx, params)
		require.ErrorContains(t, err, "update online time")
		cached, err := store.GetOnlinePlayer(ctx, networkID, playerID)
		require.NoError(t, err)
		require.Equal(t, sessionID, cached.SessionID)

		_, err = database.Exec(ctx, "INSERT INTO network_players (network_id, player_id) VALUES ($1, $2)", networkID, playerID)
		require.NoError(t, err)
		result, err := service.Disconnect(ctx, params)
		require.NoError(t, err)
		require.Equal(t, sessionID, result.SessionID)
		require.EqualValues(t, endedSessionSeconds, result.SessionDurationSeconds)
		_, err = store.GetOnlinePlayer(ctx, networkID, playerID)
		require.ErrorIs(t, err, cache.ErrKeyNotFound)

		_, err = service.Disconnect(ctx, params)
		require.ErrorIs(t, err, ErrPlayerNotOnline)
		total, err := service.GetPlayerOnlineTime(ctx, networkID, playerID)
		require.NoError(t, err)
		require.EqualValues(t, endedSessionSeconds, total)
		return nil
	})
	require.NoError(t, err)
}

func TestConcurrentDisconnectsCreditPlaytimeOnce(t *testing.T) {
	ctx := t.Context()
	database, drop, err := playerIntegrationEnvironment.CloneDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, drop()) })

	networkID, playerID := uuid.NewString(), uuid.NewString()
	pool := database.Pool()
	sessionID, err := seedActiveSession(ctx, pool, networkID, playerID)
	require.NoError(t, err)
	moveSessionStartBack(ctx, t, pool, sessionID)
	_, err = pool.Exec(ctx, "INSERT INTO network_players (network_id, player_id) VALUES ($1, $2)", networkID, playerID)
	require.NoError(t, err)

	service := newTransactionalPlayerService(pool, cache.NewMemoryPlayerStore(), nil)
	params := DisconnectParams{NetworkID: networkID, PlayerID: playerID}
	type disconnectOutcome struct {
		result *DisconnectResult
		err    error
	}
	done := make(chan disconnectOutcome, 2)
	for range 2 {
		go func() {
			result, err := service.Disconnect(ctx, params)
			done <- disconnectOutcome{result, err}
		}()
	}
	credited, duplicate := <-done, <-done
	if credited.err != nil {
		credited, duplicate = duplicate, credited
	}
	require.NoError(t, credited.err)
	require.ErrorIs(t, duplicate.err, ErrPlayerNotOnline)
	total, err := service.GetPlayerOnlineTime(ctx, networkID, playerID)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, int64(endedSessionSeconds))
	require.Equal(t, credited.result.SessionDurationSeconds, total)
}
