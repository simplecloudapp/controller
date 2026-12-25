package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	adventurepb "buf.build/gen/go/simplecloud/adventure/protocolbuffers/go"
	controllerpb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	playerpb "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	natspkg "controller-v2/internal/nats"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type synchronizedEventLogBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedEventLogBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedEventLogBuffer) Reset() {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.buffer.Reset()
}

func (b *synchronizedEventLogBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

var eventContractLogs synchronizedEventLogBuffer

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("debug", &eventContractLogs)
	os.Exit(m.Run())
}

func TestPublishEventPublishesEncodedMessageOnce(t *testing.T) {
	recorder := newRecordingEventNATS(t)
	event := &controllerpb.BlueprintCreatedEvent{
		NetworkId:   "network-direct",
		BlueprintId: "blueprint-direct",
		Timestamp:   123,
		Config: &controllerpb.BlueprintConfig{
			BlueprintId: "blueprint-direct",
			Name:        "Direct blueprint",
		},
	}
	wantPayload, err := proto.Marshal(event)
	require.NoError(t, err)
	eventContractLogs.Reset()

	err = PublishEvent(
		recorder.manager,
		"network-direct",
		"blueprint",
		"created",
		event,
	)

	require.NoError(t, err)
	publications := recorder.publicationsAfterFlush(t)
	require.Len(t, publications, 1)
	assert.Equal(t, "network-direct.event.blueprint.created", publications[0].subject)
	assert.Equal(t, wantPayload, publications[0].payload)
	assertEventPublishLog(t, map[string]any{
		"network_id": "network-direct",
		"subject":    "network-direct.event.blueprint.created",
		"resource":   "blueprint",
		"action":     "created",
		"operation":  "publish_event",
		"outcome":    "success",
	})
}

func TestEventPublisherRepresentativeSubjectsAndPayloads(t *testing.T) {
	const networkID = "network-contract"

	blueprintConfig := &controllerpb.BlueprintConfig{
		BlueprintId: "blueprint-config",
		Name:        "Deleted blueprint",
	}
	playerConfig := &playerpb.PlayerConfig{
		UniqueId:            "player-unique-id",
		Name:                "Contract player",
		SessionId:           "session-id",
		Properties:          map[string]string{"rank": "builder"},
		ConnectedProxyName:  "proxy-1",
		ConnectedServerName: "lobby-1",
		DisplayName:         "Contract Player",
	}
	kickReason := &adventurepb.AdventureComponent{Json: `{"text":"Kicked"}`}
	oldProfile := &playerpb.PlayerProfile{
		Id:        "profile-old",
		PlayerId:  "player-id",
		Name:      "OldName",
		Texture:   "old-skin",
		CreatedAt: 1000,
		UpdatedAt: 1000,
	}
	newProfile := &playerpb.PlayerProfile{
		Id:        "profile-new",
		PlayerId:  "player-id",
		Name:      "NewName",
		Texture:   "new-skin",
		CreatedAt: 2000,
		UpdatedAt: 2000,
	}
	clientSettings := &playerpb.PlayerClientSettings{
		Id:                   "settings-id",
		SessionId:            "session-id",
		ChatMode:             playerpb.ChatMode_CHAT_MODE_ENABLED,
		Locale:               "en_US",
		MainHand:             playerpb.MainHand_MAIN_HAND_RIGHT,
		ViewDistance:         12,
		ChatColors:           true,
		ClientListingAllowed: true,
		SkinParts:            []string{"CAPE"},
	}
	serverID := pgtype.UUID{Bytes: uuid.MustParse("10000000-0000-0000-0000-000000000001"), Valid: true}
	serverGroupID := pgtype.UUID{Bytes: uuid.MustParse("20000000-0000-0000-0000-000000000001"), Valid: true}
	serverhostID := pgtype.UUID{Bytes: uuid.MustParse("30000000-0000-0000-0000-000000000001"), Valid: true}
	server := &db.Server{
		ID:            serverID,
		ServerGroupID: serverGroupID,
		ServerhostID:  serverhostID,
		NumericalID:   17,
		Ip:            pgtype.Text{String: "192.0.2.10", Valid: true},
		Port:          pgtype.Int8{Int64: 25565, Valid: true},
		MaxPlayers:    42,
	}
	baseConfig := &controllerpb.BaseServerConfig{
		Name:       "contract-server",
		MaxPlayers: 42,
		Active:     true,
	}
	groupConfig := &controllerpb.ServerGroupConfig{BaseConfig: baseConfig}

	tests := []struct {
		name        string
		wantSubject string
		publish     func(*EventPublisher)
		decode      func(*testing.T, []byte) proto.Message
		want        func(int64) proto.Message
	}{
		{
			name:        "controller resource deletion",
			wantSubject: networkID + ".event.blueprint.deleted",
			publish: func(publisher *EventPublisher) {
				publisher.BlueprintDeleted(
					networkID,
					"blueprint-id",
					"Deleted blueprint",
					blueprintConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &controllerpb.BlueprintDeletedEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &controllerpb.BlueprintDeletedEvent{
					NetworkId:   networkID,
					BlueprintId: "blueprint-id",
					Name:        "Deleted blueprint",
					Timestamp:   timestamp,
					Config:      blueprintConfig,
				}
			},
		},
		{
			name:        "player server switch names",
			wantSubject: networkID + ".event.player.server-switch",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerServerSwitch(
					networkID,
					"player-id",
					"server-before",
					"server-after",
					playerConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerServerSwitchEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerServerSwitchEvent{
					NetworkId:          networkID,
					PlayerId:           "player-id",
					PreviousServerName: "server-before",
					NewServerName:      "server-after",
					Timestamp:          timestamp,
					Config:             playerConfig,
				}
			},
		},
		{
			name:        "player login",
			wantSubject: networkID + ".event.player.login",
			publish: func(publisher *EventPublisher) {
				isNewPlayer := true
				nameChanged := false
				publisher.PlayerLogin(
					networkID,
					"player-id",
					isNewPlayer,
					nameChanged,
					playerConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerLoginEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerLoginEvent{
					NetworkId:   networkID,
					PlayerId:    "player-id",
					ProxyName:   "proxy-1",
					Timestamp:   timestamp,
					Config:      playerConfig,
					SessionId:   "session-id",
					IsNewPlayer: true,
					NameChanged: false,
				}
			},
		},
		{
			name:        "player disconnect",
			wantSubject: networkID + ".event.player.disconnect",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerDisconnect(
					networkID,
					"player-id",
					"proxy-1",
					"lobby-1",
					90,
					playerConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerDisconnectEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerDisconnectEvent{
					NetworkId:              networkID,
					PlayerId:               "player-id",
					ProxyName:              "proxy-1",
					ServerName:             "lobby-1",
					Timestamp:              timestamp,
					Config:                 playerConfig,
					SessionDurationSeconds: 90,
				}
			},
		},
		{
			name:        "player kick",
			wantSubject: networkID + ".event.player.kick",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerKick(
					networkID,
					"player-id",
					kickReason,
					playerConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerKickEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerKickEvent{
					NetworkId:  networkID,
					PlayerId:   "player-id",
					ServerName: "lobby-1",
					KickReason: kickReason,
					Timestamp:  timestamp,
					Config:     playerConfig,
				}
			},
		},
		{
			name:        "player profile changed",
			wantSubject: networkID + ".event.player.profile-changed",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerProfileChanged(
					networkID,
					"player-id",
					oldProfile,
					newProfile,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerProfileChangedEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerProfileChangedEvent{
					NetworkId:  networkID,
					PlayerId:   "player-id",
					Timestamp:  timestamp,
					OldProfile: oldProfile,
					NewProfile: newProfile,
				}
			},
		},
		{
			name:        "player properties updated",
			wantSubject: networkID + ".event.player.properties-updated",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerPropertiesUpdated(
					networkID,
					"player-id",
					map[string]string{"rank": "member"},
					map[string]string{"rank": "builder"},
					playerConfig,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerPropertiesUpdatedEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerPropertiesUpdatedEvent{
					NetworkId:     networkID,
					PlayerId:      "player-id",
					Timestamp:     timestamp,
					Properties:    map[string]string{"rank": "builder"},
					OldProperties: map[string]string{"rank": "member"},
					Config:        playerConfig,
				}
			},
		},
		{
			name:        "player client settings updated",
			wantSubject: networkID + ".event.player.client-settings-updated",
			publish: func(publisher *EventPublisher) {
				publisher.PlayerClientSettingsUpdated(
					networkID,
					"player-id",
					clientSettings,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &playerpb.PlayerClientSettingsUpdatedEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &playerpb.PlayerClientSettingsUpdatedEvent{
					NetworkId: networkID,
					PlayerId:  "player-id",
					SessionId: "session-id",
					Timestamp: timestamp,
					Settings:  clientSettings,
				}
			},
		},
		{
			name:        "server state transition",
			wantSubject: networkID + ".event.server.state-changed",
			publish: func(publisher *EventPublisher) {
				publisher.ServerStateChanged(
					networkID,
					server,
					baseConfig,
					groupConfig,
					nil,
					controllerpb.ServerState_SERVER_STATE_AVAILABLE,
					controllerpb.ServerState_SERVER_STATE_STOPPING,
				)
			},
			decode: func(t *testing.T, payload []byte) proto.Message {
				t.Helper()
				event := &controllerpb.ServerStateChangedEvent{}
				require.NoError(t, proto.Unmarshal(payload, event))
				return event
			},
			want: func(timestamp int64) proto.Message {
				return &controllerpb.ServerStateChangedEvent{
					NetworkId:     networkID,
					ServerId:      serverID.String(),
					ServerGroupId: serverGroupID.String(),
					Timestamp:     timestamp,
					OldState:      controllerpb.ServerState_SERVER_STATE_AVAILABLE,
					NewState:      controllerpb.ServerState_SERVER_STATE_STOPPING,
					Config:        baseConfig,
					RuntimeInfo: &controllerpb.ServerRuntimeInfo{
						ServerId:     serverID.String(),
						NumericalId:  17,
						Ip:           "192.0.2.10",
						Port:         25565,
						ServerhostId: serverhostID.String(),
						State:        controllerpb.ServerState_SERVER_STATE_STOPPING,
						PlayerCount:  0,
						MaxPlayers:   42,
					},
					GroupConfig: groupConfig,
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := newRecordingEventNATS(t)
			publisher := NewEventPublisher(recorder.manager, nil, newFailingCommitReporter())

			test.publish(publisher)

			publications := recorder.publicationsAfterFlush(t)
			require.Len(t, publications, 1)
			assert.Equal(t, test.wantSubject, publications[0].subject)
			got := test.decode(t, publications[0].payload)
			timestamp := eventTimestamp(t, got)
			assert.True(t, proto.Equal(test.want(timestamp), got), "payload mismatch:\nwant: %s\ngot:  %s", test.want(timestamp), got)
		})
	}
}

func eventTimestamp(t *testing.T, message proto.Message) int64 {
	t.Helper()

	var timestamp int64
	switch event := message.(type) {
	case *controllerpb.BlueprintDeletedEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().Unix(), timestamp, 1)
	case *controllerpb.ServerStateChangedEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().Unix(), timestamp, 1)
	case *playerpb.PlayerServerSwitchEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerLoginEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerDisconnectEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerKickEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerProfileChangedEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerPropertiesUpdatedEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	case *playerpb.PlayerClientSettingsUpdatedEvent:
		timestamp = event.GetTimestamp()
		assert.InDelta(t, time.Now().UnixMilli(), timestamp, 1000)
	default:
		t.Fatalf("unsupported event type %T", message)
	}
	return timestamp
}

func assertEventPublishLog(t *testing.T, want map[string]any) {
	t.Helper()

	var matching []map[string]any
	for _, line := range strings.Split(eventContractLogs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		entry := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry["msg"] == "event_publish" {
			matching = append(matching, entry)
		}
	}
	require.Len(t, matching, 1, "event_publish logs: %s", eventContractLogs.String())
	for key, value := range want {
		assert.Equal(t, value, matching[0][key], "log field %q", key)
	}
	if want["error_type"] != nil {
		assert.NotEmpty(t, matching[0]["error_message"])
	}
}

type recordedEventPublication struct {
	subject string
	header  string
	payload []byte
}

type recordingEventNATS struct {
	manager      *natspkg.ConnectionManager
	connection   *natsgo.Conn
	mutex        sync.Mutex
	publications []recordedEventPublication
	serverWG     sync.WaitGroup
}

func newRecordingEventNATS(t *testing.T) *recordingEventNATS {
	t.Helper()

	recorder := &recordingEventNATS{}
	connection, err := natsgo.Connect(
		natsgo.DefaultURL,
		natsgo.InProcessServer(recorder),
		natsgo.NoReconnect(),
	)
	require.NoError(t, err)
	recorder.connection = connection
	recorder.manager = natspkg.NewConnectionManager(connection)
	t.Cleanup(func() {
		recorder.manager.Close()
		recorder.serverWG.Wait()
	})
	return recorder
}

func (r *recordingEventNATS) InProcessConn() (net.Conn, error) {
	client, server := net.Pipe()
	r.serverWG.Add(1)
	go func() {
		defer r.serverWG.Done()
		r.serve(server)
	}()
	return client, nil
}

func (r *recordingEventNATS) serve(connection net.Conn) {
	defer func() {
		_ = connection.Close()
	}()

	_, _ = io.WriteString(
		connection,
		"INFO {\"server_id\":\"event-contract\",\"version\":\"1.0.0\",\"proto\":1,\"headers\":true,\"max_payload\":1048576}\r\n",
	)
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
			if parseErr != nil || len(fields) < 3 {
				return
			}
			payloadWithTerminator := make([]byte, payloadSize+2)
			if _, readErr := io.ReadFull(reader, payloadWithTerminator); readErr != nil {
				return
			}
			r.mutex.Lock()
			r.publications = append(r.publications, recordedEventPublication{
				subject: fields[1],
				payload: append([]byte(nil), payloadWithTerminator[:payloadSize]...),
			})
			r.mutex.Unlock()
		case "HPUB":
			if len(fields) < 4 {
				return
			}
			headerSize, headerErr := strconv.Atoi(fields[len(fields)-2])
			totalSize, totalErr := strconv.Atoi(fields[len(fields)-1])
			if headerErr != nil || totalErr != nil {
				return
			}
			messageWithTerminator := make([]byte, totalSize+2)
			if _, readErr := io.ReadFull(reader, messageWithTerminator); readErr != nil {
				return
			}
			r.mutex.Lock()
			r.publications = append(r.publications, recordedEventPublication{
				subject: fields[1],
				header:  string(messageWithTerminator[:headerSize]),
				payload: append([]byte(nil), messageWithTerminator[headerSize:totalSize]...),
			})
			r.mutex.Unlock()
		}
	}
}

func (r *recordingEventNATS) publicationsAfterFlush(t *testing.T) []recordedEventPublication {
	t.Helper()

	require.NoError(t, r.connection.Flush())
	return r.publicationsSnapshot()
}

func (r *recordingEventNATS) publicationsSnapshot() []recordedEventPublication {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	publications := make([]recordedEventPublication, len(r.publications))
	for index, publication := range r.publications {
		publications[index] = recordedEventPublication{
			subject: publication.subject,
			header:  publication.header,
			payload: append([]byte(nil), publication.payload...),
		}
	}
	return publications
}
