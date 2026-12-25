//go:build integration

package player

import (
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// The network's player keeps the version of their latest login, also when the
// controller learns of that login from the proxy's list of online players.
func TestLoginsKeepThePlayersClientVersion(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()

	require.NoError(t, playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'client-version')`, networkID)
		require.NoError(t, err)
		requireVersion := func(want int32) {
			t.Helper()
			var got int32
			require.NoError(t, database.QueryRow(t.Context(),
				`SELECT client_version FROM network_players WHERE network_id = $1 AND player_id = $2`, networkID, playerID).Scan(&got))
			require.Equal(t, want, got)
		}

		service := newTransactionalPlayerService(database, cache.NewMemoryPlayerStore(), nil)
		for _, version := range []int32{776, 765} {
			_, err := service.Login(t.Context(), LoginParams{
				NetworkID: networkID, PlayerID: playerID, Name: "Alex",
				ConnectedProxyName: "proxy-1", ConnectedServerName: "lobby-1", ClientVersion: version,
			})
			require.NoError(t, err)
			requireVersion(version)
			// The database clock stands still inside the test's transaction, and a
			// session must end after it began.
			_, err = database.Exec(t.Context(), `UPDATE player_sessions SET login_time = login_time - INTERVAL '1 minute' WHERE network_id = $1`, networkID)
			require.NoError(t, err)
		}
		_, err = service.Disconnect(t.Context(), DisconnectParams{NetworkID: networkID, PlayerID: playerID})
		require.NoError(t, err)

		_, err = service.ReconcileOnlinePlayer(t.Context(), networkID, cache.OnlinePlayerData{
			PlayerID: playerID, Name: "Alex", SessionID: uuid.NewString(), LoginTimestamp: time.Now(),
			ConnectedProxyName: "proxy-1", ConnectedServerName: "lobby-1", ClientVersion: 777,
		})
		require.NoError(t, err)
		requireVersion(777)
		return nil
	}))
}
