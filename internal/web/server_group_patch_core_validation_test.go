package web

import (
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type serverGroupPatchValidationTest struct {
	name    string
	change  func(*db.ServerGroup, *models.PatchServerGroupRequest)
	kind    operationErrorKind
	message string
}

var serverGroupPatchValidationTests = []serverGroupPatchValidationTest{
	{
		name: "name required",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Name = patchString("")
		},
		message: "Server group name is required",
	},
	{
		name: "name too long",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Name = patchString(strings.Repeat("a", MaxServerNameLength+1))
		},
		message: "Server group name must be 100 characters or less",
	},
	{
		name: "name characters",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Name = patchString("invalid name")
		},
		message: "Server group name may only contain ASCII letters, numbers, underscores, and hyphens",
	},
	{
		name: "type invalid including empty clear",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Type = patchString("")
		},
		message: "Server group type must be either 'SERVER' or 'PROXY'",
	},
	{
		name: "min memory not positive",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.MinMemory = patchInt(0)
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "max memory not positive",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.MaxMemory = patchInt(0)
		},
		message: "Max memory must be greater than 0",
	},
	{
		name: "min memory exceeds max",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.MinMemory = patchInt(2049)
		},
		message: "Min memory cannot be greater than max memory",
	},
	{
		name: "max players not positive",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.MaxPlayers = patchInt(0)
		},
		message: "Max players must be greater than 0",
	},
	{
		name: "existing properties malformed when patched",
		change: func(existing *db.ServerGroup, req *models.PatchServerGroupRequest) {
			existing.Properties = []byte(`{`)
			req.Properties = map[string]interface{}{}
		},
		message: "Invalid properties format: failed to unmarshal existing properties: unexpected end of JSON input",
	},
	{
		name: "properties too large",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Properties = map[string]interface{}{"large": strings.Repeat("x", MaxPropertiesSize)}
		},
		message: "properties size exceeds maximum allowed size of 4096 bytes",
	},
	{
		name: "existing deployment malformed",
		change: func(existing *db.ServerGroup, _ *models.PatchServerGroupRequest) {
			existing.DeploymentConfig = []byte(`{`)
		},
		kind:    operationErrorInternal,
		message: "Failed to decode deployment config",
	},
	{
		name: "deployment strategy required",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Deployment = &models.DeploymentConfig{}
		},
		message: "Deployment strategy is required",
	},
	{
		name: "existing scaling malformed",
		change: func(existing *db.ServerGroup, _ *models.PatchServerGroupRequest) {
			existing.ScalingConfig = []byte(`{`)
		},
		kind:    operationErrorInternal,
		message: "Failed to decode scaling config",
	},
	{
		name: "scaling min servers negative",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.MinServers = -1
		},
		message: "Min servers cannot be negative",
	},
	{
		name: "scaling max servers not positive",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.MaxServers = 0
		},
		message: "Max servers must be greater than 0",
	},
	{
		name: "scaling max servers above limit",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.MinServers = 1_000_000_000_000_000
			req.Scaling.MaxServers = 1_000_000_000_000_000
		},
		message: "Max servers cannot be greater than 1000",
	},
	{
		name: "scaling available slots above limit",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.AvailableSlots = models.MaxServerGroupAvailableSlots + 1
		},
		message: "Available slots cannot be greater than 1000000",
	},
	{
		name: "existing scaling above limit rejects unrelated patch",
		change: func(existing *db.ServerGroup, req *models.PatchServerGroupRequest) {
			existing.ScalingConfig = []byte(`{"min_servers":0,"max_servers":5000,"scaling_mode":"SERVERS","available_slots":0,"player_threshold":0.8}`)
			req.Name = patchString("renamed")
		},
		message: "Max servers cannot be greater than 1000",
	},
	{
		name: "scaling min exceeds max",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.MinServers = 4
		},
		message: "Min servers cannot be greater than max servers",
	},
	{
		name: "scaling mode invalid",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.ScalingMode = "INVALID"
		},
		message: "Scaling mode must be either 'SLOTS' or 'SERVERS'",
	},
	{
		name: "scaling threshold zero",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.PlayerThreshold = 0
		},
		message: "Player threshold must be between 0 and 1",
	},
	{
		name: "scaling threshold above one",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Scaling = validServerGroupPatchScaling()
			req.Scaling.PlayerThreshold = 1.1
		},
		message: "Player threshold must be between 0 and 1",
	},
	{
		name: "existing workflows malformed",
		change: func(existing *db.ServerGroup, _ *models.PatchServerGroupRequest) {
			existing.WorkflowsConfig = []byte(`{`)
		},
		kind:    operationErrorInternal,
		message: "Failed to decode workflows config",
	},
	{
		name: "source type invalid",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Source = &models.SourceConfig{Type: "archive"}
		},
		message: "Source type must be either 'blueprint' or 'image'",
	},
	{
		name: "blueprint ID invalid",
		change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
			req.Source = &models.SourceConfig{Type: util.SourceTypeBlueprint, Blueprint: patchString("not-a-uuid")}
		},
		message: "Invalid blueprint ID format",
	},
}

func TestBuildServerGroupPatchDecisionValidation(t *testing.T) {
	for _, test := range serverGroupPatchValidationTests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverGroupPatchExisting(t)
			var req models.PatchServerGroupRequest
			test.change(&existing, &req)
			_, err := buildServerGroupPatchDecision(existing, req)
			assertServerGroupPatchError(t, err, test.kind, test.message)
		})
	}
}

func TestCompleteServerGroupPatchDecisionValidation(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*db.ServerGroup, *models.PatchServerGroupRequest)
		message string
	}{
		{
			name: "blueprint required",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.Source = &models.SourceConfig{Type: util.SourceTypeBlueprint}
			},
			message: "Blueprint ID is required when source type is 'blueprint'",
		},
		{
			name: "image required",
			change: func(existing *db.ServerGroup, req *models.PatchServerGroupRequest) {
				existing.Image = pgtype.Text{}
				req.Source = &models.SourceConfig{Type: util.SourceTypeImage}
			},
			message: "Image is required when source type is 'image'",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverGroupPatchExisting(t)
			var req models.PatchServerGroupRequest
			test.change(&existing, &req)
			decision, err := buildServerGroupPatchDecision(existing, req)
			require.NoError(t, err, "source required checks must remain after the blueprint load boundary")
			_, err = decision.complete()
			assertServerGroupPatchError(t, err, operationErrorInvalid, test.message)
		})
	}
}

func TestServerGroupPatchDecisionDefersPostBlueprintValidation(t *testing.T) {
	existing := serverGroupPatchExisting(t)
	existing.Image = pgtype.Text{}
	blueprintID := "30000000-0000-0000-0000-000000000011"
	req := models.PatchServerGroupRequest{Source: &models.SourceConfig{
		Type:      util.SourceTypeImage,
		Blueprint: &blueprintID,
	}}

	decision, err := buildServerGroupPatchDecision(existing, req)
	require.NoError(t, err, "valid blueprint syntax should produce a staged decision")
	assert.Equal(t, mustPatchCoreUUID(t, blueprintID), decision.blueprintIDToLoad, "shell must validate the requested blueprint before completing")

	_, err = decision.complete()
	assertServerGroupPatchError(t, err, operationErrorInvalid, "Image is required when source type is 'image'")
}

func TestServerGroupPatchValidationOrder(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*db.ServerGroup, *models.PatchServerGroupRequest)
		message string
	}{
		{
			name: "name before type",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.Name = patchString("")
				req.Type = patchString("INVALID")
			},
			message: "Server group name is required",
		},
		{
			name: "min memory before max memory",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.MinMemory = patchInt(0)
				req.MaxMemory = patchInt(0)
			},
			message: "Min memory must be greater than 0",
		},
		{
			name: "properties before deployment",
			change: func(existing *db.ServerGroup, req *models.PatchServerGroupRequest) {
				existing.Properties = []byte(`{`)
				req.Properties = map[string]interface{}{}
				req.Deployment = &models.DeploymentConfig{}
			},
			message: "Invalid properties format: failed to unmarshal existing properties: unexpected end of JSON input",
		},
		{
			name: "deployment before scaling",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.Deployment = &models.DeploymentConfig{}
				req.Scaling = &models.ScalingConfig{}
			},
			message: "Deployment strategy is required",
		},
		{
			name: "scaling before source",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.Scaling = &models.ScalingConfig{}
				req.Source = &models.SourceConfig{Type: "INVALID"}
			},
			message: "Max servers must be greater than 0",
		},
		{
			name: "source type before blueprint syntax",
			change: func(_ *db.ServerGroup, req *models.PatchServerGroupRequest) {
				req.Source = &models.SourceConfig{Type: "INVALID", Blueprint: patchString("not-a-uuid")}
			},
			message: "Source type must be either 'blueprint' or 'image'",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := serverGroupPatchExisting(t)
			var req models.PatchServerGroupRequest
			test.change(&existing, &req)
			_, err := buildServerGroupPatchDecision(existing, req)
			assertServerGroupPatchError(t, err, operationErrorInvalid, test.message)
		})
	}
}

func validServerGroupPatchScaling() *models.ScalingConfig {
	return &models.ScalingConfig{
		MinServers:      1,
		MaxServers:      3,
		ScalingMode:     models.ScalingModeServers,
		AvailableSlots:  10,
		PlayerThreshold: 0.8,
		ScaleDown:       models.ScaleDownConfig{IdleTime: "3m"},
	}
}

func assertServerGroupPatchError(
	t *testing.T,
	err error,
	wantKind operationErrorKind,
	wantMessage string,
) {
	t.Helper()
	require.Error(t, err, "pure patch decision should reject the invalid input")
	var operationErr *operationError
	require.ErrorAs(t, err, &operationErr, "decision error should retain HTTP status mapping")
	assert.Equal(t, wantKind, operationErr.kind, "decision error should preserve invalid versus internal status mapping")
	assert.Equal(t, wantMessage, operationErr.message, "decision error should preserve the exact response message")
	if wantKind == operationErrorInternal {
		assert.Error(t, operationErr.cause, "internal decision errors should retain their decode cause")
	}
}
