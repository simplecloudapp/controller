//go:build integration

package player

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	natspkg "controller-v2/internal/nats"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWaitingPropertyWritePublishesWhatThePreviousWriterCommitted(t *testing.T) {
	database, cleanup, err := playerIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	seedOfflinePlayer(t, database.DB(), networkID, playerID)
	playerEvents := subscribePlayerEvents(t, networkID)
	manager := natspkg.NewConnectionManager(playerIntegrationEnvironment.NATS())
	publisher := events.NewEventPublisher(manager, nil, nil)
	service := newTestPlayerService(database.DB(), cache.NewMemoryPlayerStore(), publisher)

	writes := []struct {
		name  string
		write func(context.Context) error
	}{
		{"replace", func(ctx context.Context) error {
			return service.UpdatePlayerProperties(ctx, networkID, playerID, map[string]string{"rank": "admin"})
		}},
		{"merge", func(ctx context.Context) error {
			return service.PatchPlayerProperties(ctx, networkID, playerID, map[string]string{"rank": "admin"})
		}},
		{"delete", func(ctx context.Context) error {
			return service.DeletePlayerProperties(ctx, networkID, playerID, []string{"team"})
		}},
	}

	for _, test := range writes {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			holder, err := database.Pool().Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(t.Context()) }()
			_, err = holder.Exec(ctx, `UPDATE network_players SET properties = '{"rank":"member","team":"red"}'
				WHERE network_id = $1 AND player_id = $2`, networkID, playerID)
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() { done <- test.write(ctx) }()

			// Commit only after the second statement has taken its snapshot.
			for blocked := false; !blocked; {
				select {
				case err := <-done:
					t.Fatalf("write finished before the row lock was released (err: %v)", err)
				case <-time.After(10 * time.Millisecond):
				}
				row := holder.QueryRow(ctx, `SELECT EXISTS (
					SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
				)`)
				require.NoError(t, row.Scan(&blocked))
			}
			require.NoError(t, holder.Commit(ctx))
			require.NoError(t, <-done)

			event := &playerv2.PlayerPropertiesUpdatedEvent{}
			receivePlayerEvent(t, playerEvents, networkID, "properties-updated", event)
			require.Equal(t, map[string]string{"rank": "member", "team": "red"}, event.GetOldProperties())
			config := event.GetConfig()
			require.Equal(t, event.GetProperties(), config.GetProperties())
		})
	}
}
