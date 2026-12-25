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

type persistentServerPatchValidationTest struct {
	name    string
	change  func(*db.PersistentServer, *models.PatchPersistentServerRequest)
	kind    operationErrorKind
	message string
}

var persistentServerPatchValidationTests = []persistentServerPatchValidationTest{
	{
		name: "name required",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Name = patchString("")
		},
		message: "Persistent server name is required",
	},
	{
		name: "name too long",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Name = patchString(strings.Repeat("a", MaxServerNameLength+1))
		},
		message: "Persistent server name must be 100 characters or less",
	},
	{
		name: "name characters",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Name = patchString("invalid name")
		},
		message: "Persistent server name may only contain ASCII letters, numbers, underscores, and hyphens",
	},
	{
		name: "type empty",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Type = patchString("")
		},
		message: "Persistent server type is required",
	},
	{
		name: "type invalid",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Type = patchString("LOBBY")
		},
		message: "Persistent server type must be either 'SERVER' or 'PROXY'",
	},
	{
		name: "min memory zero",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MinMemory = patchInt(0)
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "max memory zero",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MaxMemory = patchInt(0)
		},
		message: "Max memory must be greater than 0",
	},
	{
		name: "min memory exceeds max",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MinMemory = patchInt(2049)
		},
		message: "Min memory cannot be greater than max memory",
	},
	{
		name: "max players zero",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MaxPlayers = patchInt(0)
		},
		message: "Max players must be greater than 0",
	},
	{
		name: "stored invalid memory remains validated",
		change: func(existing *db.PersistentServer, _ *models.PatchPersistentServerRequest) {
			existing.MinMemory = 0
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "existing properties malformed when patched",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			existing.Properties = []byte(`{`)
			req.Properties = map[string]interface{}{}
		},
		message: "Invalid properties format: failed to unmarshal existing properties: unexpected end of JSON input",
	},
	{
		name: "existing properties array when patched",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			existing.Properties = []byte(`[]`)
			req.Properties = map[string]interface{}{"new": true}
		},
		message: "Invalid properties format: failed to unmarshal existing properties: json: cannot unmarshal array into Go value of type map[string]interface {}",
	},
	{
		name: "properties too large",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			existing.Properties = nil
			req.Properties = map[string]interface{}{
				"x": strings.Repeat("x", MaxPropertiesSize-len(`{"x":""}`)+1),
			}
		},
		message: "properties size exceeds maximum allowed size of 4096 bytes",
	},
	{
		name: "existing workflows malformed",
		change: func(existing *db.PersistentServer, _ *models.PatchPersistentServerRequest) {
			existing.WorkflowsConfig = []byte(`{`)
		},
		kind:    operationErrorInternal,
		message: "Failed to decode workflows config",
	},
	{
		name: "source type invalid",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Source = &models.SourceConfig{Type: "archive"}
		},
		message: "Source type must be either 'blueprint' or 'image'",
	},
	{
		name: "stored source type remains validated",
		change: func(existing *db.PersistentServer, _ *models.PatchPersistentServerRequest) {
			existing.SourceType = "archive"
		},
		message: "Source type must be either 'blueprint' or 'image'",
	},
	{
		name: "blueprint ID invalid",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Source = &models.SourceConfig{
				Type: util.SourceTypeBlueprint, Blueprint: patchString("not-a-uuid"),
			}
		},
		message: "Invalid blueprint ID format",
	},
}

func TestBuildPersistentServerPatchDecisionValidation(t *testing.T) {
	for _, test := range persistentServerPatchValidationTests {
		t.Run(test.name, func(t *testing.T) {
			existing := persistentServerPatchExisting()
			var req models.PatchPersistentServerRequest
			test.change(&existing, &req)

			_, err := buildPersistentServerPatchDecision(existing, req)
			assertPersistentServerPatchError(t, err, test.kind, test.message)
		})
	}
}

func TestPersistentServerPatchPostBlueprintValidation(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*db.PersistentServer, *models.PatchPersistentServerRequest)
		message string
	}{
		{
			name: "blueprint required",
			change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
				req.Source = &models.SourceConfig{Type: util.SourceTypeBlueprint}
			},
			message: "Blueprint ID is required when source type is 'blueprint'",
		},
		{
			name: "image required",
			change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
				existing.Image = pgtype.Text{}
				req.Source = &models.SourceConfig{Type: util.SourceTypeImage}
			},
			message: "Image is required when source type is 'image'",
		},
		{
			name: "serverhost ID invalid",
			change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
				req.ServerhostID = patchString("not-a-uuid")
			},
			message: "Invalid serverhost ID format",
		},
		{
			name: "serverhost ID empty",
			change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
				req.ServerhostID = patchString("")
			},
			message: "Invalid serverhost ID format",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := persistentServerPatchExisting()
			var req models.PatchPersistentServerRequest
			test.change(&existing, &req)
			decision, err := buildPersistentServerPatchDecision(existing, req)
			require.NoError(t, err, "validation should remain after the blueprint lookup boundary")

			_, err = decision.afterBlueprint()
			assertPersistentServerPatchError(t, err, operationErrorInvalid, test.message)
		})
	}
}

var persistentServerPatchOrderTests = []persistentServerPatchValidationTest{
	{
		name: "name before type",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Name = patchString("")
			req.Type = patchString("INVALID")
		},
		message: "Persistent server name is required",
	},
	{
		name: "type before memory",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Type = patchString("INVALID")
			req.MinMemory = patchInt(0)
		},
		message: "Persistent server type must be either 'SERVER' or 'PROXY'",
	},
	{
		name: "min before max memory",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MinMemory = patchInt(0)
			req.MaxMemory = patchInt(0)
		},
		message: "Min memory must be greater than 0",
	},
	{
		name: "max memory before relationship",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MinMemory = patchInt(4096)
			req.MaxMemory = patchInt(0)
		},
		message: "Max memory must be greater than 0",
	},
	{
		name: "memory relationship before players",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MinMemory = patchInt(4096)
			req.MaxPlayers = patchInt(0)
		},
		message: "Min memory cannot be greater than max memory",
	},
	{
		name: "players before properties",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.MaxPlayers = patchInt(0)
			existing.Properties = []byte(`{`)
			req.Properties = map[string]interface{}{}
		},
		message: "Max players must be greater than 0",
	},
	{
		name: "properties before workflows",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			existing.Properties = []byte(`{`)
			req.Properties = map[string]interface{}{}
			existing.WorkflowsConfig = []byte(`{`)
		},
		message: "Invalid properties format: failed to unmarshal existing properties: unexpected end of JSON input",
	},
	{
		name: "workflows before source",
		change: func(existing *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			existing.WorkflowsConfig = []byte(`{`)
			req.Source = &models.SourceConfig{Type: "INVALID"}
		},
		kind:    operationErrorInternal,
		message: "Failed to decode workflows config",
	},
	{
		name: "source type before blueprint syntax",
		change: func(_ *db.PersistentServer, req *models.PatchPersistentServerRequest) {
			req.Source = &models.SourceConfig{Type: "INVALID", Blueprint: patchString("not-a-uuid")}
		},
		message: "Source type must be either 'blueprint' or 'image'",
	},
}

func TestPersistentServerPatchValidationOrder(t *testing.T) {
	for _, test := range persistentServerPatchOrderTests {
		t.Run(test.name, func(t *testing.T) {
			existing := persistentServerPatchExisting()
			var req models.PatchPersistentServerRequest
			test.change(&existing, &req)

			_, err := buildPersistentServerPatchDecision(existing, req)
			assertPersistentServerPatchError(t, err, test.kind, test.message)
		})
	}
}

func TestPersistentServerPatchLookupBoundaryPrecedence(t *testing.T) {
	existing := persistentServerPatchExisting()
	existing.Image = pgtype.Text{}
	req := models.PatchPersistentServerRequest{
		Source: &models.SourceConfig{
			Type:      util.SourceTypeImage,
			Blueprint: patchString(persistentServerPatchBlueprintID),
		},
		ServerhostID: patchString("not-a-uuid"),
	}

	decision, err := buildPersistentServerPatchDecision(existing, req)
	require.NoError(t, err, "initial stage should stop at the blueprint lookup boundary")
	assert.Equal(t, mustPatchCoreUUIDValue(persistentServerPatchBlueprintID), decision.blueprintIDToLoad,
		"shell should check blueprint existence before later validation")

	_, err = decision.afterBlueprint()
	assertPersistentServerPatchError(t, err, operationErrorInvalid,
		"Image is required when source type is 'image'")
}

func TestPersistentServerPatchRequiredSourcePrecedesHostSyntax(t *testing.T) {
	req := models.PatchPersistentServerRequest{
		Source:       &models.SourceConfig{Type: util.SourceTypeBlueprint},
		ServerhostID: patchString("not-a-uuid"),
	}
	decision, err := buildPersistentServerPatchDecision(persistentServerPatchExisting(), req)
	require.NoError(t, err, "initial stage should defer required source and host validation")

	_, err = decision.afterBlueprint()
	assertPersistentServerPatchError(t, err, operationErrorInvalid,
		"Blueprint ID is required when source type is 'blueprint'")
}

func assertPersistentServerPatchError(
	t *testing.T,
	err error,
	wantKind operationErrorKind,
	wantMessage string,
) {
	t.Helper()
	require.Error(t, err, "pure patch stage should reject the invalid input")
	var operationErr *operationError
	require.ErrorAs(t, err, &operationErr, "decision error should retain HTTP status mapping")
	assert.Equal(t, wantKind, operationErr.kind, "decision error should preserve invalid versus internal status")
	assert.Equal(t, wantMessage, operationErr.message, "decision error should preserve the exact response message")
	if wantKind == operationErrorInternal {
		assert.Error(t, operationErr.cause, "internal conversion errors should retain their cause")
	}
}
