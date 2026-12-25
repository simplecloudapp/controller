package web

import (
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	persistentServerPatchBlueprintID = "32000000-0000-0000-0000-000000000011"
	persistentServerPatchHostID      = "42000000-0000-0000-0000-000000000011"
)

type persistentServerPatchMergeTest struct {
	name              string
	req               models.PatchPersistentServerRequest
	change            func(*persistentServerWritePayload)
	wantBlueprintLoad string
	wantHostLoad      string
}

var persistentServerPatchMergeTests = []persistentServerPatchMergeTest{
	{name: "all fields omitted"},
	{name: "unchanged name accepted", req: models.PatchPersistentServerRequest{Name: patchString("target-persistent")}},
	{name: "name set", req: models.PatchPersistentServerRequest{Name: patchString("renamed")}, change: func(p *persistentServerWritePayload) {
		p.Name = "renamed"
	}},
	{name: "type set", req: models.PatchPersistentServerRequest{Type: patchString("PROXY")}, change: func(p *persistentServerWritePayload) {
		p.Type = "PROXY"
	}},
	{name: "min memory set", req: models.PatchPersistentServerRequest{MinMemory: patchInt(768)}, change: func(p *persistentServerWritePayload) {
		p.MinMemory = 768
	}},
	{name: "max memory set", req: models.PatchPersistentServerRequest{MaxMemory: patchInt(1536)}, change: func(p *persistentServerWritePayload) {
		p.MaxMemory = 1536
	}},
	{name: "max players set", req: models.PatchPersistentServerRequest{MaxPlayers: patchInt(64)}, change: func(p *persistentServerWritePayload) {
		p.MaxPlayers = 64
	}},
	{name: "negative priority accepted", req: models.PatchPersistentServerRequest{Priority: patchInt(-7)}, change: func(p *persistentServerWritePayload) {
		p.Priority = -7
	}},
	{name: "tags set", req: models.PatchPersistentServerRequest{Tags: []string{"updated", "ordered"}}, change: func(p *persistentServerWritePayload) {
		p.Tags = []string{"updated", "ordered"}
	}},
	{name: "tags empty clears", req: models.PatchPersistentServerRequest{Tags: []string{}}, change: func(p *persistentServerWritePayload) {
		p.Tags = []string{}
	}},
	{name: "properties merge", req: models.PatchPersistentServerRequest{Properties: map[string]interface{}{"alpha": "updated", "new": 42}}, change: func(p *persistentServerWritePayload) {
		p.Properties = []byte(`{"alpha":"updated","keep":true,"new":42}`)
	}},
	{name: "properties empty preserves values", req: models.PatchPersistentServerRequest{Properties: map[string]interface{}{}}, change: func(p *persistentServerWritePayload) {
		p.Properties = []byte(`{"alpha":"original","keep":true}`)
	}},
	{name: "property null is stored", req: models.PatchPersistentServerRequest{Properties: map[string]interface{}{"alpha": nil}}, change: func(p *persistentServerWritePayload) {
		p.Properties = []byte(`{"alpha":null,"keep":true}`)
	}},
	{name: "workflows set", req: models.PatchPersistentServerRequest{Workflows: &models.WorkflowsConfig{
		When: models.WorkflowWhen{
			Start: []string{"prepare"},
			Stop:  []string{"archive"},
		},
		Manual: []string{"snapshot"},
	}}, change: func(p *persistentServerWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":["prepare"],"stop":["archive"]},"manual":["snapshot"]}`)
	}},
	{name: "workflow nil lists remain nil", req: models.PatchPersistentServerRequest{Workflows: &models.WorkflowsConfig{}}, change: func(p *persistentServerWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":null,"stop":null},"manual":null}`)
	}},
	{name: "workflow empty lists remain empty", req: models.PatchPersistentServerRequest{Workflows: &models.WorkflowsConfig{
		When: models.WorkflowWhen{
			Start: []string{},
			Stop:  []string{},
		},
		Manual: []string{},
	}}, change: func(p *persistentServerWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":[],"stop":[]},"manual":[]}`)
	}},
	{name: "source image set", req: models.PatchPersistentServerRequest{Source: &models.SourceConfig{
		Type: util.SourceTypeImage, Image: patchString("example/new:2"),
	}}, change: func(p *persistentServerWritePayload) {
		p.Image = pgtype.Text{String: "example/new:2", Valid: true}
	}},
	{name: "source image empty is stored", req: models.PatchPersistentServerRequest{Source: &models.SourceConfig{
		Type: util.SourceTypeImage, Image: patchString(""),
	}}, change: func(p *persistentServerWritePayload) {
		p.Image = pgtype.Text{String: "", Valid: true}
	}},
	{name: "source image null preserves existing image", req: models.PatchPersistentServerRequest{Source: &models.SourceConfig{
		Type: util.SourceTypeImage,
	}}},
	{name: "empty source uses existing source", req: models.PatchPersistentServerRequest{Source: &models.SourceConfig{}}},
	{name: "source blueprint set", req: models.PatchPersistentServerRequest{Source: &models.SourceConfig{
		Type: util.SourceTypeBlueprint, Blueprint: patchString(persistentServerPatchBlueprintID),
	}}, wantBlueprintLoad: persistentServerPatchBlueprintID, change: func(p *persistentServerWritePayload) {
		p.SourceType = util.SourceTypeBlueprint
		p.BlueprintID = mustPatchCoreUUIDValue(persistentServerPatchBlueprintID)
		p.Image = pgtype.Text{}
	}},
	{name: "serverhost set", req: models.PatchPersistentServerRequest{
		ServerhostID: patchString(persistentServerPatchHostID),
	}, wantHostLoad: persistentServerPatchHostID, change: func(p *persistentServerWritePayload) {
		p.ServerhostID = mustPatchCoreUUIDValue(persistentServerPatchHostID)
	}},
	{name: "active false set", req: models.PatchPersistentServerRequest{Active: patchBool(false)}, change: func(p *persistentServerWritePayload) {
		p.Active = false
	}},
	{
		name: "all fields present",
		req: models.PatchPersistentServerRequest{
			Name:         patchString("all-fields"),
			Type:         patchString("PROXY"),
			MinMemory:    patchInt(768),
			MaxMemory:    patchInt(1536),
			MaxPlayers:   patchInt(64),
			Priority:     patchInt(17),
			Tags:         []string{"edge", "proxy"},
			Properties:   map[string]interface{}{"alpha": "replaced", "new": true},
			ServerhostID: patchString(persistentServerPatchHostID),
			Workflows: &models.WorkflowsConfig{
				When:   models.WorkflowWhen{Start: []string{"boot"}, Stop: []string{"drain"}},
				Manual: []string{"backup"},
			},
			Source: &models.SourceConfig{
				Type:      util.SourceTypeBlueprint,
				Blueprint: patchString(persistentServerPatchBlueprintID),
			},
			Active: patchBool(false),
		},
		wantBlueprintLoad: persistentServerPatchBlueprintID,
		wantHostLoad:      persistentServerPatchHostID,
		change: func(p *persistentServerWritePayload) {
			p.Name = "all-fields"
			p.Type = "PROXY"
			p.MinMemory = 768
			p.MaxMemory = 1536
			p.MaxPlayers = 64
			p.Priority = 17
			p.Tags = []string{"edge", "proxy"}
			p.Properties = []byte(`{"alpha":"replaced","keep":true,"new":true}`)
			p.ServerhostID = mustPatchCoreUUIDValue(persistentServerPatchHostID)
			p.WorkflowsConfig = []byte(`{"when":{"start":["boot"],"stop":["drain"]},"manual":["backup"]}`)
			p.SourceType = util.SourceTypeBlueprint
			p.BlueprintID = mustPatchCoreUUIDValue(persistentServerPatchBlueprintID)
			p.Image = pgtype.Text{}
			p.Active = false
		},
	},
}

func TestBuildPersistentServerPatchDecisionMergesEveryField(t *testing.T) {
	existing := persistentServerPatchExisting()
	for _, test := range persistentServerPatchMergeTests {
		t.Run(test.name, func(t *testing.T) {
			want := persistentServerPatchPayload(existing)
			if test.change != nil {
				test.change(&want)
			}

			decision, err := buildPersistentServerPatchDecision(existing, test.req)
			require.NoError(t, err, "initial pure stage should accept the characterized PATCH field")
			assert.Equal(t, optionalPatchUUID(test.wantBlueprintLoad), decision.blueprintIDToLoad,
				"initial stage should expose only a newly requested blueprint")

			hostDecision, err := decision.afterBlueprint()
			require.NoError(t, err, "post-blueprint pure stage should accept the characterized PATCH field")
			assert.Equal(t, optionalPatchUUID(test.wantHostLoad), hostDecision.serverhostIDToLoad,
				"post-blueprint stage should expose only a newly requested serverhost")
			assert.Equal(t, want, *hostDecision.complete(),
				"final decision should compute the exact database write payload")
		})
	}
}

func TestPersistentServerPatchSourceFallbacks(t *testing.T) {
	existing := persistentServerPatchExisting()
	existing.SourceType = util.SourceTypeBlueprint
	existing.BlueprintID = mustPatchCoreUUIDValue(persistentServerPatchBlueprintID)
	existing.Image = pgtype.Text{}

	tests := []struct {
		name   string
		source *models.SourceConfig
	}{
		{name: "source omitted"},
		{name: "source empty", source: &models.SourceConfig{}},
		{name: "blueprint null", source: &models.SourceConfig{Type: util.SourceTypeBlueprint}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision, err := buildPersistentServerPatchDecision(existing, models.PatchPersistentServerRequest{
				Source: test.source,
			})
			require.NoError(t, err, "source fallback should remain valid")
			assert.False(t, decision.blueprintIDToLoad.Valid, "preserved blueprint should not be loaded again")
			hostDecision, err := decision.afterBlueprint()
			require.NoError(t, err, "preserved blueprint should satisfy source requirements")
			assert.Equal(t, existing.BlueprintID, hostDecision.complete().BlueprintID,
				"nil source fields should preserve the existing blueprint")
		})
	}
}

func TestPersistentServerPatchPropertiesPreserveOmitNullAndEmpty(t *testing.T) {
	tests := []struct {
		name      string
		existing  []byte
		requested map[string]interface{}
		want      []byte
	}{
		{name: "malformed existing omitted", existing: []byte(`{`), requested: nil, want: []byte(`{`)},
		{name: "empty patch against no bytes becomes object", existing: nil, requested: map[string]interface{}{}, want: []byte(`{}`)},
		{name: "empty patch against JSON null remains null", existing: []byte(`null`), requested: map[string]interface{}{}, want: []byte(`null`)},
		{name: "empty patch canonicalizes object", existing: []byte(`{ "b": 2, "a": 1 }`), requested: map[string]interface{}{}, want: []byte(`{"a":1,"b":2}`)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := patchPersistentServerProperties(test.existing, test.requested)
			require.NoError(t, err, "property merge should accept the characterized nil/empty/null case")
			assert.Equal(t, test.want, got, "property bytes should preserve exact set/omit/null semantics")
		})
	}
}

func persistentServerPatchExisting() db.PersistentServer {
	return db.PersistentServer{
		Name:            "target-persistent",
		Type:            "SERVER",
		MinMemory:       512,
		MaxMemory:       2048,
		MaxPlayers:      20,
		Priority:        5,
		Tags:            []string{"original", "stable"},
		Properties:      []byte(`{"alpha":"original","keep":true}`),
		ServerhostID:    mustPatchCoreUUIDValue("42000000-0000-0000-0000-000000000010"),
		WorkflowsConfig: []byte(`{"when":{"start":["start-old"],"stop":["stop-old"]},"manual":["manual-old"]}`),
		SourceType:      util.SourceTypeImage,
		Image:           pgtype.Text{String: "example/original:1", Valid: true},
		Active:          true,
	}
}

func persistentServerPatchPayload(existing db.PersistentServer) persistentServerWritePayload {
	return persistentServerWritePayload{
		Name:            existing.Name,
		Type:            existing.Type,
		MinMemory:       existing.MinMemory,
		MaxMemory:       existing.MaxMemory,
		MaxPlayers:      existing.MaxPlayers,
		Priority:        existing.Priority,
		Tags:            existing.Tags,
		Properties:      existing.Properties,
		ServerhostID:    existing.ServerhostID,
		WorkflowsConfig: existing.WorkflowsConfig,
		SourceType:      existing.SourceType,
		BlueprintID:     existing.BlueprintID,
		Image:           existing.Image,
		Active:          existing.Active,
	}
}

func optionalPatchUUID(value string) pgtype.UUID {
	if value == "" {
		return pgtype.UUID{}
	}
	return mustPatchCoreUUIDValue(value)
}

func mustPatchCoreUUIDValue(value string) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		panic(err)
	}
	return id
}
