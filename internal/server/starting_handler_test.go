package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestStartingHandlerConfigFailureLeavesStateAndCachesUnchanged(t *testing.T) {
	_ = logger.Get()

	networkID := pgxUUID(41)
	serverID := pgxUUID(42)
	groupID := pgxUUID(43)
	executor := &startingHandlerTestExecutor{
		servers: map[string]db.Server{
			serverID.String(): {
				ID:            serverID,
				McNetworkID:   networkID,
				ServerGroupID: groupID,
				State:         util.ServerStatePreparing,
			},
		},
		groups: map[string]db.ServerGroup{
			groupID.String(): {
				ID:              groupID,
				McNetworkID:     networkID,
				WorkflowsConfig: []byte(`{`),
			},
		},
	}
	statusCache := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		require.NoError(t, statusCache.Close())
	})
	statusCacheKey := dbscope.ServerStatusSnapshotCacheKey(networkID, serverID)
	require.NoError(t, statusCache.Set(t.Context(), statusCacheKey, "cached", time.Minute))

	metadataStore := &recordingStopMetadataStore{}
	publisher := newRecordingStopEventPublisher(t)
	handler := NewStartingHandler(
		networkscope.NewFactory(executor, statusCache),
		publisher.publisher,
		metadataStore,
	)

	err := handler.Handle(t.Context(), &pb.InternalServerStartingEvent{
		ServerId: serverID.String(),
		Ip:       "192.0.2.1",
		Port:     25565,
	}, networkID.String())

	require.ErrorContains(t, err, "decode server group workflows config")
	assert.Equal(t, util.ServerStatePreparing, executor.servers[serverID.String()].State)
	assert.Empty(t, executor.updates)
	assert.True(t, statusCache.Exists(t.Context(), statusCacheKey))
	assert.Empty(t, metadataStore.deletedServerIDs)
	assert.Zero(t, publisher.publicationCount(t))
}

func TestStartingHandlerSkipsStaleStatesBeforeConfigPreflight(t *testing.T) {
	_ = logger.Get()

	for index, state := range []string{
		util.ServerStateAvailable,
		util.ServerStateStopping,
		util.ServerStateCleanup,
		util.ServerStateStopped,
	} {
		t.Run(state, func(t *testing.T) {
			networkID := pgxUUID(byte(71 + index))
			serverID := pgxUUID(byte(81 + index))
			groupID := pgxUUID(byte(91 + index))
			initialServer := db.Server{
				ID:            serverID,
				McNetworkID:   networkID,
				ServerGroupID: groupID,
				State:         state,
				Ip:            pgtype.Text{String: "198.51.100.1", Valid: true},
				Port:          pgtype.Int8{Int64: 25560, Valid: true},
			}
			executor := &startingHandlerTestExecutor{
				servers: map[string]db.Server{serverID.String(): initialServer},
				groups: map[string]db.ServerGroup{
					groupID.String(): {
						ID:              groupID,
						McNetworkID:     networkID,
						WorkflowsConfig: []byte(`{`),
					},
				},
			}
			statusCache := cache.NewMemoryStore(time.Minute, 10)
			t.Cleanup(func() {
				require.NoError(t, statusCache.Close())
			})
			statusCacheKey := dbscope.ServerStatusSnapshotCacheKey(networkID, serverID)
			require.NoError(t, statusCache.Set(t.Context(), statusCacheKey, "cached", time.Minute))

			metadataStore := &recordingStopMetadataStore{}
			publisher := newRecordingStopEventPublisher(t)
			handler := NewStartingHandler(
				networkscope.NewFactory(executor, statusCache),
				publisher.publisher,
				metadataStore,
			)

			err := handler.Handle(t.Context(), &pb.InternalServerStartingEvent{
				ServerId: serverID.String(),
				Ip:       "192.0.2.10",
				Port:     25570,
			}, networkID.String())

			require.NoError(t, err)
			assert.Equal(t, initialServer, executor.servers[serverID.String()])
			assert.Empty(t, executor.updates)
			assert.Zero(t, executor.groupQueries)
			assert.True(t, statusCache.Exists(t.Context(), statusCacheKey))
			assert.Empty(t, metadataStore.deletedServerIDs)
			assert.Zero(t, publisher.publicationCount(t))
		})
	}
}

func TestStartingHandlerDoesNotOverwriteConcurrentTerminalState(t *testing.T) {
	_ = logger.Get()

	networkID := pgxUUID(51)
	serverID := pgxUUID(52)
	groupID := pgxUUID(53)
	var executor *startingHandlerTestExecutor
	executor = &startingHandlerTestExecutor{
		servers: map[string]db.Server{
			serverID.String(): {
				ID:            serverID,
				McNetworkID:   networkID,
				ServerGroupID: groupID,
				State:         util.ServerStatePreparing,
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
	statusCache := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		require.NoError(t, statusCache.Close())
	})
	statusCacheKey := dbscope.ServerStatusSnapshotCacheKey(networkID, serverID)
	require.NoError(t, statusCache.Set(t.Context(), statusCacheKey, "cached", time.Minute))

	metadataStore := &recordingStopMetadataStore{}
	publisher := newRecordingStopEventPublisher(t)
	handler := NewStartingHandler(
		networkscope.NewFactory(executor, statusCache),
		publisher.publisher,
		metadataStore,
	)

	err := handler.Handle(t.Context(), &pb.InternalServerStartingEvent{
		ServerId: serverID.String(),
		Ip:       "192.0.2.2",
		Port:     25566,
	}, networkID.String())

	require.NoError(t, err)
	server := executor.servers[serverID.String()]
	assert.Equal(t, util.ServerStateCleanup, server.State)
	assert.False(t, server.Ip.Valid)
	assert.False(t, server.Port.Valid)
	assert.Empty(t, executor.updates)
	assert.True(t, statusCache.Exists(t.Context(), statusCacheKey))
	assert.Empty(t, metadataStore.deletedServerIDs)
	assert.Zero(t, publisher.publicationCount(t))
}

func TestStartingHandlerPreservesAcceptedSourceAndDuplicateSemantics(t *testing.T) {
	_ = logger.Get()

	for _, sourceState := range []string{
		util.ServerStateQueued,
		util.ServerStatePreparing,
		util.ServerStateStarting,
	} {
		t.Run(sourceState, func(t *testing.T) {
			networkID := pgxUUID(61)
			serverID := pgxUUID(sourceState[0])
			groupID := pgxUUID(sourceState[1])
			hostID := pgxUUID(62)
			initialIP := pgtype.Text{}
			initialPort := pgtype.Int8{}
			if sourceState == util.ServerStateStarting {
				initialIP = pgtype.Text{String: "198.51.100.3", Valid: true}
				initialPort = pgtype.Int8{Int64: 25560, Valid: true}
			}
			executor := &startingHandlerTestExecutor{
				servers: map[string]db.Server{
					serverID.String(): {
						ID:            serverID,
						McNetworkID:   networkID,
						ServerGroupID: groupID,
						ServerhostID:  hostID,
						NumericalID:   73,
						Ip:            initialIP,
						Port:          initialPort,
						MinMemory:     256,
						MaxMemory:     512,
						MaxPlayers:    42,
						Properties:    []byte(`{"motd":"updated snapshot"}`),
						State:         sourceState,
					},
				},
				groups: map[string]db.ServerGroup{
					groupID.String(): {
						ID:          groupID,
						McNetworkID: networkID,
					},
				},
			}
			metadataStore := &recordingStopMetadataStore{}
			publisher := newRecordingStopEventPublisher(t)
			handler := NewStartingHandler(
				networkscope.NewFactory(executor, nil),
				publisher.publisher,
				metadataStore,
			)

			err := handler.Handle(t.Context(), &pb.InternalServerStartingEvent{
				ServerId: serverID.String(),
				Ip:       "192.0.2.3",
				Port:     25567,
			}, networkID.String())

			require.NoError(t, err)
			server := executor.servers[serverID.String()]
			assert.Equal(t, util.ServerStateStarting, server.State)
			assert.Equal(t, pgtype.Text{String: "192.0.2.3", Valid: true}, server.Ip)
			assert.Equal(t, pgtype.Int8{Int64: 25567, Valid: true}, server.Port)
			assert.Equal(t, hostID, server.ServerhostID)
			assert.Equal(t, []string{serverID.String()}, executor.updates)
			assert.Equal(t, []string{serverID.String()}, metadataStore.deletedServerIDs)
			assert.Equal(t, int64(1), publisher.publicationCount(t))

			var published pb.ServerStateChangedEvent
			require.NoError(t, proto.Unmarshal(publisher.publicationPayload(t, 0), &published))
			assert.Equal(t, ConvertStateStringToProto(sourceState), published.OldState)
			assert.Equal(t, pb.ServerState_SERVER_STATE_STARTING, published.NewState)
			require.NotNil(t, published.RuntimeInfo)
			assert.Equal(t, pb.ServerState_SERVER_STATE_STARTING, published.RuntimeInfo.State)
			assert.Equal(t, "192.0.2.3", published.RuntimeInfo.Ip)
			assert.Equal(t, int32(25567), published.RuntimeInfo.Port)
			assert.Equal(t, serverID.String(), published.RuntimeInfo.ServerId)
			assert.Equal(t, hostID.String(), published.RuntimeInfo.ServerhostId)
			assert.Equal(t, int32(73), published.RuntimeInfo.NumericalId)
			assert.Equal(t, int32(42), published.RuntimeInfo.MaxPlayers)
			require.NotNil(t, published.Config)
			assert.Equal(t, int32(256), published.Config.MinMemory)
			assert.Equal(t, int32(512), published.Config.MaxMemory)
			assert.Equal(t, int32(42), published.Config.MaxPlayers)
			assert.Equal(t, "updated snapshot", published.Config.Properties["motd"])
		})
	}
}

type startingHandlerTestExecutor struct {
	servers       map[string]db.Server
	groups        map[string]db.ServerGroup
	beforeUpdates map[string]func()
	updates       []string
	groupQueries  int
}

func (e *startingHandlerTestExecutor) Exec(_ context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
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
	server, ok := e.servers[serverID.String()]
	if !ok {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	if strings.Contains(query, "state IN ('QUEUED', 'PREPARING', 'STARTING')") &&
		server.State != util.ServerStateQueued &&
		server.State != util.ServerStatePreparing &&
		server.State != util.ServerStateStarting {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}

	ip, ok := args[2].(pgtype.Text)
	if !ok {
		return pgconn.CommandTag{}, fmt.Errorf("update IP has type %T", args[2])
	}
	port, ok := args[3].(pgtype.Int8)
	if !ok {
		return pgconn.CommandTag{}, fmt.Errorf("update port has type %T", args[3])
	}
	server.State = util.ServerStateStarting
	server.Ip = ip
	server.Port = port
	e.servers[serverID.String()] = server
	e.updates = append(e.updates, serverID.String())
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (e *startingHandlerTestExecutor) Query(_ context.Context, query string, _ ...interface{}) (pgx.Rows, error) {
	return nil, fmt.Errorf("config enrichment unavailable: %s", query)
}

func (e *startingHandlerTestExecutor) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	id, ok := args[0].(pgtype.UUID)
	if !ok {
		return stopPreflightTestRow{err: fmt.Errorf("query ID has type %T", args[0])}
	}

	switch {
	case strings.Contains(query, "UPDATE servers"):
		if beforeUpdate := e.beforeUpdates[id.String()]; beforeUpdate != nil {
			delete(e.beforeUpdates, id.String())
			beforeUpdate()
		}
		server, exists := e.servers[id.String()]
		if !exists ||
			server.State != util.ServerStateQueued &&
				server.State != util.ServerStatePreparing &&
				server.State != util.ServerStateStarting {
			return stopPreflightTestRow{err: pgx.ErrNoRows}
		}
		ip, ipOK := args[2].(pgtype.Text)
		if !ipOK {
			return stopPreflightTestRow{err: fmt.Errorf("update IP has type %T", args[2])}
		}
		port, portOK := args[3].(pgtype.Int8)
		if !portOK {
			return stopPreflightTestRow{err: fmt.Errorf("update port has type %T", args[3])}
		}
		server.State = util.ServerStateStarting
		server.Ip = ip
		server.Port = port
		e.servers[id.String()] = server
		e.updates = append(e.updates, id.String())
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServer(destinations, server)
		}}
	case strings.Contains(query, "FROM servers"):
		server, exists := e.servers[id.String()]
		if !exists {
			return stopPreflightTestRow{err: pgx.ErrNoRows}
		}
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServer(destinations, server)
		}}
	case strings.Contains(query, "FROM server_groups"):
		e.groupQueries++
		group, exists := e.groups[id.String()]
		if !exists {
			return stopPreflightTestRow{err: pgx.ErrNoRows}
		}
		return stopPreflightTestRow{scan: func(destinations ...interface{}) {
			scanStopPreflightServerGroup(destinations, group)
		}}
	default:
		return stopPreflightTestRow{err: errors.New("unexpected query row")}
	}
}
