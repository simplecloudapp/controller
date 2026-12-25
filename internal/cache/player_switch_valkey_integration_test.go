//go:build integration

package cache

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
)

// Interleave another operation immediately before the
// subject's first write. For the former implementation this is after GET and
// before DoMulti; for the CAS implementation it is before EVAL. The hooks
// exercise real Valkey commands, without relying on scheduler timing.
type beforePlayerWriteClient struct {
	valkey.Client
	beforeWrite func()
}

func (c *beforePlayerWriteClient) before() {
	if c.beforeWrite != nil {
		hook := c.beforeWrite
		c.beforeWrite = nil
		hook()
	}
}

func (c *beforePlayerWriteClient) Do(ctx context.Context, cmd valkey.Completed) valkey.ValkeyResult {
	if cmd.Commands()[0] != "GET" {
		c.before()
	}
	return c.Client.Do(ctx, cmd)
}

func (c *beforePlayerWriteClient) DoMulti(ctx context.Context, cmds ...valkey.Completed) []valkey.ValkeyResult {
	c.before()
	return c.Client.DoMulti(ctx, cmds...)
}

func runPlayerServerInterleavingTests(t *testing.T, client valkey.Client) {
	t.Helper()
	for _, update := range []string{"properties", "projection", "switch", "disconnect"} {
		t.Run("same player switch interleaved with "+update, func(t *testing.T) {
			ctx := t.Context()
			network := t.Name()
			peer := NewValkeyPlayerStore(client)
			want := conformancePlayer("player", "proxy", "lobby")
			require.NoError(t, peer.SetOnlinePlayer(ctx, network, want.PlayerID, want))
			wrapped := &beforePlayerWriteClient{Client: client, beforeWrite: func() {
				switch update {
				case "properties":
					want.Properties = map[string]string{"rank": "owner"}
					require.NoError(t, peer.UpdateOnlinePlayerProperties(ctx, network, want.PlayerID, want.Properties))
				case "projection":
					want.OnlineTimeSeconds = 123456
					want.FirstSeen = want.FirstSeen.AddDate(-1, 0, 0)
					want.LastSeen = want.LastSeen.AddDate(0, 0, 1)
					want.Properties = map[string]string{"rank": "owner"}
					require.NoError(t, peer.UpdateOnlinePlayerProjection(ctx, network, want.PlayerID, OnlinePlayerProjection{
						FirstSeen: want.FirstSeen, LastSeen: want.LastSeen,
						OnlineTimeSeconds: want.OnlineTimeSeconds, Properties: want.Properties,
					}))
				case "switch":
					require.NoError(t, peer.UpdatePlayerServer(ctx, network, want.PlayerID, "lobby", "intermediate"))
				case "disconnect":
					require.NoError(t, peer.RemoveOnlinePlayer(ctx, network, want.PlayerID))
				}
			}}
			err := NewValkeyPlayerStore(wrapped).UpdatePlayerServer(ctx, network, want.PlayerID, "lobby", "game")
			require.Nil(t, wrapped.beforeWrite, "interleaving hook must execute")
			if update == "disconnect" {
				require.ErrorIs(t, err, ErrKeyNotFound)
				assertPlayerAbsentFromAllIndexes(t, peer, network)
				return
			}
			require.NoError(t, err)
			want.ConnectedServerName = "game"
			got, err := peer.GetOnlinePlayer(ctx, network, want.PlayerID)
			require.NoError(t, err)
			require.Equal(t, want, *got)
			require.Empty(t, mustGetPlayersOnServer(ctx, t, peer, network, "lobby"))
			require.Empty(t, mustGetPlayersOnServer(ctx, t, peer, network, "intermediate"))
			require.Equal(t, []string{want.PlayerID}, mustGetPlayersOnServer(ctx, t, peer, network, "game"))
		})
	}

	t.Run("same player disconnect interleaved with switch", func(t *testing.T) {
		ctx := t.Context()
		network := t.Name()
		peer := NewValkeyPlayerStore(client)
		player := conformancePlayer("player", "proxy", "lobby")
		require.NoError(t, peer.SetOnlinePlayer(ctx, network, player.PlayerID, player))
		wrapped := &beforePlayerWriteClient{Client: client, beforeWrite: func() {
			require.NoError(t, peer.UpdatePlayerServer(ctx, network, player.PlayerID, "lobby", "game"))
		}}
		require.NoError(t, NewValkeyPlayerStore(wrapped).RemoveOnlinePlayer(ctx, network, player.PlayerID))
		require.Nil(t, wrapped.beforeWrite, "interleaving hook must execute")
		assertPlayerAbsentFromAllIndexes(t, peer, network)
	})

	t.Run("switch preserves exact unrelated JSON values", func(t *testing.T) {
		ctx := t.Context()
		network := t.Name()
		store := NewValkeyPlayerStore(client)
		player := conformancePlayer("player", "proxy", "lobby")
		player.OnlineTimeSeconds = 9223372036854775807
		require.NoError(t, store.SetOnlinePlayer(ctx, network, player.PlayerID, player))
		key := playerOnlineKey(network, player.PlayerID)
		raw, err := client.Do(ctx, client.B().Get().Key(key).Build()).AsBytes()
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &fields))
		fields["future_field"] = json.RawMessage(`{"empty_array":[],"empty_object":{},"null":null,"large_number":9223372036854775807}`)
		raw, err = json.Marshal(fields)
		require.NoError(t, err)
		require.NoError(t, client.Do(ctx, client.B().Set().Key(key).Value(string(raw)).Build()).Error())
		require.NoError(t, store.UpdatePlayerServer(ctx, network, player.PlayerID, "lobby", "game"))
		raw, err = client.Do(ctx, client.B().Get().Key(key).Build()).AsBytes()
		require.NoError(t, err)
		var got map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &got))
		fields["connected_server_name"] = json.RawMessage(`"game"`)
		require.Equal(t, fields, got)
	})

	t.Run("contended switch respects cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		network := t.Name()
		peer := NewValkeyPlayerStore(client)
		player := conformancePlayer("player", "proxy", "lobby")
		require.NoError(t, peer.SetOnlinePlayer(ctx, network, player.PlayerID, player))
		wrapped := &beforePlayerWriteClient{Client: client}
		attempts := 0
		var hook func()
		hook = func() {
			attempts++
			if attempts == 2 {
				cancel()
				return
			}
			require.NoError(t, peer.UpdateOnlinePlayerProperties(ctx, network, player.PlayerID, map[string]string{"rank": "owner"}))
			wrapped.beforeWrite = hook
		}
		wrapped.beforeWrite = hook
		err := NewValkeyPlayerStore(wrapped).UpdatePlayerServer(ctx, network, player.PlayerID, "lobby", "game")
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 2, attempts, "the CAS must retry after a competing write")
		got, err := peer.GetOnlinePlayer(t.Context(), network, player.PlayerID)
		require.NoError(t, err)
		require.Equal(t, "lobby", got.ConnectedServerName)
		require.Equal(t, map[string]string{"rank": "owner"}, got.Properties)
		require.Empty(t, mustGetPlayersOnServer(t.Context(), t, peer, network, "game"))
	})

	t.Run("invalid presence is not replaced or removed", func(t *testing.T) {
		ctx := t.Context()
		store := NewValkeyPlayerStore(client)
		for _, raw := range []string{"not JSON", "null", "[]"} {
			network := t.Name() + raw
			key := playerOnlineKey(network, "player")
			require.NoError(t, client.Do(ctx, client.B().Set().Key(key).Value(raw).Build()).Error())
			require.Error(t, store.UpdatePlayerServer(ctx, network, "player", "lobby", "game"))
			// A JSON array is not a valid presence record, but Lua can index it;
			// removal's malformed JSON coverage uses invalid syntax and null.
			if raw != "[]" {
				require.Error(t, store.RemoveOnlinePlayer(ctx, network, "player"))
			}
			got, err := client.Do(ctx, client.B().Get().Key(key).Build()).ToString()
			require.NoError(t, err)
			require.Equal(t, raw, got)
		}
	})

	t.Run("switch and removal surface Valkey errors", func(t *testing.T) {
		ctx := t.Context()
		store := NewValkeyPlayerStore(client)
		for _, operation := range []string{"switch", "remove"} {
			network := t.Name() + operation
			player := conformancePlayer("player", "proxy", "lobby")
			require.NoError(t, store.SetOnlinePlayer(ctx, network, player.PlayerID, player))
			badKey := playerServerKey(network, "lobby")
			require.NoError(t, client.Do(ctx, client.B().Set().Key(badKey).Value("wrong type").Build()).Error())
			if operation == "switch" {
				require.Error(t, store.UpdatePlayerServer(ctx, network, player.PlayerID, "lobby", "game"))
			} else {
				require.Error(t, store.RemoveOnlinePlayer(ctx, network, player.PlayerID))
			}
		}
	})
}

func assertPlayerAbsentFromAllIndexes(t *testing.T, store PlayerStore, network string) {
	t.Helper()
	ctx := t.Context()
	_, err := store.GetOnlinePlayer(ctx, network, "player")
	require.ErrorIs(t, err, ErrKeyNotFound)
	ids, err := store.GetOnlinePlayerIDs(ctx, network)
	require.NoError(t, err)
	require.Empty(t, ids)
	ids, err = store.GetPlayerIDsOnProxy(ctx, network, "proxy")
	require.NoError(t, err)
	require.Empty(t, ids)
	for _, server := range []string{"lobby", "intermediate", "game"} {
		require.Empty(t, mustGetPlayersOnServer(ctx, t, store, network, server))
	}
}
