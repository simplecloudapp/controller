package cache

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type playerStoreFactory func(t *testing.T) PlayerStore

func runPlayerStoreConformanceTests(t *testing.T, newStore playerStoreFactory) {
	t.Helper()

	t.Run("set get upsert and indexes", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)

		_, err := store.GetOnlinePlayer(ctx, "network-a", "missing-player")
		require.ErrorIs(t, err, ErrKeyNotFound)

		first := conformancePlayer("player-1", "proxy-old", "lobby-old")
		second := conformancePlayer("player-2", "proxy-new", "game-2")
		otherNetwork := conformancePlayer("player-1", "proxy-other", "lobby-other")
		replacement := conformancePlayer("player-1", "proxy-new", "game-1")
		replacement.Name = "PlayerOneUpdated"
		replacement.Properties = map[string]string{"rank": "moderator"}

		require.NoError(t, store.SetOnlinePlayer(ctx, "network-a", first.PlayerID, first))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-a", second.PlayerID, second))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-b", otherNetwork.PlayerID, otherNetwork))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-a", replacement.PlayerID, replacement))

		got, err := store.GetOnlinePlayer(ctx, "network-a", replacement.PlayerID)
		require.NoError(t, err)
		require.Equal(t, replacement, *got)

		gotOtherNetwork, err := store.GetOnlinePlayer(ctx, "network-b", otherNetwork.PlayerID)
		require.NoError(t, err)
		require.Equal(t, otherNetwork, *gotOtherNetwork)

		assertPlayersEqualUnordered(t, []OnlinePlayerData{replacement, second},
			mustGetOnlinePlayers(ctx, t, store, "network-a"))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{otherNetwork},
			mustGetOnlinePlayers(ctx, t, store, "network-b"))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{replacement, second},
			mustGetPlayersOnProxy(ctx, t, store, "network-a", "proxy-new"))
		assertNonNilEmptyPlayers(t, mustGetPlayersOnProxy(ctx, t, store, "network-a", "proxy-old"))

		proxyIDs, err := store.GetPlayerIDsOnProxy(ctx, "network-a", "proxy-new")
		require.NoError(t, err)
		assertStringsEqualUnordered(t, []string{"player-1", "player-2"}, proxyIDs)
		emptyProxyIDs, err := store.GetPlayerIDsOnProxy(ctx, "network-a", "proxy-old")
		require.NoError(t, err)
		assertNonNilEmptyStrings(t, emptyProxyIDs)

		ids, err := store.GetOnlinePlayerIDs(ctx, "network-a")
		require.NoError(t, err)
		assertStringsEqualUnordered(t, []string{"player-1", "player-2"}, ids)

		count, err := store.GetOnlinePlayerCount(ctx, "network-a")
		require.NoError(t, err)
		require.Equal(t, int64(2), count)

		serverIDs, err := store.GetPlayersOnServer(ctx, "network-a", "game-1")
		require.NoError(t, err)
		assertStringsEqualUnordered(t, []string{"player-1"}, serverIDs)

		assertPlayersEqualUnordered(t, []OnlinePlayerData{replacement},
			mustGetOnlinePlayersOnServer(ctx, t, store, "network-a", "game-1"))
		assertNonNilEmptyStrings(t, mustGetPlayersOnServer(ctx, t, store, "network-a", "lobby-old"))
		assertNonNilEmptyPlayers(t, mustGetOnlinePlayersOnServer(ctx, t, store, "network-a", "lobby-old"))

		require.True(t, store.IsPlayerOnline(ctx, "network-a", replacement.PlayerID))
		require.True(t, store.IsPlayerOnline(ctx, "network-b", otherNetwork.PlayerID))
		require.False(t, store.IsPlayerOnline(ctx, "network-a", "missing-player"))
	})

	t.Run("empty collections are nonnil", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)

		assertNonNilEmptyPlayers(t, mustGetOnlinePlayers(ctx, t, store, "empty-network"))
		assertNonNilEmptyPlayers(t, mustGetPlayersOnProxy(ctx, t, store, "empty-network", "empty-proxy"))

		ids, err := store.GetOnlinePlayerIDs(ctx, "empty-network")
		require.NoError(t, err)
		assertNonNilEmptyStrings(t, ids)

		count, err := store.GetOnlinePlayerCount(ctx, "empty-network")
		require.NoError(t, err)
		require.Zero(t, count)

		assertNonNilEmptyStrings(t, mustGetPlayersOnServer(ctx, t, store, "empty-network", "empty-server"))
		assertNonNilEmptyPlayers(t, mustGetOnlinePlayersOnServer(ctx, t, store, "empty-network", "empty-server"))
	})

	t.Run("remove is idempotent and clears every index", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)

		removed := conformancePlayer("player-1", "proxy-1", "lobby-1")
		remaining := conformancePlayer("player-2", "proxy-1", "lobby-1")
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-remove", removed.PlayerID, removed))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-remove", remaining.PlayerID, remaining))

		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-remove", removed.PlayerID))
		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-remove", removed.PlayerID))
		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-remove", "never-present"))

		_, err := store.GetOnlinePlayer(ctx, "network-remove", removed.PlayerID)
		require.ErrorIs(t, err, ErrKeyNotFound)
		require.False(t, store.IsPlayerOnline(ctx, "network-remove", removed.PlayerID))
		require.True(t, store.IsPlayerOnline(ctx, "network-remove", remaining.PlayerID))

		assertPlayersEqualUnordered(t, []OnlinePlayerData{remaining},
			mustGetOnlinePlayers(ctx, t, store, "network-remove"))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{remaining},
			mustGetPlayersOnProxy(ctx, t, store, "network-remove", "proxy-1"))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{remaining},
			mustGetOnlinePlayersOnServer(ctx, t, store, "network-remove", "lobby-1"))
		assertStringsEqualUnordered(t, []string{remaining.PlayerID},
			mustGetPlayersOnServer(ctx, t, store, "network-remove", "lobby-1"))

		ids, err := store.GetOnlinePlayerIDs(ctx, "network-remove")
		require.NoError(t, err)
		assertStringsEqualUnordered(t, []string{remaining.PlayerID}, ids)
		count, err := store.GetOnlinePlayerCount(ctx, "network-remove")
		require.NoError(t, err)
		require.Equal(t, int64(1), count)
	})

	t.Run("proxy hash reflects only placement", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)

		emptyHash, err := store.ComputeProxyHash(ctx, "network-hash", "proxy-1")
		require.NoError(t, err)
		require.Zero(t, emptyHash)

		first := conformancePlayer("player-1", "proxy-1", "lobby-1")
		second := conformancePlayer("player-2", "proxy-1", "lobby-2")
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-hash", second.PlayerID, second))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-hash", first.PlayerID, first))
		reverseInsertionHash, err := store.ComputeProxyHash(ctx, "network-hash", "proxy-1")
		require.NoError(t, err)

		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-hash", first.PlayerID))
		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-hash", second.PlayerID))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-hash", first.PlayerID, first))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-hash", second.PlayerID, second))
		forwardInsertionHash, err := store.ComputeProxyHash(ctx, "network-hash", "proxy-1")
		require.NoError(t, err)
		require.Equal(t, reverseInsertionHash, forwardInsertionHash)

		mutatedNonPlacement := first
		mutatedNonPlacement.Name = "Renamed"
		mutatedNonPlacement.DisplayName = "Renamed Display"
		mutatedNonPlacement.Properties = map[string]string{"rank": "owner"}
		mutatedNonPlacement.SessionID = "different-session"
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-hash", first.PlayerID, mutatedNonPlacement))
		nonPlacementHash, err := store.ComputeProxyHash(ctx, "network-hash", "proxy-1")
		require.NoError(t, err)
		require.Equal(t, forwardInsertionHash, nonPlacementHash)

		require.NoError(t, store.UpdatePlayerServer(ctx, "network-hash", first.PlayerID, "lobby-1", "game-1"))
		changedPlacementHash, err := store.ComputeProxyHash(ctx, "network-hash", "proxy-1")
		require.NoError(t, err)
		require.NotEqual(t, nonPlacementHash, changedPlacementHash)
	})

	t.Run("projection if missing only fills an empty projection", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)
		initialProjection := OnlinePlayerProjection{
			FirstSeen:         time.Date(2025, 10, 1, 8, 0, 0, 0, time.UTC),
			LastSeen:          time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC),
			OnlineTimeSeconds: 900,
			Properties:        map[string]string{"rank": "member"},
		}

		require.NoError(t, store.SetOnlinePlayerProjectionIfMissing(
			ctx, "network-projection", "missing-player", initialProjection,
		))
		_, err := store.GetOnlinePlayer(ctx, "network-projection", "missing-player")
		require.ErrorIs(t, err, ErrKeyNotFound)

		presence := conformancePlayer("player-1", "proxy-1", "lobby-1")
		presence.FirstSeen = time.Time{}
		presence.LastSeen = time.Time{}
		presence.OnlineTimeSeconds = 0
		presence.Properties = map[string]string{}
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-projection", presence.PlayerID, presence))
		require.NoError(t, store.SetOnlinePlayerProjectionIfMissing(
			ctx, "network-projection", presence.PlayerID, initialProjection,
		))

		want := presence
		want.FirstSeen = initialProjection.FirstSeen
		want.LastSeen = initialProjection.LastSeen
		want.OnlineTimeSeconds = initialProjection.OnlineTimeSeconds
		want.Properties = initialProjection.Properties
		got, err := store.GetOnlinePlayer(ctx, "network-projection", presence.PlayerID)
		require.NoError(t, err)
		require.Equal(t, want, *got)

		laterProjection := OnlinePlayerProjection{
			FirstSeen:         time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
			LastSeen:          time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC),
			OnlineTimeSeconds: 1200,
			Properties:        map[string]string{"rank": "owner"},
		}
		require.NoError(t, store.SetOnlinePlayerProjectionIfMissing(
			ctx, "network-projection", presence.PlayerID, laterProjection,
		))
		got, err = store.GetOnlinePlayer(ctx, "network-projection", presence.PlayerID)
		require.NoError(t, err)
		require.Equal(t, want, *got)

		assertPlayersEqualUnordered(t, []OnlinePlayerData{want},
			mustGetPlayersOnProxy(ctx, t, store, "network-projection", presence.ConnectedProxyName))
		assertStringsEqualUnordered(t, []string{presence.PlayerID},
			mustGetPlayersOnServer(ctx, t, store, "network-projection", presence.ConnectedServerName))
	})

	t.Run("projection and property updates replace data without changing presence", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)
		projection := OnlinePlayerProjection{
			FirstSeen:         time.Date(2025, 12, 1, 10, 0, 0, 0, time.UTC),
			LastSeen:          time.Date(2026, 7, 2, 11, 0, 0, 0, time.UTC),
			OnlineTimeSeconds: 1800,
			Properties:        map[string]string{"rank": "admin"},
		}

		require.NoError(t, store.UpdateOnlinePlayerProjection(
			ctx, "network-update", "missing-player", projection,
		))
		require.NoError(t, store.UpdateOnlinePlayerProperties(
			ctx, "network-update", "missing-player", map[string]string{"rank": "owner"},
		))
		_, err := store.GetOnlinePlayer(ctx, "network-update", "missing-player")
		require.ErrorIs(t, err, ErrKeyNotFound)
		require.False(t, store.IsPlayerOnline(ctx, "network-update", "missing-player"))

		presence := conformancePlayer("player-1", "proxy-1", "lobby-1")
		presence.Properties = map[string]string{"obsolete": "value"}
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-update", presence.PlayerID, presence))
		require.NoError(t, store.UpdateOnlinePlayerProjection(
			ctx, "network-update", presence.PlayerID, projection,
		))

		want := presence
		want.FirstSeen = projection.FirstSeen
		want.LastSeen = projection.LastSeen
		want.OnlineTimeSeconds = projection.OnlineTimeSeconds
		want.Properties = projection.Properties
		got, err := store.GetOnlinePlayer(ctx, "network-update", presence.PlayerID)
		require.NoError(t, err)
		require.Equal(t, want, *got)

		replacementProperties := map[string]string{"tier": "gold"}
		require.NoError(t, store.UpdateOnlinePlayerProperties(
			ctx, "network-update", presence.PlayerID, replacementProperties,
		))
		want.Properties = replacementProperties
		got, err = store.GetOnlinePlayer(ctx, "network-update", presence.PlayerID)
		require.NoError(t, err)
		require.Equal(t, want, *got)
		require.NotContains(t, got.Properties, "rank")

		require.True(t, store.IsPlayerOnline(ctx, "network-update", presence.PlayerID))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{want},
			mustGetPlayersOnProxy(ctx, t, store, "network-update", presence.ConnectedProxyName))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{want},
			mustGetOnlinePlayersOnServer(ctx, t, store, "network-update", presence.ConnectedServerName))
	})

	t.Run("server update changes the stored value and indexes", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)

		err := store.UpdatePlayerServer(
			ctx, "network-server-update", "missing-player", "lobby-1", "game-1",
		)
		require.ErrorIs(t, err, ErrKeyNotFound)

		player := conformancePlayer("player-1", "proxy-1", "lobby-1")
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-server-update", player.PlayerID, player))
		require.NoError(t, store.UpdatePlayerServer(
			ctx, "network-server-update", player.PlayerID, "lobby-1", "game-1",
		))

		player.ConnectedServerName = "game-1"
		got, err := store.GetOnlinePlayer(ctx, "network-server-update", player.PlayerID)
		require.NoError(t, err)
		require.Equal(t, player, *got)
		assertNonNilEmptyStrings(t,
			mustGetPlayersOnServer(ctx, t, store, "network-server-update", "lobby-1"))
		assertNonNilEmptyPlayers(t,
			mustGetOnlinePlayersOnServer(ctx, t, store, "network-server-update", "lobby-1"))
		assertStringsEqualUnordered(t, []string{player.PlayerID},
			mustGetPlayersOnServer(ctx, t, store, "network-server-update", "game-1"))
		assertPlayersEqualUnordered(t, []OnlinePlayerData{player},
			mustGetOnlinePlayersOnServer(ctx, t, store, "network-server-update", "game-1"))
	})

	t.Run("set refuses a field over its limit and stores nothing", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)
		player := conformancePlayer("player-1", "proxy-1", "lobby-1")
		player.DisplayName = strings.Repeat("d", maxDisplayNameBytes+1)

		err := store.SetOnlinePlayer(ctx, "network-field-limit", player.PlayerID, player)

		require.ErrorIs(t, err, ErrOnlinePlayerFieldTooLong)
		require.False(t, store.IsPlayerOnline(ctx, "network-field-limit", player.PlayerID))
		assertNonNilEmptyPlayers(t, mustGetOnlinePlayers(ctx, t, store, "network-field-limit"))
	})

	t.Run("server update refuses a server name over its limit and keeps the stored one", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)
		player := conformancePlayer("player-1", "proxy-1", "lobby-1")
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-field-limit", player.PlayerID, player))
		overlongServerName := strings.Repeat("s", maxServerNameBytes+1)

		err := store.UpdatePlayerServer(
			ctx, "network-field-limit", player.PlayerID, "lobby-1", overlongServerName,
		)

		require.ErrorIs(t, err, ErrOnlinePlayerFieldTooLong)
		got, err := store.GetOnlinePlayer(ctx, "network-field-limit", player.PlayerID)
		require.NoError(t, err)
		require.Equal(t, player, *got)
	})

	t.Run("server update uses stored placement and preserves other fields", func(t *testing.T) {
		ctx := t.Context()
		store := newPlayerStoreForConformanceTest(t, newStore)
		player := conformancePlayer("player-1", "proxy", "lobby")
		player.OnlineTimeSeconds = 9223372036854775807
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-a", player.PlayerID, player))
		require.NoError(t, store.SetOnlinePlayer(ctx, "network-b", player.PlayerID, player))
		for _, server := range []string{"game-1", "game-2", "game-2", "", "lobby"} {
			require.NoError(t, store.UpdatePlayerServer(ctx, "network-a", player.PlayerID, "stale-server", server))
			want := player
			want.ConnectedServerName = server
			got, err := store.GetOnlinePlayer(ctx, "network-a", player.PlayerID)
			require.NoError(t, err)
			require.Equal(t, want, *got)
			for _, indexed := range []string{"lobby", "game-1", "game-2", "stale-server", ""} {
				ids := mustGetPlayersOnServer(ctx, t, store, "network-a", indexed)
				if indexed == server && server != "" {
					require.Equal(t, []string{player.PlayerID}, ids)
				} else {
					require.Empty(t, ids)
				}
			}
		}
		require.NoError(t, store.RemoveOnlinePlayer(ctx, "network-a", player.PlayerID))
		require.ErrorIs(t, store.UpdatePlayerServer(ctx, "network-a", player.PlayerID, "lobby", "game-1"), ErrKeyNotFound)
		require.Empty(t, mustGetPlayersOnServer(ctx, t, store, "network-a", "game-1"))
		got, err := store.GetOnlinePlayer(ctx, "network-b", player.PlayerID)
		require.NoError(t, err)
		require.Equal(t, player, *got)
		require.Equal(t, []string{player.PlayerID}, mustGetPlayersOnServer(ctx, t, store, "network-b", "lobby"))
	})

	t.Run("concurrent operations on distinct players", func(t *testing.T) {
		ctx := context.Background()
		store := newPlayerStoreForConformanceTest(t, newStore)
		const playerCount = 32

		var wg sync.WaitGroup
		errs := make(chan error, playerCount)
		for i := 0; i < playerCount; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				playerID := fmt.Sprintf("player-%02d", i)
				player := conformancePlayer(playerID, "proxy-concurrent", "lobby")
				if err := store.SetOnlinePlayer(ctx, "network-concurrent", playerID, player); err != nil {
					errs <- fmt.Errorf("set %s: %w", playerID, err)
					return
				}
				if err := store.UpdatePlayerServer(
					ctx, "network-concurrent", playerID, "lobby", "game",
				); err != nil {
					errs <- fmt.Errorf("update server %s: %w", playerID, err)
					return
				}
				if err := store.UpdateOnlinePlayerProperties(
					ctx, "network-concurrent", playerID, map[string]string{"worker": playerID},
				); err != nil {
					errs <- fmt.Errorf("update properties %s: %w", playerID, err)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}

		count, err := store.GetOnlinePlayerCount(ctx, "network-concurrent")
		require.NoError(t, err)
		require.Equal(t, int64(playerCount), count)

		wantIDs := make([]string, 0, playerCount)
		for i := 0; i < playerCount; i++ {
			wantIDs = append(wantIDs, fmt.Sprintf("player-%02d", i))
		}
		onlineIDs, err := store.GetOnlinePlayerIDs(ctx, "network-concurrent")
		require.NoError(t, err)
		assertStringsEqualUnordered(t, wantIDs, onlineIDs)
		assertStringsEqualUnordered(t, wantIDs,
			mustGetPlayersOnServer(ctx, t, store, "network-concurrent", "game"))
		assertNonNilEmptyStrings(t,
			mustGetPlayersOnServer(ctx, t, store, "network-concurrent", "lobby"))
	})

	t.Run("close", func(t *testing.T) {
		store := newStore(t)
		require.NoError(t, store.Close())
	})
}

func newPlayerStoreForConformanceTest(t *testing.T, newStore playerStoreFactory) PlayerStore {
	t.Helper()
	store := newStore(t)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	return store
}

func conformancePlayer(playerID, proxyName, serverName string) OnlinePlayerData {
	return OnlinePlayerData{
		PlayerID:            playerID,
		Name:                "Name " + playerID,
		DisplayName:         "Display " + playerID,
		FirstSeen:           time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		LastSeen:            time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC),
		OnlineTimeSeconds:   7200,
		Properties:          map[string]string{"rank": "member", "skin": playerID},
		ConnectedServerName: serverName,
		ConnectedProxyName:  proxyName,
		LoginTimestamp:      time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC),
		ClientLanguage:      "en_US",
		ClientVersion:       765,
		OnlineMode:          true,
		SessionID:           "session-" + playerID,
	}
}

func mustGetOnlinePlayers(ctx context.Context, t *testing.T, store PlayerStore, networkID string) []OnlinePlayerData {
	t.Helper()
	players, err := store.GetOnlinePlayers(ctx, networkID)
	require.NoError(t, err)
	return players
}

func mustGetPlayersOnProxy(
	ctx context.Context,
	t *testing.T,
	store PlayerStore,
	networkID, proxyName string,
) []OnlinePlayerData {
	t.Helper()
	players, err := store.GetPlayersOnProxy(ctx, networkID, proxyName)
	require.NoError(t, err)
	return players
}

func mustGetPlayersOnServer(
	ctx context.Context,
	t *testing.T,
	store PlayerStore,
	networkID, serverName string,
) []string {
	t.Helper()
	ids, err := store.GetPlayersOnServer(ctx, networkID, serverName)
	require.NoError(t, err)
	return ids
}

func mustGetOnlinePlayersOnServer(
	ctx context.Context,
	t *testing.T,
	store PlayerStore,
	networkID, serverName string,
) []OnlinePlayerData {
	t.Helper()
	players, err := store.GetOnlinePlayersOnServer(ctx, networkID, serverName)
	require.NoError(t, err)
	return players
}

func assertPlayersEqualUnordered(t *testing.T, want, got []OnlinePlayerData) {
	t.Helper()
	require.NotNil(t, got)

	wantSorted := append([]OnlinePlayerData(nil), want...)
	gotSorted := append([]OnlinePlayerData(nil), got...)
	sort.Slice(wantSorted, func(i, j int) bool {
		return wantSorted[i].PlayerID < wantSorted[j].PlayerID
	})
	sort.Slice(gotSorted, func(i, j int) bool {
		return gotSorted[i].PlayerID < gotSorted[j].PlayerID
	})
	require.Equal(t, wantSorted, gotSorted)
}

func assertStringsEqualUnordered(t *testing.T, want, got []string) {
	t.Helper()
	require.NotNil(t, got)

	wantSorted := append([]string(nil), want...)
	gotSorted := append([]string(nil), got...)
	sort.Strings(wantSorted)
	sort.Strings(gotSorted)
	require.Equal(t, wantSorted, gotSorted)
}

func assertNonNilEmptyPlayers(t *testing.T, got []OnlinePlayerData) {
	t.Helper()
	require.NotNil(t, got)
	require.Empty(t, got)
}

func assertNonNilEmptyStrings(t *testing.T, got []string) {
	t.Helper()
	require.NotNil(t, got)
	require.Empty(t, got)
}
