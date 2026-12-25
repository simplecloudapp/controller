package web

import (
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type serverPatchMergeTest struct {
	name          string
	req           models.PatchServerRequest
	changePayload func(*serverPatchPayload)
}

var serverPatchMergeTests = []serverPatchMergeTest{
	{name: "all fields omitted"},
	{
		name: "min memory set",
		req:  models.PatchServerRequest{MinMemory: patchInt(768)},
		changePayload: func(payload *serverPatchPayload) {
			payload.MinMemory = 768
		},
	},
	{
		name: "max memory set",
		req:  models.PatchServerRequest{MaxMemory: patchInt(3072)},
		changePayload: func(payload *serverPatchPayload) {
			payload.MaxMemory = 3072
		},
	},
	{
		name: "max players set",
		req:  models.PatchServerRequest{MaxPlayers: patchInt(64)},
		changePayload: func(payload *serverPatchPayload) {
			payload.MaxPlayers = 64
		},
	},
	{
		name: "properties merge",
		req: models.PatchServerRequest{
			Properties: map[string]interface{}{"alpha": "updated", "new": float64(42)},
		},
		changePayload: func(payload *serverPatchPayload) {
			payload.Properties = []byte(`{"alpha":"updated","keep":true,"new":42}`)
		},
	},
	{
		name: "empty properties object canonicalizes existing object",
		req:  models.PatchServerRequest{Properties: map[string]interface{}{}},
		changePayload: func(payload *serverPatchPayload) {
			payload.Properties = []byte(`{"alpha":"original","keep":true}`)
		},
	},
	{
		name: "property null overwrites value",
		req:  models.PatchServerRequest{Properties: map[string]interface{}{"alpha": nil}},
		changePayload: func(payload *serverPatchPayload) {
			payload.Properties = []byte(`{"alpha":null,"keep":true}`)
		},
	},
	{
		name: "state set",
		req:  models.PatchServerRequest{State: patchString("STOPPING")},
		changePayload: func(payload *serverPatchPayload) {
			payload.State = "STOPPING"
		},
	},
}

func TestBuildServerPatchPayloadMergesEachField(t *testing.T) {
	existing := serverPatchExisting()
	for _, test := range serverPatchMergeTests {
		t.Run(test.name, func(t *testing.T) {
			wantPayload := serverPatchPayloadFromExisting(existing)
			if test.changePayload != nil {
				test.changePayload(&wantPayload)
			}

			got, err := buildServerPatchPayload(existing, test.req)
			require.NoError(t, err, "pure builder should accept the characterized PATCH request")
			assert.Equal(t, wantPayload, got, "builder should compute the exact database patch columns")
		})
	}
}

func TestPatchServerPropertiesPreserveSetOmitNullAndEmptySemantics(t *testing.T) {
	tests := []struct {
		name      string
		existing  []byte
		requested map[string]interface{}
		want      []byte
	}{
		{name: "nil existing omitted", existing: nil, requested: nil, want: nil},
		{name: "empty patch with no existing bytes becomes object", existing: nil, requested: map[string]interface{}{}, want: []byte(`{}`)},
		{name: "empty patch preserves JSON null", existing: []byte(`null`), requested: map[string]interface{}{}, want: []byte(`null`)},
		{name: "empty patch canonicalizes object", existing: []byte(`{ "b": 2, "a": 1 }`), requested: map[string]interface{}{}, want: []byte(`{"a":1,"b":2}`)},
		{name: "new key is added", existing: []byte(`{"keep":true}`), requested: map[string]interface{}{"new": "value"}, want: []byte(`{"keep":true,"new":"value"}`)},
		{name: "nested value replaces whole key", existing: []byte(`{"nested":{"old":true}}`), requested: map[string]interface{}{"nested": map[string]interface{}{"new": true}}, want: []byte(`{"nested":{"new":true}}`)},
		{name: "null value remains a property", existing: []byte(`{"key":"value"}`), requested: map[string]interface{}{"key": nil}, want: []byte(`{"key":null}`)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := patchServerProperties(test.existing, test.requested)
			require.NoError(t, err, "property handling should accept the characterized set/omit/null/empty case")
			assert.Equal(t, test.want, got, "property bytes should preserve exact merge semantics")
		})
	}
}

func TestPatchServerPropertiesAcceptExactSizeLimit(t *testing.T) {
	value := strings.Repeat("x", MaxPropertiesSize-len(`{"x":""}`))
	got, err := patchServerProperties(nil, map[string]interface{}{"x": value})
	require.NoError(t, err, "properties at the exact byte limit should be accepted")
	assert.Len(t, got, MaxPropertiesSize, "marshaled properties should exercise the exact size boundary")
}

func TestBuildServerPatchPayloadAcceptsEveryServerState(t *testing.T) {
	states := []string{
		"QUEUED",
		"PREPARING",
		"STARTING",
		"AVAILABLE",
		"INGAME",
		"STOPPING",
		"CLEANUP",
		"STOPPED",
	}

	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			got, err := buildServerPatchPayload(
				serverPatchExisting(),
				models.PatchServerRequest{State: patchString(state)},
			)
			require.NoError(t, err, "every recognized server state should remain accepted")
			assert.Equal(t, state, got.State, "database payload should retain the requested state")
		})
	}
}

func TestBuildServerPatchPayloadAcceptsPositiveLowerBounds(t *testing.T) {
	got, err := buildServerPatchPayload(serverPatchExisting(), models.PatchServerRequest{
		MinMemory:  patchInt(1),
		MaxMemory:  patchInt(1),
		MaxPlayers: patchInt(1),
	})
	require.NoError(t, err, "positive memory and player lower bounds should remain accepted")
	assert.Equal(t, int64(1), got.MinMemory, "minimum memory should retain the positive lower bound")
	assert.Equal(t, int64(1), got.MaxMemory, "maximum memory should retain the positive lower bound")
	assert.Equal(t, int64(1), got.MaxPlayers, "maximum players should retain the positive lower bound")
}

func serverPatchExisting() db.Server {
	return db.Server{
		MinMemory:  512,
		MaxMemory:  2048,
		MaxPlayers: 20,
		Properties: []byte(`{"keep":true,"alpha":"original"}`),
		State:      "AVAILABLE",
	}
}

func serverPatchPayloadFromExisting(existing db.Server) serverPatchPayload {
	return serverPatchPayload{
		MinMemory:  existing.MinMemory,
		MaxMemory:  existing.MaxMemory,
		MaxPlayers: existing.MaxPlayers,
		Properties: existing.Properties,
		State:      existing.State,
	}
}
