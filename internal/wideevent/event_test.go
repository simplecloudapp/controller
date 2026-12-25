package wideevent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestSetOutcomeFromStatus(t *testing.T) {
	tests := []struct {
		name            string
		statusCode      int
		expectedOutcome string
	}{
		{"2xx success", 200, "success"},
		{"3xx redirect", 302, "success"},
		{"4xx client error", 400, "client_error"},
		{"5xx server error", 500, "error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := New("test")
			event.SetOutcomeFromStatus(tt.statusCode)

			if event.StatusCode != tt.statusCode {
				t.Errorf("expected StatusCode %d, got %d", tt.statusCode, event.StatusCode)
			}
			if event.Outcome != tt.expectedOutcome {
				t.Errorf("expected Outcome '%s', got '%s'", tt.expectedOutcome, event.Outcome)
			}
		})
	}
}

func TestToFields(t *testing.T) {
	zero := 0
	transition := &StateTransition{}
	customTime := time.Date(2026, time.July, 29, 12, 34, 56, 789, time.UTC)

	tests := []struct {
		name  string
		event *WideEvent
		want  []zap.Field
	}{
		{
			name: "minimal",
			event: &WideEvent{
				EventType: "test",
				RequestID: "request-minimal",
				StartTime: customTime,
			},
			want: []zap.Field{
				zap.String("request_id", "request-minimal"),
			},
		},
		{
			name: "fully populated",
			event: &WideEvent{
				EventType:          "http_request",
				RequestID:          "request-full",
				StartTime:          customTime,
				DurationMS:         123,
				Outcome:            "success",
				Component:          "controller",
				Method:             "GET",
				Path:               "/v0/players",
				StatusCode:         200,
				Subject:            "network.player.login",
				QueueGroup:         "player-handlers",
				MessageType:        "player_login",
				NetworkID:          "network-1",
				ServerID:           "server-2",
				ServerGroupID:      "group-3",
				PersistentServerID: "persistent-4",
				BlueprintID:        "blueprint-5",
				PluginID:           "plugin-6",
				ServerhostID:       "serverhost-7",
				PlayerID:           "player-8",
				PlayerName:         "Alex",
				SessionID:          "session-9",
				UserID:             "user-10",
				AuthMethod:         "jwt",
				Operation:          "list_players",
				ResultCount:        &zero,
				StateTransition:    transition,
				ErrorType:          "warning",
				ErrorMessage:       "recovered",
				extra: []zap.Field{
					zap.String("service_version", "v1.2.3"),
					zap.String("region", "eu-central"),
				},
			},
			want: []zap.Field{
				zap.String("request_id", "request-full"),
				zap.Int64("duration_ms", 123),
				zap.String("outcome", "success"),
				zap.String("component", "controller"),
				zap.String("method", "GET"),
				zap.String("path", "/v0/players"),
				zap.Int("status_code", 200),
				zap.String("subject", "network.player.login"),
				zap.String("queue_group", "player-handlers"),
				zap.String("message_type", "player_login"),
				zap.String("network_id", "network-1"),
				zap.String("server_id", "server-2"),
				zap.String("server_group_id", "group-3"),
				zap.String("persistent_server_id", "persistent-4"),
				zap.String("blueprint_id", "blueprint-5"),
				zap.String("plugin_id", "plugin-6"),
				zap.String("serverhost_id", "serverhost-7"),
				zap.String("player_id", "player-8"),
				zap.String("player_name", "Alex"),
				zap.String("session_id", "session-9"),
				zap.String("user_id", "user-10"),
				zap.String("auth_method", "jwt"),
				zap.String("operation", "list_players"),
				zap.Int("result_count", 0),
				zap.Object("state_transition", zapStateTransition{transition}),
				zap.String("error_type", "warning"),
				zap.String("error_message", "recovered"),
				zap.String("service_version", "v1.2.3"),
				zap.String("region", "eu-central"),
			},
		},
		{
			name: "zero and nil optional values",
			event: &WideEvent{
				DurationMS:      -1,
				ResultCount:     nil,
				StateTransition: nil,
			},
			want: []zap.Field{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, test.event.ToFields())
		})
	}
}

func TestToFields_CustomFieldsTakePrecedenceOnCollision(t *testing.T) {
	event := &WideEvent{
		RequestID:  "canonical-request",
		StatusCode: 204,
	}
	event.Add(
		zap.String("request_id", "custom-request"),
		zap.Int("status_code", 599),
	)

	encoder := zapcore.NewMapObjectEncoder()
	for _, field := range event.ToFields() {
		field.AddTo(encoder)
	}

	require.Equal(t, "custom-request", encoder.Fields["request_id"])
	require.Equal(t, int64(599), encoder.Fields["status_code"])
}
