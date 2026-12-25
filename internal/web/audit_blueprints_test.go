package web

import (
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/stretchr/testify/require"
)

const (
	auditTestBlueprintSecretURL    = "https://deploy:blueprint-url-token@downloads.example.com/paper.jar"
	auditTestBlueprintSecretOption = "runtime-option-secret"
	// auditTestOverflowSentinel is valid JSON that Go cannot decode into a
	// float64; its decode error would quote it.
	auditTestOverflowSentinel = "1e400"
)

// auditTestStoredBlueprint returns a stored blueprint with every field set.
func auditTestStoredBlueprint(t *testing.T) db.Blueprint {
	t.Helper()
	return db.Blueprint{
		ID:               mustScanUUID(t, auditTestBlueprintID),
		McNetworkID:      mustScanUUID(t, auditTestNetworkID),
		Name:             "paper",
		Configurator:     "paper-configurator",
		MinecraftVersion: "1.21.7",
		ServerUrl:        auditTestBlueprintSecretURL,
		ServerSoftware:   "PAPER",
		SoftwareVersion:  "1.21.7-15",
		RuntimeConfig:    []byte(`{"type": "java", "with": {"token": "` + auditTestBlueprintSecretOption + `", "xmx": "2G"}}`),
		WorkflowSteps:    []string{"download"},
	}
}

func TestBlueprintAuditValuesMapsAPIFields(t *testing.T) {
	values, err := blueprintAuditValues(auditTestStoredBlueprint(t))

	require.NoError(t, err)
	require.Equal(t, audit.Fields{
		"name":                "paper",
		"configurator":        "paper-configurator",
		"minecraft_version":   "1.21.7",
		"server_url":          auditTestBlueprintSecretURL,
		"server_software":     "PAPER",
		"software_version":    "1.21.7-15",
		"runtime_config.type": "java",
		"runtime_config.with": map[string]any{"token": auditTestBlueprintSecretOption, "xmx": "2G"},
		"workflow_steps":      []string{"download"},
	}, values)
	requireAuditFieldSpec(t, blueprintAuditFields, values, "server_url", "runtime_config.with")
}

func TestBlueprintAuditValuesNormalizesAbsentValues(t *testing.T) {
	blueprint := auditTestStoredBlueprint(t)
	blueprint.RuntimeConfig = []byte(`{"type": "java"}`)
	blueprint.WorkflowSteps = nil

	values, err := blueprintAuditValues(blueprint)

	require.NoError(t, err)
	require.Equal(t, map[string]any{}, values["runtime_config.with"], "missing options compare equal to empty ones")
	require.Equal(t, []string{}, values["workflow_steps"], "missing steps compare equal to empty ones")
}

// Decoded as float64, these two options are equal and the change would go
// unrecorded.
func TestBlueprintAuditValuesKeepLargeIntegerOptionsApart(t *testing.T) {
	before, after := auditTestStoredBlueprint(t), auditTestStoredBlueprint(t)
	before.RuntimeConfig = []byte(`{"type": "java", "with": {"seed": 9007199254740993}}`)
	after.RuntimeConfig = []byte(`{"type": "java", "with": {"seed": 9007199254740992}}`)

	draft, unreadable := blueprintWriteAuditDraft(audit.ActionBlueprintsUpdate, &before, &after)

	require.NoError(t, unreadable)
	changes, err := audit.Changes(draft.Fields, draft.Before, draft.After)
	require.NoError(t, err)
	require.JSONEq(t, `{"runtime_config.with": {"changed": true}}`, string(changes))
}

func TestBlueprintAuditValuesNeverQuoteUnreadableConfig(t *testing.T) {
	for _, stored := range []string{
		`{"type": "java", "with": [` + auditTestOverflowSentinel + `]}`,
		`{"type": ` + auditTestOverflowSentinel + `}`,
		`["` + auditTestBlueprintSecretOption + `"]`,
		`{`,
	} {
		t.Run(stored, func(t *testing.T) {
			blueprint := auditTestStoredBlueprint(t)
			blueprint.RuntimeConfig = []byte(stored)

			_, err := blueprintAuditValues(blueprint)

			require.ErrorIs(t, err, errBlueprintRuntimeConfigUnreadable)
			require.Equal(t, "blueprint runtime config is unreadable", err.Error(), "the message is fixed")
		})
	}
}

func TestBlueprintWriteAuditDraft(t *testing.T) {
	before := auditTestStoredBlueprint(t)
	after := before
	after.Name = "paper-2"
	after.ServerUrl = "rotated-" + auditTestBlueprintSecretURL
	after.RuntimeConfig = []byte(`{"type": "binary", "with": {"token": "rotated-` + auditTestBlueprintSecretOption + `"}}`)
	after.WorkflowSteps = []string{"download", "configure"}
	sameStoredDifferently := before
	sameStoredDifferently.RuntimeConfig = []byte(`{"with":{"xmx":"2G","token":"` + auditTestBlueprintSecretOption + `"},"type":"java"}`)

	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.Blueprint
		wantAction    audit.Action
		wantName      string
		wantChanges   string
		wantFields    int
	}{
		{
			name: "update records changed fields", action: audit.ActionBlueprintsUpdate, before: &before, after: &after,
			wantAction: "blueprints.update", wantName: "paper-2",
			wantChanges: `{
				"name": {"from": "paper", "to": "paper-2"},
				"server_url": {"changed": true},
				"runtime_config.type": {"from": "java", "to": "binary"},
				"runtime_config.with": {"changed": true},
				"workflow_steps": {"from": ["download"], "to": ["download", "configure"]}
			}`,
		},
		{
			name: "same values stored differently record no changes", action: audit.ActionBlueprintsUpdate, before: &before, after: &sameStoredDifferently,
			wantAction: "blueprints.update", wantName: "paper",
		},
		{name: "create records every field", action: audit.ActionBlueprintsCreate, after: &before, wantAction: "blueprints.create", wantName: "paper", wantFields: 9},
		{name: "delete records every field", action: audit.ActionBlueprintsDelete, before: &before, wantAction: "blueprints.delete", wantName: "paper", wantFields: 9},
	} {
		t.Run(test.name, func(t *testing.T) {
			draft, unreadable := blueprintWriteAuditDraft(test.action, test.before, test.after)
			require.NoError(t, unreadable)

			event, err := audit.NewEvent(auditPluginsTestActor, draft)

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: auditTestBlueprintID, Name: test.wantName}, event.Resource)
			switch {
			case test.wantChanges != "":
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			case test.wantFields > 0:
				changes := decodeAuditChanges(t, event.Changes)
				require.Len(t, changes, test.wantFields)
				require.JSONEq(t, `{"changed": true}`, string(changes["server_url"]))
				require.JSONEq(t, `{"changed": true}`, string(changes["runtime_config.with"]))
			default:
				require.Nil(t, event.Changes)
			}
			require.NotContains(t, string(event.Changes), "blueprint-url-token")
			require.NotContains(t, string(event.Changes), auditTestBlueprintSecretOption)
		})
	}
}
