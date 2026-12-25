package player

import (
	"context"
	"strings"
	"testing"

	"controller-v2/internal/cache"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// Longer than every limit of an online player's proxy-reported fields.
var overlongPresenceField = strings.Repeat("x", 4096)

func newDBThatFailsTestOnAnyStatement(t *testing.T) *fakeDBTX {
	t.Helper()
	return &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
		queryFunc: func(_ context.Context, sql string, _ ...interface{}) (pgx.Rows, error) {
			t.Fatalf("unexpected query: %s", sql)
			return nil, nil
		},
		execFunc: func(_ context.Context, sql string, _ ...interface{}) (pgconn.CommandTag, error) {
			t.Fatalf("unexpected statement: %s", sql)
			return pgconn.CommandTag{}, nil
		},
	}
}

func TestLoginRefusesEachOverlongProxyReportedFieldBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	tests := []struct {
		field    string
		lengthen func(params *LoginParams)
	}{
		{"name", func(params *LoginParams) { params.Name = overlongPresenceField }},
		{"display name", func(params *LoginParams) { params.DisplayName = overlongPresenceField }},
		{"connected proxy name", func(params *LoginParams) { params.ConnectedProxyName = overlongPresenceField }},
		{"connected server name", func(params *LoginParams) { params.ConnectedServerName = overlongPresenceField }},
		{"client language", func(params *LoginParams) { params.ClientLanguage = overlongPresenceField }},
	}
	for _, test := range tests {
		t.Run(test.field, func(t *testing.T) {
			t.Parallel()

			params := LoginParams{
				NetworkID:          uuid.NewString(),
				PlayerID:           uuid.NewString(),
				Name:               "PlayerOne",
				DisplayName:        "PlayerOne",
				ConnectedProxyName: "proxy-1",
				ClientLanguage:     "en_US",
			}
			test.lengthen(&params)
			store := cache.NewMemoryPlayerStore()
			service := newTestPlayerService(newDBThatFailsTestOnAnyStatement(t), store, nil)

			_, err := service.Login(context.Background(), params)

			require.ErrorIs(t, err, cache.ErrOnlinePlayerFieldTooLong)
			require.ErrorContains(t, err, test.field+" is longer")
			require.False(t, store.IsPlayerOnline(context.Background(), params.NetworkID, params.PlayerID))
		})
	}
}

func TestReconcileOnlinePlayerRefusesOverlongDisplayNameBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	store := cache.NewMemoryPlayerStore()
	service := newTestPlayerService(newDBThatFailsTestOnAnyStatement(t), store, nil)

	_, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
		PlayerID:    playerID,
		Name:        "PlayerOne",
		DisplayName: overlongPresenceField,
		SessionID:   uuid.NewString(),
	})

	require.ErrorIs(t, err, cache.ErrOnlinePlayerFieldTooLong)
	require.False(t, store.IsPlayerOnline(context.Background(), networkID, playerID))
}

func TestSwitchServerRefusesOverlongServerNameAndKeepsTheStoredOne(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	store := cache.NewMemoryPlayerStore()
	require.NoError(t, store.SetOnlinePlayer(context.Background(), networkID, playerID, cache.OnlinePlayerData{
		PlayerID:            playerID,
		Name:                "PlayerOne",
		ConnectedServerName: "lobby-1",
	}))
	service := newTestPlayerService(newDBThatFailsTestOnAnyStatement(t), store, nil)

	err := service.SwitchServer(context.Background(), SwitchServerParams{
		NetworkID:     networkID,
		PlayerID:      playerID,
		NewServerName: overlongPresenceField,
	})

	require.ErrorIs(t, err, cache.ErrOnlinePlayerFieldTooLong)
	presence, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	require.NoError(t, err)
	require.Equal(t, "lobby-1", presence.ConnectedServerName)
}
