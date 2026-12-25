package cache

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlayerWithServer(t *testing.T) {
	for _, tt := range []struct {
		name      string
		raw       string
		newServer string
		want      string
	}{
		{
			name:      "preserves exact numbers and unknown JSON shapes",
			raw:       `{"connected_server_name":"lobby","online_time_seconds":9223372036854775807,"future_field":{"minimum":-9223372036854775808,"object":{},"array":[],"null":null,"nested":[{"number":9007199254740993},[],{},null]},"unknown_array":[1,"two",false,null],"unknown_null":null}`,
			newServer: "game",
			want:      `{"connected_server_name":"game","online_time_seconds":9223372036854775807,"future_field":{"minimum":-9223372036854775808,"object":{},"array":[],"null":null,"nested":[{"number":9007199254740993},[],{},null]},"unknown_array":[1,"two",false,null],"unknown_null":null}`,
		},
		{
			name:      "escapes server name",
			raw:       `{"connected_server_name":"lobby","player_id":"player"}`,
			newServer: "game\"\\\n\t世界",
			want:      `{"connected_server_name":"game\"\\\n\t世界","player_id":"player"}`,
		},
		{
			name:      "clears server name",
			raw:       `{"connected_server_name":"lobby","player_id":"player"}`,
			newServer: "",
			want:      `{"connected_server_name":"","player_id":"player"}`,
		},
		{
			name:      "adds missing server field",
			raw:       `{}`,
			newServer: "game",
			want:      `{"connected_server_name":"game"}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := playerWithServer(tt.raw, tt.newServer)
			require.NoError(t, err)

			// RawMessage comparisons preserve integer precision and distinguish
			// objects, arrays, and null without depending on top-level key order.
			var gotFields, wantFields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(got), &gotFields))
			require.NoError(t, json.Unmarshal([]byte(tt.want), &wantFields))
			require.Equal(t, wantFields, gotFields)
		})
	}
}

func TestPlayerWithServerRejectsInvalidPresence(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "malformed", raw: `{"connected_server_name":`},
		{name: "null", raw: `null`},
		{name: "empty array", raw: `[]`},
		{name: "array", raw: `[{"connected_server_name":"lobby"}]`},
		{name: "string", raw: `"lobby"`},
		{name: "number", raw: `42`},
		{name: "boolean", raw: `true`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := playerWithServer(tt.raw, "game")
			require.Error(t, err)
			require.Empty(t, got, "invalid presence must not produce a replacement payload")
		})
	}
}
