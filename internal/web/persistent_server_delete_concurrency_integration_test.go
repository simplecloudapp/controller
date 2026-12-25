//go:build integration

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	persistentServerDeleteRaceNetworkID = "41000000-0000-0000-0000-000000000011"
	persistentServerDeleteRaceServerID  = "61000000-0000-0000-0000-000000000011"
	persistentServerDeleteRaceLockKey   = int64(7_281_101)
)

func TestConcurrentPersistentServerDeletesPublishOnce(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	require.NoError(t, seedPersistentServerDeleteRaceFixture(t.Context(), database.DB()))

	gate, err := database.Pool().Acquire(t.Context())
	require.NoError(t, err)
	t.Cleanup(gate.Release)
	_, err = gate.Exec(t.Context(), `SELECT pg_advisory_lock($1)`, persistentServerDeleteRaceLockKey)
	require.NoError(t, err)
	gateLocked := true
	t.Cleanup(func() {
		if !gateLocked {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = gate.Exec(ctx, `SELECT pg_advisory_unlock($1)`, persistentServerDeleteRaceLockKey)
	})

	scoped := newPersistentServerAtomicityRequest(t, database, persistentServerDeleteRaceNetworkID)
	subscription := subscribePersistentServerAtomicityEvent(t, persistentServerDeleteRaceNetworkID, "deleted")
	deletePath := "/v0/persistent-servers?persistent_server_id=" + persistentServerDeleteRaceServerID

	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstResult <- exercisePersistentServerAtomicityHandler(
			scoped,
			http.MethodDelete,
			deletePath,
			"",
			(*HTTPNetworkScopedRequest).handleDeletePersistentServer,
		)
	}()
	waitForPersistentServerDeleteLockWaiters(t, database.DB(), 1)

	secondResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		secondResult <- exercisePersistentServerAtomicityHandler(
			scoped,
			http.MethodDelete,
			deletePath,
			"",
			(*HTTPNetworkScopedRequest).handleDeletePersistentServer,
		)
	}()
	waitForPersistentServerDeleteLockWaiters(t, database.DB(), 2)

	_, err = gate.Exec(t.Context(), `SELECT pg_advisory_unlock($1)`, persistentServerDeleteRaceLockKey)
	require.NoError(t, err)
	gateLocked = false

	first := receivePersistentServerDeleteResult(t, firstResult)
	second := receivePersistentServerDeleteResult(t, secondResult)
	assert.Equal(t, http.StatusOK, first.Code)
	assertNetworkHandlerJSON(t, second, http.StatusNotFound, map[string]any{"error": "Persistent server not found"})
	assertDatabaseCount(
		t,
		database.DB(),
		`SELECT count(*) FROM persistent_servers WHERE id = $1`,
		0,
		persistentServerDeleteRaceServerID,
	)

	message, err := subscription.NextMsg(time.Second)
	require.NoError(t, err, "receive the winning deleted event")
	var event pb.PersistentServerDeletedEvent
	require.NoError(t, proto.Unmarshal(message.Data, &event))
	assert.Equal(t, persistentServerDeleteRaceNetworkID, event.GetNetworkId())
	assert.Equal(t, persistentServerDeleteRaceServerID, event.GetPersistentServerId())
	assert.Equal(t, "delete-race-original", event.GetName())
	require.NotNil(t, event.GetConfig())

	_, err = subscription.NextMsg(150 * time.Millisecond)
	assert.True(t, errors.Is(err, natsgo.ErrTimeout), "the losing delete must not publish a duplicate event: %v", err)
}

func seedPersistentServerDeleteRaceFixture(ctx context.Context, database testsupport.DBTX) error {
	statements := []struct {
		query string
		args  []any
	}{
		{
			query: `INSERT INTO mc_networks (id, name)
				VALUES ($1, 'persistent-server-delete-race')`,
			args: []any{persistentServerDeleteRaceNetworkID},
		},
		{
			query: `INSERT INTO persistent_servers (
					id, mc_network_id, name, type, min_memory, max_memory, max_players,
					priority, tags, properties, workflows_config, source_type, image, active
				) VALUES (
					$1, $2, 'delete-race-original', 'SERVER', 512, 1024, 20,
					1, '{}', '{}', '{"when":{"start":[],"stop":[]},"manual":[]}',
					'image', 'example/server', true
				)`,
			args: []any{persistentServerDeleteRaceServerID, persistentServerDeleteRaceNetworkID},
		},
		{
			query: `CREATE FUNCTION block_persistent_server_delete() RETURNS trigger AS $$
				BEGIN
					PERFORM pg_advisory_xact_lock(7281101);
					RETURN OLD;
				END;
				$$ LANGUAGE plpgsql`,
		},
		{
			query: `CREATE TRIGGER block_persistent_server_delete
				BEFORE DELETE ON persistent_servers
				FOR EACH ROW EXECUTE FUNCTION block_persistent_server_delete()`,
		},
	}
	for index, statement := range statements {
		if _, err := database.Exec(ctx, statement.query, statement.args...); err != nil {
			return fmt.Errorf("seed persistent-server delete race fixture statement %d: %w", index, err)
		}
	}
	return nil
}

func waitForPersistentServerDeleteLockWaiters(
	t *testing.T,
	database testsupport.DBTX,
	want int,
) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var got int
		err := database.QueryRow(t.Context(), `
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND pid <> pg_backend_pid()
			  AND wait_event_type = 'Lock'
			  AND query LIKE '%persistent_servers%'`).Scan(&got)
		require.NoError(t, err)
		if got >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d persistent-server delete lock waiters", want)
}

func receivePersistentServerDeleteResult(
	t *testing.T,
	result <-chan *httptest.ResponseRecorder,
) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case response := <-result:
		return response
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for persistent-server delete response")
		return nil
	}
}
