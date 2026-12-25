package player

import (
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestDisconnectConfigUsesTheRowReturnedByThePlaytimeUpdate(t *testing.T) {
	t.Parallel()

	firstSeen := time.Date(2026, 5, 31, 11, 50, 56, 0, time.UTC)
	lastSeen := time.Date(2026, 6, 19, 11, 40, 4, 0, time.UTC)
	playerBeforeDisconnect := WithOnlineStatus{
		Name:              "Alex",
		LastSeen:          lastSeen.Add(-time.Hour),
		OnlineTimeSeconds: 5000,
		Properties:        map[string]string{"rank": "member"},
	}
	updatedPlayer := db.NetworkPlayer{
		FirstSeen:         pgtype.Timestamptz{Time: firstSeen, Valid: true},
		LastSeen:          pgtype.Timestamptz{Time: lastSeen, Valid: true},
		OnlineTimeSeconds: 5090,
		Properties:        []byte(`{"rank":"admin"}`),
	}

	config := newDisconnectPlayerConfig(playerBeforeDisconnect, updatedPlayer, "ended-session")
	require.Equal(t, firstSeen.UnixMilli(), config.GetFirstSeen())
	require.Equal(t, lastSeen.UnixMilli(), config.GetLastSeen())
	require.Equal(t, updatedPlayer.OnlineTimeSeconds, config.GetOnlineTimeSeconds())
	require.Equal(t, map[string]string{"rank": "admin"}, config.GetProperties())
	require.Equal(t, "ended-session", config.GetSessionId())
}
