package events

import (
	"testing"

	controllerpb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	playerpb "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"controller-v2/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/proto"
)

func TestPublishEventLogsContext(t *testing.T) {
	tests := []struct {
		name, resource, action string
		event                  proto.Message
		want                   map[string]any
	}{
		{"state transition", "server", "state-changed", &controllerpb.ServerStateChangedEvent{
			ServerId: "server-1", ServerGroupId: "group-1",
			OldState:    controllerpb.ServerState_SERVER_STATE_AVAILABLE,
			NewState:    controllerpb.ServerState_SERVER_STATE_STOPPING,
			RuntimeInfo: &controllerpb.ServerRuntimeInfo{ServerhostId: "host-1", NumericalId: 7},
		}, map[string]any{
			"server_id": "server-1", "server_group_id": "group-1", "serverhost_id": "host-1", "numerical_id": float64(7),
			"state_transition": map[string]any{"from": "AVAILABLE", "to": "STOPPING"},
		}},
		{"player login", "player", "login", &playerpb.PlayerLoginEvent{
			PlayerId: "player-1", ProxyName: "proxy-1",
			Config: &playerpb.PlayerConfig{Name: "Alex", SessionId: "private-session"},
		}, map[string]any{"player_id": "player-1", "player_name": "Alex", "proxy_name": "proxy-1", "proxy_server_id": nil}},
		{"player disconnect", "player", "disconnect", &playerpb.PlayerDisconnectEvent{
			PlayerId: "player-1", ProxyName: "proxy-1", ServerName: "lobby-1",
			Config: &playerpb.PlayerConfig{Name: "Alex", SessionId: "private-session"},
		}, map[string]any{"player_id": "player-1", "player_name": "Alex", "proxy_name": "proxy-1", "server_name": "lobby-1", "proxy_server_id": nil, "server_id": nil}},
		{"player kick", "player", "kick", &playerpb.PlayerKickEvent{
			PlayerId: "player-1", ServerName: "lobby-1",
			Config: &playerpb.PlayerConfig{Name: "Alex", SessionId: "private-session"},
		}, map[string]any{"player_id": "player-1", "player_name": "Alex", "server_name": "lobby-1", "server_id": nil}},
		{"player switch", "player", "server-switch", &playerpb.PlayerServerSwitchEvent{
			PlayerId: "player-1", PreviousServerName: "lobby-1", NewServerName: "game-2",
			Config: &playerpb.PlayerConfig{Name: "Alex", SessionId: "private-session"},
		}, map[string]any{"player_id": "player-1", "player_name": "Alex", "previous_server_name": "lobby-1", "new_server_name": "game-2", "server_id": nil, "previous_server_id": nil, "new_server_id": nil}},
		{"first player switch", "player", "server-switch", &playerpb.PlayerServerSwitchEvent{
			PlayerId: "player-1", NewServerName: "lobby-1",
		}, map[string]any{"player_id": "player-1", "previous_server_name": "", "new_server_name": "lobby-1"}},
		{"server deleted", "server", "deleted", &controllerpb.ServerDeletedEvent{ServerId: "server-1", PersistentServerId: "persistent-1"},
			map[string]any{"server_id": "server-1", "persistent_server_id": "persistent-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := newRecordingEventNATS(t)
			eventContractLogs.Reset()
			require.NoError(t, PublishEvent(recorder.manager, "network-1", tt.resource, tt.action, tt.event))
			assertEventPublishLog(t, tt.want)
			assert.NotContains(t, eventContractLogs.String(), "private-session")
			publications := recorder.publicationsAfterFlush(t)
			require.Len(t, publications, 1)
			payload, err := proto.Marshal(tt.event)
			require.NoError(t, err)
			assert.Equal(t, payload, publications[0].payload)
		})
	}
}

func TestServerUpdatedLogsChangesEvenWhenPublishFails(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[closed], func(t *testing.T) {
			recorder := newRecordingEventNATS(t)
			if closed {
				recorder.manager.Close()
			}
			publisher := NewEventPublisher(recorder.manager, nil, newFailingCommitReporter())
			before := &db.Server{
				ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, State: "AVAILABLE",
				MaxPlayers: 20, MinMemory: 512, MaxMemory: 1024,
				Properties: []byte(`{"token":"old-secret","removed":true}`),
			}
			after := *before
			after.MaxPlayers = 0
			after.Properties = []byte(`{"token":"new-secret"}`)
			eventContractLogs.Reset()
			publisher.ServerUpdated("network-1", &after, &controllerpb.BaseServerConfig{}, nil, nil, before)
			want := map[string]any{
				"server_id":             before.ID.String(),
				"changes":               map[string]any{"max_players": map[string]any{"before": float64(20), "after": float64(0)}},
				"changed_property_keys": []any{"removed", "token"},
				"changed":               true,
			}
			if closed {
				want["error_type"] = "publish_failed"
			}
			assertEventPublishLog(t, want)
			assert.NotContains(t, eventContractLogs.String(), "old-secret")
			assert.NotContains(t, eventContractLogs.String(), "new-secret")
			assert.Equal(t, int64(20), before.MaxPlayers)
		})
	}
}

func TestChangedPropertyKeys(t *testing.T) {
	tests := []struct {
		name, before, after string
		want                []string
	}{
		{"JSON formatting is not a change", `{"a":1,"b":2}`, `{ "b": 2, "a": 1 }`, []string{}},
		{"added, removed and changed keys, sorted", `{"same":"s","removed":null,"changed":[1,2]}`, `{"same":"s","changed":[1,3],"added":null}`, []string{"added", "changed", "removed"}},
		{"a nested change names its top-level key", `{"nested":{"same":1,"inner":"old"}}`, `{"nested":{"same":1,"inner":"new"}}`, []string{"nested"}},
		{"no properties on either side", ``, `null`, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := changedPropertyKeys([]byte(tt.before), []byte(tt.after))
			require.NoError(t, err)
			assert.Equal(t, tt.want, keys)
		})
	}
}

func TestServerChangeLogFieldsReportMissingRecords(t *testing.T) {
	fields := zapcore.NewMapObjectEncoder()
	for _, field := range ServerChangeLogFields(nil, &db.Server{}) {
		field.AddTo(fields)
	}
	assert.Equal(t, "server comparison requires before and after records", fields.Fields["changes_error"])
	assert.NotContains(t, fields.Fields, "changed")
}

func TestServerUpdatedReportsPropertyComparisonErrors(t *testing.T) {
	tests := []struct{ name, before, after, message string }{
		{"invalid before", "{", "{}", "before properties: invalid JSON"},
		{"invalid after", "{}", "{", "after properties: invalid JSON"},
		{"both invalid", "{", "{", "before properties: invalid JSON\nafter properties: invalid JSON"},
		{"trailing JSON", "{} {}", "{}", "before properties: invalid JSON"},
		{"non-object", "[]", "{}", "before properties: expected a JSON object or null"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := newRecordingEventNATS(t)
			publisher := NewEventPublisher(recorder.manager, nil, newFailingCommitReporter())
			before := &db.Server{Properties: []byte(tt.before), MaxPlayers: 20}
			after := &db.Server{Properties: []byte(tt.after), MaxPlayers: 40}
			eventContractLogs.Reset()
			publisher.ServerUpdated("network-1", after, &controllerpb.BaseServerConfig{}, nil, nil, before)
			assertEventPublishLog(t, map[string]any{
				"outcome":       "success",
				"changes_error": tt.message,
				"changes":       map[string]any{"max_players": map[string]any{"before": float64(20), "after": float64(40)}},
			})
			require.Len(t, recorder.publicationsAfterFlush(t), 1, "comparison failures must not prevent publication")
		})
	}
}
