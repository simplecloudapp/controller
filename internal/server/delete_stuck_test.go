package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestDeleteStuckServersDeletesAndAnnouncesTheServerAsItWasRead(t *testing.T) {
	f := newStuckServerFixture(t, `{}`)

	deletedCount, err := f.deleter.DeleteStuckServers(t.Context(), f.scope, f.stuck())

	require.NoError(t, err)
	assert.Equal(t, 1, deletedCount)
	assert.Empty(t, f.executor.servers)
	assert.Equal(t, []string{f.server.ID.String()}, f.metadata.deletedServerIDs)
	assert.Equal(t, int64(1), f.publisher.publicationCount(t))
}

func TestDeleteStuckServersKeepsAServerThatChangedSinceItWasRead(t *testing.T) {
	f := newStuckServerFixture(t, `{}`)
	changed := f.server
	changed.State = util.ServerStateAvailable
	f.executor.servers[f.server.ID.String()] = changed

	deletedCount, err := f.deleter.DeleteStuckServers(t.Context(), f.scope, f.stuck())

	require.NoError(t, err)
	assert.Zero(t, deletedCount)
	assert.Equal(t, changed, f.executor.servers[f.server.ID.String()])
	assert.Zero(t, f.publisher.publicationCount(t))
}

func TestDeleteStuckServersDeletesAServerWhoseConfigCantBeRead(t *testing.T) {
	_ = logger.Get()
	f := newStuckServerFixture(t, `{`)

	deletedCount, err := f.deleter.DeleteStuckServers(t.Context(), f.scope, f.stuck())

	require.NoError(t, err)
	assert.Equal(t, 1, deletedCount)
	assert.Empty(t, f.executor.servers)
	assert.Zero(t, f.publisher.publicationCount(t))
}

func TestDeleteStuckServersAnnouncesAPersistentServerWithItsConfig(t *testing.T) {
	f := newStuckServerFixture(t, `{}`)
	persistentServer := db.PersistentServer{
		ID:          pgxUUID(84),
		McNetworkID: f.server.McNetworkID,
		Name:        "survival",
		Properties:  []byte(`{}`),
	}
	f.executor.persistentServers = map[string]db.PersistentServer{persistentServer.ID.String(): persistentServer}
	f.server.ServerGroupID = pgtype.UUID{}
	f.server.PersistentServerID = persistentServer.ID
	f.executor.servers[f.server.ID.String()] = f.server

	deletedCount, err := f.deleter.DeleteStuckServers(t.Context(), f.scope, f.stuck())

	require.NoError(t, err)
	assert.Equal(t, 1, deletedCount)
	require.Equal(t, int64(1), f.publisher.publicationCount(t))
	var published pb.ServerDeletedEvent
	require.NoError(t, proto.Unmarshal(f.publisher.publicationPayload(t, 0), &published))
	assert.Equal(t, persistentServer.ID.String(), published.GetPersistentServerId())
	assert.Equal(t, "survival", published.GetPersistentServerConfig().GetBaseConfig().GetName())
}

type stuckServerFixture struct {
	deleter   *Deleter
	scope     networkscope.NetworkScope
	server    db.Server
	executor  *stuckServerTestExecutor
	metadata  *recordingStopMetadataStore
	publisher *recordingStopEventPublisher
}

func newStuckServerFixture(t *testing.T, workflowsConfig string) stuckServerFixture {
	t.Helper()
	networkID, groupID := pgxUUID(81), pgxUUID(82)
	server := db.Server{
		ID:            pgxUUID(83),
		McNetworkID:   networkID,
		ServerGroupID: groupID,
		State:         util.ServerStatePreparing,
		UpdatedAt:     pgtype.Timestamptz{Time: time.Date(2026, time.November, 9, 10, 0, 0, 0, time.UTC), Valid: true},
	}
	executor := &stuckServerTestExecutor{
		servers: map[string]db.Server{server.ID.String(): server},
		groups: map[string]db.ServerGroup{groupID.String(): {
			ID:               groupID,
			McNetworkID:      networkID,
			Name:             "lobby",
			Properties:       []byte(`{}`),
			DeploymentConfig: []byte(`{}`),
			ScalingConfig:    []byte(`{}`),
			WorkflowsConfig:  []byte(workflowsConfig),
		}},
	}
	statusCache := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() { require.NoError(t, statusCache.Close()) })
	scope, err := networkscope.NewFactory(executor, statusCache).ForNetwork(networkID.String())
	require.NoError(t, err)
	metadata := &recordingStopMetadataStore{}
	publisher := newRecordingStopEventPublisher(t)
	deleter := NewDeleter(nil, nil, metadata, WithEventPublisher(publisher.publisher), WithGracePeriod(-time.Second))
	deleter.OnNATSConnected()
	return stuckServerFixture{
		deleter:   deleter,
		scope:     scope,
		server:    server,
		executor:  executor,
		metadata:  metadata,
		publisher: publisher,
	}
}

func (f stuckServerFixture) stuck() []util.ServerWithMetrics {
	server := f.server
	return []util.ServerWithMetrics{{Server: &server}}
}

type stuckServerTestExecutor struct {
	servers           map[string]db.Server
	groups            map[string]db.ServerGroup
	persistentServers map[string]db.PersistentServer
}

func (e *stuckServerTestExecutor) Exec(_ context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
	if !strings.Contains(query, "DELETE FROM servers") {
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec: %s", query)
	}
	id, networkID := args[0].(pgtype.UUID), args[1].(pgtype.UUID)
	state, updatedAt := args[2].(string), args[3].(pgtype.Timestamptz)
	server, exists := e.servers[id.String()]
	if !exists || server.McNetworkID != networkID || server.State != state || !server.UpdatedAt.Time.Equal(updatedAt.Time) {
		return pgconn.NewCommandTag("DELETE 0"), nil
	}
	delete(e.servers, id.String())
	return pgconn.NewCommandTag("DELETE 1"), nil
}

func (e *stuckServerTestExecutor) Query(_ context.Context, query string, _ ...interface{}) (pgx.Rows, error) {
	return nil, fmt.Errorf("config enrichment unavailable: %s", query)
}

func (e *stuckServerTestExecutor) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	id := args[0].(pgtype.UUID)
	if group, exists := e.groups[id.String()]; exists && strings.Contains(query, "FROM server_groups") {
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServerGroup(destinations, group)
		}}
	}
	if persistentServer, exists := e.persistentServers[id.String()]; exists && strings.Contains(query, "FROM persistent_servers") {
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanManualWorkflowPersistentServer(destinations, persistentServer)
		}}
	}
	return stopPreflightTestRow{err: pgx.ErrNoRows}
}
