package web

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"controller-v2/internal/models"
	"controller-v2/internal/player"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
)

func TestConvertPlayerToResponseMapsAllFields(t *testing.T) {
	input := playerMapperFixture()

	got := (&HTTPNetworkScopedRequest{}).convertPlayerToResponse(input)

	want := models.PlayerResponse{
		ID:                  "10000000-0000-0000-0000-000000000001",
		Name:                "player-name",
		DisplayName:         "display-name",
		FirstSeen:           "2026-01-02T03:04:05.123456789Z",
		LastSeen:            "2026-05-06T07:08:09.987654321Z",
		OnlineTimeSeconds:   98765,
		PlaytimeSeconds:     98765,
		Properties:          map[string]string{"rank": "architect", "locale": "de_DE"},
		Online:              true,
		ConnectedServerName: playerMapperPointer("server-alpha"),
		ConnectedProxyName:  playerMapperPointer("proxy-beta"),
		SessionID:           playerMapperPointer("session-gamma"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("player response = %#v, want %#v", got, want)
	}
}

func TestConvertPlayerToResponseOmitsAbsentConnectionFields(t *testing.T) {
	input := playerMapperFixture()
	input.ConnectedServerName = nil
	input.ConnectedProxyName = nil
	input.SessionID = nil

	got := (&HTTPNetworkScopedRequest{}).convertPlayerToResponse(input)

	if got.ConnectedServerName != nil || got.ConnectedProxyName != nil || got.SessionID != nil {
		t.Fatalf(
			"connection fields = server %#v, proxy %#v, session %#v; want nil",
			got.ConnectedServerName,
			got.ConnectedProxyName,
			got.SessionID,
		)
	}
	assertJSONFieldsAbsent(
		t,
		got,
		"connected_server_name",
		"connected_proxy_name",
		"session_id",
	)
}

func TestConvertPlayerToOnlineResponseMapsAllFields(t *testing.T) {
	input := playerMapperFixture()

	got := (&HTTPNetworkScopedRequest{}).convertPlayerToOnlineResponse(input)

	want := models.OnlinePlayerResponse{
		ID:                  "10000000-0000-0000-0000-000000000001",
		Name:                "player-name",
		DisplayName:         "display-name",
		FirstSeen:           "2026-01-02T03:04:05.123456789Z",
		LastSeen:            "2026-05-06T07:08:09.987654321Z",
		OnlineTimeSeconds:   98765,
		PlaytimeSeconds:     98765,
		Properties:          map[string]string{"rank": "architect", "locale": "de_DE"},
		Online:              true,
		ConnectedServerName: playerMapperPointer("server-alpha"),
		ConnectedProxyName:  playerMapperPointer("proxy-beta"),
		SessionID:           playerMapperPointer("session-gamma"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("online player response = %#v, want %#v", got, want)
	}
}

func TestConvertPlayerToOnlineResponseOmitsZeroTimestamps(t *testing.T) {
	input := playerMapperFixture()
	input.FirstSeen = time.Time{}
	input.LastSeen = time.Time{}

	got := (&HTTPNetworkScopedRequest{}).convertPlayerToOnlineResponse(input)

	if got.FirstSeen != "" || got.LastSeen != "" {
		t.Fatalf("timestamps = first %q, last %q; want empty", got.FirstSeen, got.LastSeen)
	}
	assertJSONFieldsAbsent(t, got, "first_seen", "last_seen")
}

func TestParseSelectionMode(t *testing.T) {
	tests := []struct {
		name   string
		mode   string
		want   playerv2.ServerSelectionMode
		wantOK bool
	}{
		{
			name:   "random mixed case",
			mode:   "rAnDoM",
			want:   playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM,
			wantOK: true,
		},
		{
			name:   "minimum players lower case",
			mode:   "min_players",
			want:   playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS,
			wantOK: true,
		},
		{
			name:   "maximum players mixed case",
			mode:   "Max_Players",
			want:   playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS,
			wantOK: true,
		},
		{
			name:   "first mixed case",
			mode:   "fIrSt",
			want:   playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_FIRST,
			wantOK: true,
		},
		{
			name:   "empty defaults to random",
			mode:   "",
			want:   playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM,
			wantOK: true,
		},
		{
			name: "unknown is rejected",
			mode: "least_players",
			want: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_UNSPECIFIED,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseSelectionMode(test.mode)
			if ok != test.wantOK {
				t.Fatalf("ok = %t, want %t", ok, test.wantOK)
			}
			if got != test.want {
				t.Fatalf("selection mode = %v, want %v", got, test.want)
			}
		})
	}
}

func playerMapperFixture() player.WithOnlineStatus {
	return player.WithOnlineStatus{
		PlayerID:            "10000000-0000-0000-0000-000000000001",
		Name:                "player-name",
		DisplayName:         "display-name",
		FirstSeen:           time.Date(2026, time.January, 2, 3, 4, 5, 123456789, time.UTC),
		LastSeen:            time.Date(2026, time.May, 6, 7, 8, 9, 987654321, time.UTC),
		OnlineTimeSeconds:   98765,
		Properties:          map[string]string{"rank": "architect", "locale": "de_DE"},
		Online:              true,
		ConnectedServerName: playerMapperPointer("server-alpha"),
		ConnectedProxyName:  playerMapperPointer("proxy-beta"),
		SessionID:           playerMapperPointer("session-gamma"),
	}
}

func assertJSONFieldsAbsent(t *testing.T, value interface{}, fields ...string) {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, field := range fields {
		if _, ok := decoded[field]; ok {
			t.Fatalf("JSON response includes %q: %s", field, encoded)
		}
	}
}

func playerMapperPointer[T any](value T) *T {
	return &value
}
