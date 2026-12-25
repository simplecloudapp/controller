package server

import (
	"bufio"
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/nats"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingCommitReporter stands in for a database that can't be reached, so
// events go out without the revision headers.
type failingCommitReporter struct{}

func (failingCommitReporter) ReportCommit(context.Context, pgtype.UUID) (networkstate.Head, error) {
	return networkstate.Head{}, errors.New("this test has no database")
}

type stopServiceTestExecutor struct{}

func (stopServiceTestExecutor) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (stopServiceTestExecutor) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, nil
}

func (stopServiceTestExecutor) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return nil
}

func TestStopServersRejectsAnInvalidServerID(t *testing.T) {
	t.Parallel()

	scope, err := networkscope.NewFactory(stopServiceTestExecutor{}, nil).
		ForNetwork("00000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatalf("create network scope: %v", err)
	}

	service := NewStopService(nil, nil, nil)
	_, err = service.StopServers(t.Context(), scope, []string{"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"})

	if !errors.Is(err, ErrInvalidServerID) {
		t.Fatalf("error = %v, want errors.Is(error, ErrInvalidServerID)", err)
	}
}

func TestStopServersLaterConfigDecodeFailureLeavesEntireBatchUnchanged(t *testing.T) {
	t.Parallel()

	networkID := pgxUUID(11)
	firstServerID := pgxUUID(12)
	secondServerID := pgxUUID(13)
	secondGroupID := pgxUUID(14)
	firstGroupID := pgxUUID(15)
	executor := &stopPreflightTestExecutor{
		servers: map[string]db.Server{
			firstServerID.String(): {
				ID:            firstServerID,
				McNetworkID:   networkID,
				ServerGroupID: firstGroupID,
				State:         util.ServerStateAvailable,
			},
			secondServerID.String(): {
				ID:            secondServerID,
				McNetworkID:   networkID,
				ServerGroupID: secondGroupID,
				State:         util.ServerStateIngame,
			},
		},
		groups: map[string]db.ServerGroup{
			firstGroupID.String(): {
				ID:          firstGroupID,
				McNetworkID: networkID,
			},
			secondGroupID.String(): {
				ID:              secondGroupID,
				McNetworkID:     networkID,
				WorkflowsConfig: []byte(`{`),
			},
		},
	}
	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(networkID.String())
	require.NoError(t, err)
	dispatcher := &recordingStopRequestDispatcher{}
	// Any event sent here panics at the nil commit reporter and fails the test.
	publisher := events.NewEventPublisher(&nats.ConnectionManager{}, nil, nil)
	service := NewStopService(dispatcher, noopStopMetadataStore{}, publisher)

	_, err = service.StopServers(
		t.Context(),
		scope,
		[]string{firstServerID.String(), secondServerID.String()},
	)

	require.ErrorContains(t, err, "decode server group workflows config")
	assert.Equal(t, util.ServerStateAvailable, executor.servers[firstServerID.String()].State)
	assert.Equal(t, util.ServerStateIngame, executor.servers[secondServerID.String()].State)
	assert.Empty(t, executor.updates)
	assert.Empty(t, dispatcher.calls)
}

func TestStopServersDispatchesTransitionedServersWhenLaterUpdateFails(t *testing.T) {
	t.Parallel()

	networkID := pgxUUID(21)
	firstServerID := pgxUUID(22)
	secondServerID := pgxUUID(23)
	updateErr := errors.New("update unavailable")
	executor := &stopPreflightTestExecutor{
		servers: map[string]db.Server{
			firstServerID.String(): {
				ID:          firstServerID,
				McNetworkID: networkID,
				State:       util.ServerStateAvailable,
			},
			secondServerID.String(): {
				ID:          secondServerID,
				McNetworkID: networkID,
				State:       util.ServerStateIngame,
			},
		},
		updateErrors: map[string]error{secondServerID.String(): updateErr},
	}
	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(networkID.String())
	require.NoError(t, err)
	dispatcher := &recordingStopRequestDispatcher{}
	service := NewStopService(dispatcher, noopStopMetadataStore{}, nil)

	_, err = service.StopServers(
		t.Context(),
		scope,
		[]string{firstServerID.String(), secondServerID.String()},
	)

	require.ErrorIs(t, err, updateErr)
	assert.Equal(t, util.ServerStateStopping, executor.servers[firstServerID.String()].State)
	assert.Equal(t, util.ServerStateIngame, executor.servers[secondServerID.String()].State)
	assert.Equal(t, []string{firstServerID.String()}, executor.updates)
	require.Len(t, dispatcher.calls, 1)
	assert.Equal(t, []string{firstServerID.String()}, dispatcher.calls[0])
}

func TestStopServersDoesNotOverwriteConcurrentCleanupTransition(t *testing.T) {
	t.Parallel()

	networkID := pgxUUID(31)
	serverID := pgxUUID(32)
	alreadyStoppingServerID := pgxUUID(33)
	groupID := pgxUUID(34)
	var executor *stopPreflightTestExecutor
	executor = &stopPreflightTestExecutor{
		servers: map[string]db.Server{
			serverID.String(): {
				ID:            serverID,
				McNetworkID:   networkID,
				ServerGroupID: groupID,
				State:         util.ServerStateAvailable,
			},
			alreadyStoppingServerID.String(): {
				ID:          alreadyStoppingServerID,
				McNetworkID: networkID,
				State:       util.ServerStateStopping,
			},
		},
		groups: map[string]db.ServerGroup{
			groupID.String(): {
				ID:          groupID,
				McNetworkID: networkID,
			},
		},
		beforeUpdates: map[string]func(){
			serverID.String(): func() {
				server := executor.servers[serverID.String()]
				server.State = util.ServerStateCleanup
				executor.servers[serverID.String()] = server
			},
		},
	}
	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(networkID.String())
	require.NoError(t, err)
	dispatcher := &recordingStopRequestDispatcher{}
	metadataStore := &recordingStopMetadataStore{}
	publisher := newRecordingStopEventPublisher(t)
	service := NewStopService(dispatcher, metadataStore, publisher.publisher)

	result, err := service.StopServers(
		t.Context(),
		scope,
		[]string{serverID.String(), alreadyStoppingServerID.String()},
	)

	require.NoError(t, err)
	assert.Empty(t, result.StoppedServerIDs)
	assert.Equal(t,
		[]string{serverID.String(), alreadyStoppingServerID.String()},
		result.AlreadyStoppedServerIDs,
	)
	assert.Equal(t, util.ServerStateCleanup, executor.servers[serverID.String()].State)
	assert.Empty(t, executor.updates)
	assert.Empty(t, dispatcher.calls)
	assert.Empty(t, metadataStore.deletedServerIDs)
	assert.Zero(t, publisher.publicationCount(t))
}

type recordingStopRequestDispatcher struct {
	calls [][]string
}

func (d *recordingStopRequestDispatcher) DispatchStopRequests(_ context.Context, _ string, serverIDs []string) {
	d.calls = append(d.calls, append([]string(nil), serverIDs...))
}

type noopStopMetadataStore struct{}

func (noopStopMetadataStore) SetServerMetadata(context.Context, string, cache.ServerMetadata) error {
	return nil
}

func (noopStopMetadataStore) GetServerMetadata(context.Context, string) (*cache.ServerMetadata, error) {
	return nil, nil
}

func (noopStopMetadataStore) DeleteServerMetadata(context.Context, string) error {
	return nil
}

func (noopStopMetadataStore) Close() error {
	return nil
}

type recordingStopMetadataStore struct {
	noopStopMetadataStore
	deletedServerIDs []string
}

func (s *recordingStopMetadataStore) DeleteServerMetadata(_ context.Context, serverID string) error {
	s.deletedServerIDs = append(s.deletedServerIDs, serverID)
	return nil
}

type recordingStopEventPublisher struct {
	publisher    *events.EventPublisher
	connection   *natsgo.Conn
	publishCount atomic.Int64
	payloadsMu   sync.Mutex
	payloads     [][]byte
}

func newRecordingStopEventPublisher(t *testing.T) *recordingStopEventPublisher {
	t.Helper()

	recorder := &recordingStopEventPublisher{}
	connection, err := natsgo.Connect(
		natsgo.DefaultURL,
		natsgo.InProcessServer(recorder),
		natsgo.NoReconnect(),
	)
	require.NoError(t, err)

	manager := nats.NewConnectionManager(connection)
	t.Cleanup(manager.Close)
	recorder.connection = connection
	recorder.publisher = events.NewEventPublisher(manager, nil, failingCommitReporter{})
	return recorder
}

func (p *recordingStopEventPublisher) InProcessConn() (net.Conn, error) {
	client, server := net.Pipe()
	go p.serve(server)
	return client, nil
}

func (p *recordingStopEventPublisher) serve(connection net.Conn) {
	defer func() {
		_ = connection.Close()
	}()

	_, _ = io.WriteString(connection, "INFO {\"server_id\":\"stop-test\",\"version\":\"1.0.0\",\"proto\":1,\"max_payload\":1048576}\r\n")
	reader := bufio.NewReader(connection)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}

		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "PING":
			_, _ = io.WriteString(connection, "PONG\r\n")
		case "PUB":
			payloadSize, parseErr := strconv.Atoi(fields[len(fields)-1])
			if parseErr != nil {
				return
			}
			payload := make([]byte, payloadSize+2)
			if _, readErr := io.ReadFull(reader, payload); readErr != nil {
				return
			}
			p.payloadsMu.Lock()
			p.payloads = append(p.payloads, append([]byte(nil), payload[:payloadSize]...))
			p.payloadsMu.Unlock()
			p.publishCount.Add(1)
		}
	}
}

func (p *recordingStopEventPublisher) publicationCount(t *testing.T) int64 {
	t.Helper()

	require.NoError(t, p.connection.Flush())
	return p.publishCount.Load()
}

func (p *recordingStopEventPublisher) publicationPayload(t *testing.T, index int) []byte {
	t.Helper()

	require.NoError(t, p.connection.Flush())
	p.payloadsMu.Lock()
	defer p.payloadsMu.Unlock()
	require.Less(t, index, len(p.payloads))
	return append([]byte(nil), p.payloads[index]...)
}

type stopPreflightTestExecutor struct {
	servers       map[string]db.Server
	groups        map[string]db.ServerGroup
	updateErrors  map[string]error
	beforeUpdates map[string]func()
	updates       []string
}

func (e *stopPreflightTestExecutor) Exec(_ context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
	if !strings.Contains(query, "UPDATE servers") {
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec: %s", query)
	}

	serverID, ok := args[0].(pgtype.UUID)
	if !ok {
		return pgconn.CommandTag{}, fmt.Errorf("update server ID has type %T", args[0])
	}
	if beforeUpdate := e.beforeUpdates[serverID.String()]; beforeUpdate != nil {
		delete(e.beforeUpdates, serverID.String())
		beforeUpdate()
	}
	if err := e.updateErrors[serverID.String()]; err != nil {
		return pgconn.CommandTag{}, err
	}
	server, ok := e.servers[serverID.String()]
	if !ok {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}

	state := util.ServerStateStopping
	if strings.Contains(query, "state NOT IN") {
		if server.State == util.ServerStateStopping ||
			server.State == util.ServerStateCleanup ||
			server.State == util.ServerStateStopped {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
	} else {
		var stateOK bool
		state, stateOK = args[2].(string)
		if !stateOK {
			return pgconn.CommandTag{}, fmt.Errorf("update state has type %T", args[2])
		}
	}
	server.State = state
	e.servers[serverID.String()] = server
	e.updates = append(e.updates, serverID.String())
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (e *stopPreflightTestExecutor) Query(_ context.Context, query string, _ ...interface{}) (pgx.Rows, error) {
	return nil, fmt.Errorf("unexpected query: %s", query)
}

func (e *stopPreflightTestExecutor) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	id, ok := args[0].(pgtype.UUID)
	if !ok {
		return stopPreflightTestRow{err: fmt.Errorf("query ID has type %T", args[0])}
	}

	switch {
	case strings.Contains(query, "FROM servers"):
		server, exists := e.servers[id.String()]
		if !exists {
			return stopPreflightTestRow{err: pgx.ErrNoRows}
		}
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServer(destinations, server)
		}}
	case strings.Contains(query, "FROM server_groups"):
		group, exists := e.groups[id.String()]
		if !exists {
			return stopPreflightTestRow{err: pgx.ErrNoRows}
		}
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServerGroup(destinations, group)
		}}
	default:
		return stopPreflightTestRow{err: fmt.Errorf("unexpected query: %s", query)}
	}
}

type stopPreflightTestRow struct {
	err  error
	scan func(...interface{})
}

func (r stopPreflightTestRow) Scan(destinations ...interface{}) error {
	if r.err != nil {
		return r.err
	}
	r.scan(destinations...)
	return nil
}

func scanStopPreflightServer(destinations []interface{}, server db.Server) {
	*destinations[0].(*pgtype.UUID) = server.ID
	*destinations[1].(*pgtype.UUID) = server.McNetworkID
	*destinations[2].(*pgtype.UUID) = server.ServerGroupID
	*destinations[3].(*pgtype.UUID) = server.PersistentServerID
	*destinations[4].(*pgtype.UUID) = server.ServerhostID
	*destinations[5].(*int32) = server.NumericalID
	*destinations[6].(*pgtype.Text) = server.Ip
	*destinations[7].(*pgtype.Int8) = server.Port
	*destinations[8].(*int64) = server.MinMemory
	*destinations[9].(*int64) = server.MaxMemory
	*destinations[10].(*int64) = server.MaxPlayers
	*destinations[11].(*[]byte) = server.Properties
	*destinations[12].(*string) = server.State
	*destinations[13].(*pgtype.Timestamptz) = server.CreatedAt
	*destinations[14].(*pgtype.Timestamptz) = server.UpdatedAt
	*destinations[15].(*pgtype.Timestamptz) = server.LastActivity
}

func scanStopPreflightServerGroup(destinations []interface{}, group db.ServerGroup) {
	*destinations[0].(*pgtype.UUID) = group.ID
	*destinations[1].(*pgtype.UUID) = group.McNetworkID
	*destinations[2].(*string) = group.Name
	*destinations[3].(*string) = group.Type
	*destinations[4].(*int32) = group.MinMemory
	*destinations[5].(*int32) = group.MaxMemory
	*destinations[6].(*int32) = group.MaxPlayers
	*destinations[7].(*[]string) = group.Tags
	*destinations[8].(*[]byte) = group.Properties
	*destinations[9].(*string) = group.DeploymentStrategy
	*destinations[10].(*[]byte) = group.DeploymentConfig
	*destinations[11].(*[]byte) = group.ScalingConfig
	*destinations[12].(*[]byte) = group.WorkflowsConfig
	*destinations[13].(*string) = group.SourceType
	*destinations[14].(*pgtype.UUID) = group.BlueprintID
	*destinations[15].(*pgtype.Text) = group.Image
	*destinations[16].(*pgtype.Timestamptz) = group.CreatedAt
	*destinations[17].(*pgtype.Timestamptz) = group.UpdatedAt
	*destinations[18].(*bool) = group.Active
	*destinations[19].(*int32) = group.Priority
}

func TestStopServerAcceptsWithTheTransition(t *testing.T) {
	t.Parallel()

	acceptFailure := errors.New("audit insert failed")
	tests := []struct {
		name string
		// concurrentState is the state another writer sets between the
		// preflight lookup and the transition.
		concurrentState string
		acceptErr       error
		wantErr         error
		wantCalls       []string
		wantState       string
		wantDispatched  bool
	}{
		{
			name:           "accepted transition",
			wantCalls:      []string{"begin", "accept", "commit", "invalidate"},
			wantState:      util.ServerStateStopping,
			wantDispatched: true,
		},
		{
			name:            "lost transition race is not accepted",
			concurrentState: util.ServerStateStopping,
			wantErr:         ErrServerAlreadyStopped,
			wantCalls:       []string{"begin", "commit", "invalidate"},
			wantState:       util.ServerStateStopping,
		},
		{
			name:            "server that changed state since preflight is accepted",
			concurrentState: util.ServerStateAvailable,
			wantCalls:       []string{"begin", "accept", "commit", "invalidate"},
			wantState:       util.ServerStateStopping,
			wantDispatched:  true,
		},
		{
			name:      "accept failure rolls the transition back",
			acceptErr: acceptFailure,
			wantErr:   acceptFailure,
			wantCalls: []string{"begin", "accept", "rollback"},
			wantState: util.ServerStateIngame,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			networkID := pgxUUID(41)
			serverID := pgxUUID(42)
			executor := &stopPreflightTestExecutor{
				servers: map[string]db.Server{
					serverID.String(): {ID: serverID, McNetworkID: networkID, State: util.ServerStateIngame},
				},
			}
			if tt.concurrentState != "" {
				executor.beforeUpdates = map[string]func(){serverID.String(): func() {
					server := executor.servers[serverID.String()]
					server.State = tt.concurrentState
					executor.servers[serverID.String()] = server
				}}
			}
			// Status cache invalidations join the call log, so the test sees
			// whether any happens inside the transaction.
			var calls []string
			statusCache := &recordingInvalidationStore{Store: cache.NewMemoryStore(time.Minute, 10), calls: &calls}
			t.Cleanup(func() { require.NoError(t, statusCache.Close()) })
			scope, err := networkscope.NewFactory(executor, statusCache).ForNetwork(networkID.String())
			require.NoError(t, err)
			dispatcher := &recordingStopRequestDispatcher{}
			metadataStore := &recordingStopMetadataStore{}
			service := NewStopService(dispatcher, metadataStore, nil)
			var accepted []db.Server
			acceptance := &StopAcceptance{
				InTransaction: func(_ context.Context, fn func(dbscope.NetworkQueries) error) error {
					calls = append(calls, "begin")
					saved := maps.Clone(executor.servers)
					if err := fn(scope.Queries()); err != nil {
						executor.servers = saved
						calls = append(calls, "rollback")
						return err
					}
					calls = append(calls, "commit")
					return nil
				},
				Accept: func(_ dbscope.NetworkQueries, server db.Server) error {
					calls = append(calls, "accept")
					accepted = append(accepted, server)
					return tt.acceptErr
				},
			}

			err = service.StopServer(t.Context(), scope, serverID.String(), acceptance)

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, calls)
			assert.Equal(t, tt.wantState, executor.servers[serverID.String()].State)
			if !tt.wantDispatched {
				assert.Empty(t, dispatcher.calls, "nothing may be dispatched")
				assert.Empty(t, metadataStore.deletedServerIDs)
				return
			}
			require.Len(t, accepted, 1)
			assert.Equal(t, serverID, accepted[0].ID)
			assert.Equal(t, [][]string{{serverID.String()}}, dispatcher.calls)
			assert.Equal(t, []string{serverID.String()}, metadataStore.deletedServerIDs)
		})
	}
}

// recordingInvalidationStore logs each cache delete as "invalidate".
type recordingInvalidationStore struct {
	cache.Store
	calls *[]string
}

func (s *recordingInvalidationStore) Delete(ctx context.Context, key string) error {
	*s.calls = append(*s.calls, "invalidate")
	return s.Store.Delete(ctx, key)
}

func TestStopServerWithoutAcceptanceRunsNoTransaction(t *testing.T) {
	t.Parallel()

	networkID := pgxUUID(51)
	serverID := pgxUUID(52)
	executor := &stopPreflightTestExecutor{
		servers: map[string]db.Server{
			serverID.String(): {ID: serverID, McNetworkID: networkID, State: util.ServerStateAvailable},
		},
	}
	scope, err := networkscope.NewFactory(executor, nil).ForNetwork(networkID.String())
	require.NoError(t, err)
	dispatcher := &recordingStopRequestDispatcher{}

	var acceptance *StopAcceptance
	err = NewStopService(dispatcher, noopStopMetadataStore{}, nil).StopServer(t.Context(), scope, serverID.String(), acceptance)

	require.NoError(t, err)
	assert.Equal(t, util.ServerStateStopping, executor.servers[serverID.String()].State)
	assert.Equal(t, [][]string{{serverID.String()}}, dispatcher.calls)
}
