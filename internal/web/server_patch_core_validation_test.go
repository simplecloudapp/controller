package web

import (
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type serverPatchValidationTest struct {
	name    string
	change  func(*db.Server, *models.PatchServerRequest)
	message string
}

var serverPatchValidationTests = []serverPatchValidationTest{
	{
		name: "min memory zero",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MinMemory = patchInt(0)
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "min memory negative",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MinMemory = patchInt(-1)
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "max memory zero",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MaxMemory = patchInt(0)
		},
		message: "Max memory must be greater than 0",
	},
	{
		name: "max memory negative",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MaxMemory = patchInt(-1)
		},
		message: "Max memory must be greater than 0",
	},
	{
		name: "requested min exceeds existing max",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MinMemory = patchInt(2049)
		},
		message: "Min memory cannot be greater than max memory",
	},
	{
		name: "existing min exceeds requested max",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MaxMemory = patchInt(511)
		},
		message: "Min memory cannot be greater than max memory",
	},
	{
		name: "max players zero",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MaxPlayers = patchInt(0)
		},
		message: "Max players must be greater than 0",
	},
	{
		name: "max players negative",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.MaxPlayers = patchInt(-1)
		},
		message: "Max players must be greater than 0",
	},
	{
		name: "existing properties array when merged",
		change: func(existing *db.Server, req *models.PatchServerRequest) {
			existing.Properties = []byte(`[]`)
			req.Properties = map[string]interface{}{"new": true}
		},
		message: "Invalid properties format: failed to unmarshal existing properties: json: cannot unmarshal array into Go value of type map[string]interface {}",
	},
	{
		name: "properties exceed size limit",
		change: func(existing *db.Server, req *models.PatchServerRequest) {
			existing.Properties = nil
			req.Properties = map[string]interface{}{
				"x": strings.Repeat("x", MaxPropertiesSize-len(`{"x":""}`)+1),
			}
		},
		message: "properties size exceeds maximum allowed size of 4096 bytes",
	},
	{
		name: "state invalid",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.State = patchString("INVALID")
		},
		message: "Invalid state",
	},
	{
		name: "state empty",
		change: func(_ *db.Server, req *models.PatchServerRequest) {
			req.State = patchString("")
		},
		message: "Invalid state",
	},
}

func TestBuildServerPatchPayloadValidation(t *testing.T) {
	for _, test := range serverPatchValidationTests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverPatchExisting()
			var req models.PatchServerRequest
			test.change(&existing, &req)

			_, err := buildServerPatchPayload(existing, req)
			assertServerPatchError(t, err, test.message)
		})
	}
}

func TestBuildServerPatchPayloadValidationOrder(t *testing.T) {
	tests := []serverPatchValidationTest{
		{
			name: "min memory before max memory",
			change: func(_ *db.Server, req *models.PatchServerRequest) {
				req.MinMemory = patchInt(0)
				req.MaxMemory = patchInt(0)
			},
			message: "Min memory must be greater than 0",
		},
		{
			name: "max memory before memory relationship",
			change: func(_ *db.Server, req *models.PatchServerRequest) {
				req.MinMemory = patchInt(4096)
				req.MaxMemory = patchInt(0)
			},
			message: "Max memory must be greater than 0",
		},
		{
			name: "memory relationship before max players",
			change: func(_ *db.Server, req *models.PatchServerRequest) {
				req.MinMemory = patchInt(4096)
				req.MaxPlayers = patchInt(0)
			},
			message: "Min memory cannot be greater than max memory",
		},
		{
			name: "max players before properties",
			change: func(existing *db.Server, req *models.PatchServerRequest) {
				req.MaxPlayers = patchInt(0)
				existing.Properties = []byte(`[]`)
				req.Properties = map[string]interface{}{}
			},
			message: "Max players must be greater than 0",
		},
		{
			name: "properties before state",
			change: func(existing *db.Server, req *models.PatchServerRequest) {
				existing.Properties = []byte(`[]`)
				req.Properties = map[string]interface{}{}
				req.State = patchString("INVALID")
			},
			message: "Invalid properties format: failed to unmarshal existing properties: json: cannot unmarshal array into Go value of type map[string]interface {}",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverPatchExisting()
			var req models.PatchServerRequest
			test.change(&existing, &req)

			_, err := buildServerPatchPayload(existing, req)
			assertServerPatchError(t, err, test.message)
		})
	}
}

func TestBuildServerPatchPayloadDoesNotDecodeOmittedProperties(t *testing.T) {
	tests := []struct {
		name       string
		properties []byte
	}{
		{name: "malformed", properties: []byte(`{`)},
		{name: "array", properties: []byte(`[]`)},
		{name: "scalar", properties: []byte(`true`)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverPatchExisting()
			existing.Properties = test.properties

			got, err := buildServerPatchPayload(existing, models.PatchServerRequest{})
			require.NoError(t, err, "omitted properties should defer decoding to response conversion")
			assert.Equal(t, test.properties, got.Properties, "database payload should preserve raw existing bytes")
		})
	}
}

func assertServerPatchError(t *testing.T, err error, wantMessage string) {
	t.Helper()
	require.Error(t, err, "pure patch builder should reject invalid deterministic input")

	var operationErr *operationError
	require.ErrorAs(t, err, &operationErr, "builder error should retain typed HTTP status mapping")
	assert.Equal(t, operationErrorInvalid, operationErr.kind, "all deterministic server patch failures map to 400")
	assert.Equal(t, wantMessage, operationErr.message, "builder error should preserve the exact HTTP response message")
	assert.NoError(t, operationErr.cause, "invalid server patch errors should not carry an internal cause")
}
