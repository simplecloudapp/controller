//go:build integration

package server

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	"controller-v2/internal/nats"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	stateEventNetworkID          = "0f000000-0000-4000-8000-000000000001"
	stateEventGroupID            = "0f000000-0000-4000-8000-000000000301"
	stateEventPersistentServerID = "0f000000-0000-4000-8000-000000000401"
	stateEventServerID           = "0f000000-0000-4000-8000-000000000201"
	checkViolationState          = "23514"
)

const stateEventNetworkSeed = `
INSERT INTO mc_networks (id, name) VALUES ('` + stateEventNetworkID + `', 'state-events');
INSERT INTO serverhosts (mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
VALUES ('` + stateEventNetworkID + `', 'host', 8192, 'host');
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image)
VALUES ('` + stateEventGroupID + `', '` + stateEventNetworkID + `', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest');
INSERT INTO persistent_servers (id, mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image)
VALUES ('` + stateEventPersistentServerID + `', '` + stateEventNetworkID + `', 'survival', 'SERVER', 1024, 2048, 50, 'image', 'survival:latest');`

const stateEventServerInsert = `
INSERT INTO servers (id, mc_network_id, server_group_id, persistent_server_id, numerical_id, min_memory, max_memory, max_players, state)
VALUES ($1, $2, $3, $4, 1, 512, 1024, 20, $5)`

var serverIntegrationEnvironment *testsupport.Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start integration environment: %v\n", err)
		os.Exit(1)
	}
	serverIntegrationEnvironment = environment

	exitCode := m.Run()
	if err := environment.Close(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "close integration environment: %v\n", err)
		exitCode = 1
	}
	os.Exit(exitCode)
}

// stateEventFixture is one network with one server, and a publisher whose
// events carry the network's revision.
type stateEventFixture struct {
	pool                *pgxpool.Pool
	scopeFactory        networkscope.Factory
	publisherConnection *natsgo.Conn
	publisher           *events.EventPublisher
	metadataStore       cache.MetadataStore
	metricsStore        cache.MetricsStore
}

func TestStateEventsCarryARevisionAtOrAboveTheirChange(t *testing.T) {
	serverEvent := func(action string) string { return stateEventNetworkID + ".event.server." + action }
	tests := []struct {
		name             string
		serverState      string
		persistent       bool
		eventSubjects    []string
		changeAndPublish func(ctx context.Context, f stateEventFixture) error
	}{
		{
			name:             "starting",
			serverState:      util.ServerStatePreparing,
			eventSubjects:    []string{serverEvent("state-changed")},
			changeAndPublish: handleStartingEvent,
		},
		{
			name:             "first successful ping makes the server available",
			serverState:      util.ServerStateStarting,
			eventSubjects:    []string{serverEvent("state-changed")},
			changeAndPublish: handleSuccessfulPing,
		},
		{
			name:             "stop moves the server to stopping",
			serverState:      util.ServerStateAvailable,
			eventSubjects:    []string{serverEvent("state-changed")},
			changeAndPublish: stopServer,
		},
		{
			name:             "stopped group server",
			serverState:      util.ServerStateStopping,
			eventSubjects:    []string{serverEvent("stopped")},
			changeAndPublish: handleStoppedEvent,
		},
		{
			name:        "stopped persistent server",
			serverState: util.ServerStateStopping,
			persistent:  true,
			eventSubjects: []string{
				serverEvent("stopped"),
				stateEventNetworkID + ".event.persistent-server.stopped",
			},
			changeAndPublish: handleStoppedEvent,
		},
		{
			name:             "cleanup complete deletes a group server",
			serverState:      util.ServerStateCleanup,
			eventSubjects:    []string{serverEvent("deleted")},
			changeAndPublish: handleCleanupComplete,
		},
		{
			name:             "cleanup complete deletes a persistent server's server",
			serverState:      util.ServerStateCleanup,
			persistent:       true,
			eventSubjects:    []string{serverEvent("deleted")},
			changeAndPublish: handleCleanupComplete,
		},
		{
			name:             "stuck server deleted",
			serverState:      util.ServerStatePreparing,
			eventSubjects:    []string{serverEvent("deleted")},
			changeAndPublish: deleteStuckServer,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newStateEventFixture(t, test.serverState, test.persistent)
			subscriptions := subscribeStateEvents(t, test.eventSubjects)

			err := test.changeAndPublish(t.Context(), f)

			require.NoError(t, err)
			changeRevision, err := testsupport.ReadLastChangeRevision(t.Context(), f.pool, "server", stateEventServerID)
			require.NoError(t, err)
			for _, subscription := range subscriptions {
				event, err := subscription.NextMsg(5 * time.Second)
				require.NoError(t, err, subscription.Subject)
				eventRevision, err := strconv.ParseUint(event.Header.Get(networkstate.RevisionHeader), 10, 64)
				require.NoError(t, err, subscription.Subject)
				require.GreaterOrEqual(t, eventRevision, changeRevision,
					"%s carries a revision at or above the change it announces", subscription.Subject)
			}
		})
	}
}

func TestStoppedServerWhoseCleanupStateFailsToStoreSendsNoStopEvent(t *testing.T) {
	for _, test := range []struct {
		name       string
		persistent bool
	}{
		{name: "group server", persistent: false},
		{name: "persistent server", persistent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newStateEventFixture(t, util.ServerStateStopping, test.persistent)
			_, err := f.pool.Exec(t.Context(),
				`ALTER TABLE servers ADD CONSTRAINT servers_state_never_cleanup CHECK (state <> '`+util.ServerStateCleanup+`')`)
			require.NoError(t, err)
			networkEvents := subscribeStateEvents(t, []string{stateEventNetworkID + ".event.>"})[0]

			err = handleStoppedEvent(t.Context(), f)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			require.Equal(t, checkViolationState, pgErr.Code)
			// One connection delivers in order, so an event the handler sent
			// arrives before this marker.
			markerSubject := stateEventNetworkID + ".event.test-marker"
			require.NoError(t, f.publisherConnection.Publish(markerSubject, nil))
			firstEvent, err := networkEvents.NextMsg(5 * time.Second)
			require.NoError(t, err)
			require.Equal(t, markerSubject, firstEvent.Subject, "an event went out for a state that was never stored")
		})
	}
}

func handleStartingEvent(ctx context.Context, f stateEventFixture) error {
	handler := NewStartingHandler(f.scopeFactory, f.publisher, f.metadataStore)
	event := &pb.InternalServerStartingEvent{ServerId: stateEventServerID, Ip: "10.0.0.1", Port: 25565}
	return handler.Handle(ctx, event, stateEventNetworkID)
}

func handleSuccessfulPing(ctx context.Context, f stateEventFixture) error {
	disabledTelemetry, err := telemetry.NewTelemetry(&telemetry.Provider{})
	if err != nil {
		return err
	}
	handler := NewStatusHandler(f.scopeFactory, f.metricsStore, f.metadataStore, f.publisher, disabledTelemetry)
	status := &pb.ServerStatusEvent{ServerId: stateEventServerID, Ping: &pb.PingStatus{Successful: true}}
	report, err := receiveStatusReport(status)
	if err != nil {
		return err
	}
	return handler.Handle(ctx, status, report)
}

// receiveStatusReport sends status as a request and returns it as received,
// because the handler answers the report on its reply subject.
func receiveStatusReport(status *pb.ServerStatusEvent) (*natsgo.Msg, error) {
	connection := serverIntegrationEnvironment.NATS()
	subject := stateEventNetworkID + ".server." + stateEventServerID + ".status"
	reports, err := connection.SubscribeSync(subject)
	if err != nil {
		return nil, err
	}
	if err := reports.AutoUnsubscribe(1); err != nil {
		return nil, err
	}
	payload, err := proto.Marshal(status)
	if err != nil {
		return nil, err
	}
	if err := connection.PublishRequest(subject, connection.NewRespInbox(), payload); err != nil {
		return nil, err
	}
	return reports.NextMsg(5 * time.Second)
}

func stopServer(ctx context.Context, f stateEventFixture) error {
	service := NewStopService(&recordingStopRequestDispatcher{}, f.metadataStore, f.publisher)
	scope, err := f.scopeFactory.ForNetwork(stateEventNetworkID)
	if err != nil {
		return err
	}
	_, err = service.StopServers(ctx, scope, []string{stateEventServerID})
	return err
}

func handleStoppedEvent(ctx context.Context, f stateEventFixture) error {
	handler := NewStoppedHandler(f.scopeFactory, f.publisher, f.metadataStore)
	event := &pb.InternalServerStoppedEvent{ServerId: stateEventServerID}
	return handler.Handle(ctx, event, stateEventNetworkID)
}

func handleCleanupComplete(ctx context.Context, f stateEventFixture) error {
	handler := NewCleanupCompleteHandler(f.scopeFactory, f.publisher)
	event := &pb.InternalServerCleanupCompleteEvent{ServerId: stateEventServerID}
	return handler.Handle(ctx, event, stateEventNetworkID)
}

func deleteStuckServer(ctx context.Context, f stateEventFixture) error {
	scope, err := f.scopeFactory.ForNetwork(stateEventNetworkID)
	if err != nil {
		return err
	}
	var serverID pgtype.UUID
	if err := serverID.Scan(stateEventServerID); err != nil {
		return err
	}
	stuckServer, err := scope.Queries().GetServer(ctx, serverID)
	if err != nil {
		return err
	}
	deleter := NewDeleter(nil, nil, f.metadataStore, WithEventPublisher(f.publisher), WithGracePeriod(-time.Second))
	deleter.OnNATSConnected()
	_, err = deleter.DeleteStuckServers(ctx, scope, []util.ServerWithMetrics{{Server: &stuckServer}})
	return err
}

// newStateEventFixture seeds a network whose one server is in serverState,
// in the group or, when persistent, of the persistent server.
func newStateEventFixture(t *testing.T, serverState string, persistent bool) stateEventFixture {
	t.Helper()
	database, cleanup, err := serverIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	_, err = pool.Exec(t.Context(), stateEventNetworkSeed)
	require.NoError(t, err)
	var groupID, persistentServerID any = stateEventGroupID, nil
	if persistent {
		groupID, persistentServerID = nil, stateEventPersistentServerID
	}
	_, err = pool.Exec(t.Context(), stateEventServerInsert,
		stateEventServerID, stateEventNetworkID, groupID, persistentServerID, serverState)
	require.NoError(t, err)

	publisherConnection, err := natsgo.Connect(serverIntegrationEnvironment.NATSURL())
	require.NoError(t, err)
	natsManager := nats.NewConnectionManager(publisherConnection)
	t.Cleanup(natsManager.Close)
	metadataStore := cache.NewMetadataStore(cache.NewMemoryStore(time.Minute, 10), time.Minute)
	t.Cleanup(func() { require.NoError(t, metadataStore.Close()) })
	metricsStore := cache.NewMetricsStore(cache.NewMemoryStore(time.Minute, 10), 0)
	t.Cleanup(func() { require.NoError(t, metricsStore.Close()) })
	return stateEventFixture{
		pool:                pool,
		scopeFactory:        networkscope.NewFactory(pool, nil),
		publisherConnection: publisherConnection,
		publisher:           events.NewEventPublisher(natsManager, nil, networkstate.NewPrimaryCommitReporter(pool, natsManager)),
		metadataStore:       metadataStore,
		metricsStore:        metricsStore,
	}
}

func subscribeStateEvents(t *testing.T, subjects []string) []*natsgo.Subscription {
	t.Helper()
	connection := serverIntegrationEnvironment.NATS()
	subscriptions := make([]*natsgo.Subscription, 0, len(subjects))
	for _, subject := range subjects {
		subscription, err := connection.SubscribeSync(subject)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, subscription.Unsubscribe()) })
		subscriptions = append(subscriptions, subscription)
	}
	require.NoError(t, connection.Flush())
	return subscriptions
}
