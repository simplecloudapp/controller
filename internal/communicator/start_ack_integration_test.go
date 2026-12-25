//go:build integration

package communicator

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/server"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestStartAcknowledgmentPreservesLifecycleOrdering(t *testing.T) {
	for _, kind := range []string{"group", "persistent"} {
		t.Run(kind, func(t *testing.T) {
			for _, state := range []string{"QUEUED", "PREPARING", "STARTING", "AVAILABLE", "INGAME", "STOPPING", "CLEANUP", "STOPPED"} {
				t.Run(state+" before ACK", func(t *testing.T) {
					runStartAcknowledgmentCase(t, state, false, kind == "persistent")
				})
			}
			t.Run("ACK names a different queued server", func(t *testing.T) {
				runStartAcknowledgmentCase(t, "QUEUED", true, kind == "persistent")
			})
		})
	}
}

func runStartAcknowledgmentCase(t *testing.T, stateBeforeACK string, mismatchedID, persistent bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		fixture := newStartIntegrationFixture()
		require.NoError(t, fixture.seed(ctx, database))
		persistentID := uuid.New()
		startRequest := fixture.startRequest()
		if persistent {
			_, err := database.Exec(ctx, `INSERT INTO persistent_servers
				(id, mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image)
				VALUES ($1, $2, 'integration-persistent', 'SERVER', 512, 1024, 20, 'image', 'server:latest')`,
				persistentID, fixture.networkID)
			require.NoError(t, err)
			_, err = database.Exec(ctx, `UPDATE servers SET server_group_id = NULL, persistent_server_id = $1 WHERE id = $2`,
				persistentID, fixture.serverID)
			require.NoError(t, err)
			startRequest.ServerConfig = &pb.StartServerRequest_PersistentServer{
				PersistentServer: &pb.PersistentServerConfig{
					BaseConfig: &pb.BaseServerConfig{Name: "integration-persistent"},
				},
			}
		}
		scope, err := networkscope.NewFactory(database, nil).ForNetwork(fixture.networkID.String())
		require.NoError(t, err)
		ackID := fixture.serverID
		if mismatchedID {
			ackID = uuid.New()
			_, err := database.Exec(ctx, `INSERT INTO servers
				(id, mc_network_id, server_group_id, serverhost_id, numerical_id,
				 min_memory, max_memory, max_players, state)
				VALUES ($1, $2, $3, $4, 8, 512, 1024, 20, 'QUEUED')`,
				ackID, fixture.networkID, fixture.serverGroupID, fixture.serverhostID)
			require.NoError(t, err)
		}
		requests, err := integrationEnvironment.NATS().QueueSubscribeSync(
			fmt.Sprintf("%s.serverhost.%s.start", fixture.networkID, fixture.serverhostID), "start-ack-test")
		require.NoError(t, err)
		defer func() { require.NoError(t, requests.Unsubscribe()) }()
		started, err := integrationEnvironment.NATS().QueueSubscribeSync(fmt.Sprintf("%s.event.server.started", fixture.networkID), "start-ack-test")
		require.NoError(t, err)
		defer func() { require.NoError(t, started.Unsubscribe()) }()
		persistentStarted, err := integrationEnvironment.NATS().QueueSubscribeSync(
			fmt.Sprintf("%s.event.persistent-server.started", fixture.networkID), "start-ack-test")
		require.NoError(t, err)
		defer func() { require.NoError(t, persistentStarted.Unsubscribe()) }()
		require.NoError(t, integrationEnvironment.NATS().Flush())

		communicator := NewNatsServerHostCommunicator(integrationManager,
			events.NewEventPublisher(integrationManager, nil, networkstate.NewPrimaryCommitReporter(database, integrationManager)), nil, nil)
		done := make(chan struct{})
		go func() {
			defer close(done)
			communicator.sendStartToServerhost(ctx, scope, fixture.networkID.String(), server.StartRequestAndHost{
				Request: startRequest, Host: &db.Serverhost{ID: uuidToPG(fixture.serverhostID)},
			})
		}()
		defer func() { cancel(); <-done }()
		request, err := requests.NextMsgWithContext(ctx)
		require.NoError(t, err)

		// Hold the real NATS reply until the earlier lifecycle update has completed
		// in this transaction, using the same transitions as starting/status/stop handlers.
		queries := scope.Queries()
		switch stateBeforeACK {
		case "STARTING", "AVAILABLE", "INGAME":
			_, transitioned, err := queries.UpdateServerToStarting(ctx, uuidToPG(fixture.serverID),
				pgtype.Text{String: "127.0.0.1", Valid: true}, pgtype.Int8{Int64: 25565, Valid: true})
			require.NoError(t, err)
			require.True(t, transitioned)
			if stateBeforeACK == "AVAILABLE" || stateBeforeACK == "INGAME" {
				transitioned, err = queries.TransitionServerStartingToAvailable(ctx, uuidToPG(fixture.serverID))
				require.NoError(t, err)
				require.True(t, transitioned)
			}
			if stateBeforeACK == "INGAME" {
				require.NoError(t, queries.UpdateServerState(ctx, uuidToPG(fixture.serverID), stateBeforeACK))
			}
		case "STOPPING":
			transitioned, err := queries.TransitionServerToStopping(ctx, uuidToPG(fixture.serverID))
			require.NoError(t, err)
			require.True(t, transitioned)
		case "PREPARING", "CLEANUP", "STOPPED":
			require.NoError(t, queries.UpdateServerState(ctx, uuidToPG(fixture.serverID), stateBeforeACK))
		}
		payload, err := proto.Marshal(&pb.StartServerAcknowledgment{ServerId: ackID.String(), Accepted: true})
		require.NoError(t, err)
		require.NoError(t, request.Respond(payload))
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("start ACK was not processed before deadline")
		}
		wantState := stateBeforeACK
		wantEvent := !mismatchedID
		if stateBeforeACK == "QUEUED" && wantEvent {
			wantState = "PREPARING"
		}
		record, err := queries.GetServer(ctx, uuidToPG(fixture.serverID))
		require.NoError(t, err)
		require.Equal(t, wantState, record.State, "late ACK must not rewind the lifecycle")
		if mismatchedID {
			other, err := queries.GetServer(ctx, uuidToPG(ackID))
			require.NoError(t, err)
			require.Equal(t, "QUEUED", other.State, "ACK must not change another server")
		}
		if wantEvent {
			message, err := started.NextMsgWithContext(ctx)
			require.NoError(t, err)
			var event pb.ServerStartedEvent
			require.NoError(t, proto.Unmarshal(message.Data, &event))
			require.Equal(t, fixture.serverID.String(), event.ServerId)
			require.Equal(t, fixture.networkID.String(), event.NetworkId)
			require.Equal(t, pb.ServerState_SERVER_STATE_PREPARING, event.State, "preserve the existing callback payload")
			if persistent {
				require.Equal(t, persistentID.String(), event.PersistentServerId)
				require.NotNil(t, event.PersistentServerConfig)
				message, err = persistentStarted.NextMsgWithContext(ctx)
				require.NoError(t, err, "delayed persistent ACK must preserve the dedicated callback and cache invalidation event")
				var persistentEvent pb.PersistentServerStartedEvent
				require.NoError(t, proto.Unmarshal(message.Data, &persistentEvent))
				require.Equal(t, fixture.serverID.String(), persistentEvent.ServerId)
				require.Equal(t, fixture.networkID.String(), persistentEvent.NetworkId)
				require.Equal(t, persistentID.String(), persistentEvent.PersistentServerId)
				require.Equal(t, pb.ServerState_SERVER_STATE_PREPARING, persistentEvent.GetRuntimeInfo().GetState())
			} else {
				require.Equal(t, fixture.serverGroupID.String(), event.ServerGroupId)
				require.NotNil(t, event.GroupConfig)
			}
		}
		_, err = started.NextMsg(100 * time.Millisecond)
		require.ErrorIs(t, err, natsgo.ErrTimeout, "one callback per accepted identity-matching ACK, none for a mismatched ACK")
		_, err = persistentStarted.NextMsg(100 * time.Millisecond)
		require.ErrorIs(t, err, natsgo.ErrTimeout, "only persistent starts publish the dedicated callback")
		return nil
	})
	require.NoError(t, err)
}

func TestStartedEventsCarryARevisionAtOrAboveThePreparingState(t *testing.T) {
	tests := []struct {
		name       string
		persistent bool
		eventNames []string
	}{
		{name: "group server", eventNames: []string{"server.started"}},
		{name: "persistent server", persistent: true, eventNames: []string{"server.started", "persistent-server.started"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			pool := database.Pool()
			fixture := newStartIntegrationFixture()
			require.NoError(t, fixture.seed(t.Context(), pool))
			startRequest := fixture.startRequest()
			if test.persistent {
				persistentID := uuid.New()
				_, err = pool.Exec(t.Context(), `INSERT INTO persistent_servers
					(id, mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image)
					VALUES ($1, $2, 'integration-persistent', 'SERVER', 512, 1024, 20, 'image', 'server:latest')`,
					persistentID, fixture.networkID)
				require.NoError(t, err)
				_, err = pool.Exec(t.Context(), `UPDATE servers SET server_group_id = NULL, persistent_server_id = $1 WHERE id = $2`,
					persistentID, fixture.serverID)
				require.NoError(t, err)
				startRequest.ServerConfig = &pb.StartServerRequest_PersistentServer{
					PersistentServer: &pb.PersistentServerConfig{
						BaseConfig: &pb.BaseServerConfig{Name: "integration-persistent"},
					},
				}
			}
			scope, err := networkscope.NewFactory(pool, nil).ForNetwork(fixture.networkID.String())
			require.NoError(t, err)
			acceptStartRequests(t, fixture)
			subscriptions := make([]*natsgo.Subscription, 0, len(test.eventNames))
			for _, eventName := range test.eventNames {
				subscription, err := integrationEnvironment.NATS().SubscribeSync(fixture.networkID.String() + ".event." + eventName)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, subscription.Unsubscribe()) })
				subscriptions = append(subscriptions, subscription)
			}
			require.NoError(t, integrationEnvironment.NATS().Flush())
			publisher := events.NewEventPublisher(integrationManager, nil, networkstate.NewPrimaryCommitReporter(pool, integrationManager))
			communicator := NewNatsServerHostCommunicator(integrationManager, publisher, nil, nil)

			communicator.sendStartToServerhost(t.Context(), scope, fixture.networkID.String(), server.StartRequestAndHost{
				Request: startRequest,
				Host:    &db.Serverhost{ID: uuidToPG(fixture.serverhostID)},
			})

			preparingRevision, err := testsupport.ReadLastChangeRevision(t.Context(), pool, "server", fixture.serverID.String())
			require.NoError(t, err)
			for _, subscription := range subscriptions {
				event, err := subscription.NextMsg(5 * time.Second)
				require.NoError(t, err, subscription.Subject)
				eventRevision, err := strconv.ParseUint(event.Header.Get(networkstate.RevisionHeader), 10, 64)
				require.NoError(t, err, subscription.Subject)
				require.GreaterOrEqual(t, eventRevision, preparingRevision, subscription.Subject)
			}
		})
	}
}

// acceptStartRequests answers every start request to fixture's serverhost
// with an accepting acknowledgment for fixture's server.
func acceptStartRequests(t *testing.T, fixture startIntegrationFixture) {
	t.Helper()
	acknowledgment, err := proto.Marshal(&pb.StartServerAcknowledgment{ServerId: fixture.serverID.String(), Accepted: true})
	require.NoError(t, err)
	subject := fmt.Sprintf("%s.serverhost.%s.start", fixture.networkID, fixture.serverhostID)
	startRequests, err := integrationEnvironment.NATS().Subscribe(subject, func(request *natsgo.Msg) {
		_ = request.Respond(acknowledgment)
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, startRequests.Unsubscribe()) })
}
