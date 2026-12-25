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

const serverGroupPatchBlueprintID = "30000000-0000-0000-0000-000000000011"

type serverGroupPatchMergeTest struct {
	name     string
	req      models.PatchServerGroupRequest
	change   func(*serverGroupWritePayload)
	wantLoad string
}

var serverGroupPatchMergeTests = []serverGroupPatchMergeTest{
	{name: "all fields omitted"},
	{name: "name set", req: models.PatchServerGroupRequest{Name: patchString("renamed")}, change: func(p *serverGroupWritePayload) {
		p.Name = "renamed"
	}},
	{name: "unchanged name accepted", req: models.PatchServerGroupRequest{Name: patchString("target-group")}},
	{name: "type set", req: models.PatchServerGroupRequest{Type: patchString("PROXY")}, change: func(p *serverGroupWritePayload) {
		p.Type = "PROXY"
	}},
	{name: "min memory set", req: models.PatchServerGroupRequest{MinMemory: patchInt(768)}, change: func(p *serverGroupWritePayload) {
		p.MinMemory = 768
	}},
	{name: "max memory set", req: models.PatchServerGroupRequest{MaxMemory: patchInt(1536)}, change: func(p *serverGroupWritePayload) {
		p.MaxMemory = 1536
	}},
	{name: "max players set", req: models.PatchServerGroupRequest{MaxPlayers: patchInt(64)}, change: func(p *serverGroupWritePayload) {
		p.MaxPlayers = 64
	}},
	{name: "negative priority accepted", req: models.PatchServerGroupRequest{Priority: patchInt(-7)}, change: func(p *serverGroupWritePayload) {
		p.Priority = -7
	}},
	{name: "tags set", req: models.PatchServerGroupRequest{Tags: []string{"updated", "ordered"}}, change: func(p *serverGroupWritePayload) {
		p.Tags = []string{"updated", "ordered"}
	}},
	{name: "tags empty clears", req: models.PatchServerGroupRequest{Tags: []string{}}, change: func(p *serverGroupWritePayload) {
		p.Tags = []string{}
	}},
	{name: "properties merge", req: models.PatchServerGroupRequest{Properties: map[string]interface{}{"alpha": "updated", "new": 42}}, change: func(p *serverGroupWritePayload) {
		p.Properties = []byte(`{"alpha":"updated","keep":true,"new":42}`)
	}},
	{name: "properties empty preserves values", req: models.PatchServerGroupRequest{Properties: map[string]interface{}{}}, change: func(p *serverGroupWritePayload) {
		p.Properties = []byte(`{"alpha":"original","keep":true}`)
	}},
	{name: "property null overwrites value", req: models.PatchServerGroupRequest{Properties: map[string]interface{}{"alpha": nil}}, change: func(p *serverGroupWritePayload) {
		p.Properties = []byte(`{"alpha":null,"keep":true}`)
	}},
	{name: "deployment set", req: models.PatchServerGroupRequest{Deployment: &models.DeploymentConfig{
		Strategy: "spread",
		Hosts:    []models.DeploymentHost{{Name: "host-b", Priority: 2}},
	}}, change: func(p *serverGroupWritePayload) {
		p.DeploymentStrategy = "spread"
		p.DeploymentConfig = []byte(`{"strategy":"spread","hosts":[{"name":"host-b","priority":2}]}`)
	}},
	{name: "deployment hosts empty", req: models.PatchServerGroupRequest{Deployment: &models.DeploymentConfig{
		Strategy: "replace",
		Hosts:    []models.DeploymentHost{},
	}}, change: func(p *serverGroupWritePayload) {
		p.DeploymentConfig = []byte(`{"strategy":"replace","hosts":[]}`)
	}},
	{name: "scaling set", req: models.PatchServerGroupRequest{Scaling: &models.ScalingConfig{
		MinServers: 2, MaxServers: 5, ScalingMode: models.ScalingModeSlots,
		AvailableSlots: 7, PlayerThreshold: 0.6,
		ScaleDown: models.ScaleDownConfig{IdleTime: "11m", IgnorePlayers: true},
	}}, change: func(p *serverGroupWritePayload) {
		p.ScalingConfig = []byte(`{"min_servers":2,"max_servers":5,"scaling_mode":"SLOTS","available_slots":7,"player_threshold":0.6,"scale_down":{"idle_time":"11m","ignore_players":true}}`)
	}},
	{name: "empty scale down accepted", req: models.PatchServerGroupRequest{Scaling: &models.ScalingConfig{
		MinServers: 1, MaxServers: 3, ScalingMode: models.ScalingModeServers,
		AvailableSlots: 10, PlayerThreshold: 0.8,
	}}, change: func(p *serverGroupWritePayload) {
		p.ScalingConfig = []byte(`{"min_servers":1,"max_servers":3,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"","ignore_players":false}}`)
	}},
	{name: "workflows set", req: models.PatchServerGroupRequest{Workflows: &models.WorkflowsConfig{
		When:   models.WorkflowWhen{Start: []string{"prepare"}, Stop: []string{"archive"}},
		Manual: []string{"snapshot"},
	}}, change: func(p *serverGroupWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":["prepare"],"stop":["archive"]},"manual":["snapshot"]}`)
	}},
	{name: "workflow nil lists preserved", req: models.PatchServerGroupRequest{Workflows: &models.WorkflowsConfig{}}, change: func(p *serverGroupWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":null,"stop":null},"manual":null}`)
	}},
	{name: "workflow empty lists preserved", req: models.PatchServerGroupRequest{Workflows: &models.WorkflowsConfig{
		When:   models.WorkflowWhen{Start: []string{}, Stop: []string{}},
		Manual: []string{},
	}}, change: func(p *serverGroupWritePayload) {
		p.WorkflowsConfig = []byte(`{"when":{"start":[],"stop":[]},"manual":[]}`)
	}},
	{name: "source image set", req: models.PatchServerGroupRequest{Source: &models.SourceConfig{
		Type: "image", Image: patchString("example/new:2"),
	}}, change: func(p *serverGroupWritePayload) {
		p.Image = pgtype.Text{String: "example/new:2", Valid: true}
	}},
	{name: "empty image accepted", req: models.PatchServerGroupRequest{Source: &models.SourceConfig{
		Type: "image", Image: patchString(""),
	}}, change: func(p *serverGroupWritePayload) {
		p.Image = pgtype.Text{String: "", Valid: true}
	}},
	{name: "empty source preserves source fallback", req: models.PatchServerGroupRequest{Source: &models.SourceConfig{}}},
	{name: "blueprint source set", req: models.PatchServerGroupRequest{Source: &models.SourceConfig{
		Type: "blueprint", Blueprint: patchString(serverGroupPatchBlueprintID),
	}}, wantLoad: serverGroupPatchBlueprintID, change: func(p *serverGroupWritePayload) {
		p.SourceType = util.SourceTypeBlueprint
		p.Image = pgtype.Text{}
	}},
	{name: "active false set", req: models.PatchServerGroupRequest{Active: patchBool(false)}, change: func(p *serverGroupWritePayload) {
		p.Active = false
	}},
}

func TestBuildServerGroupPatchDecisionMergesEachField(t *testing.T) {
	existing := serverGroupPatchExisting(t)
	for _, test := range serverGroupPatchMergeTests {
		t.Run(test.name, func(t *testing.T) {
			want := serverGroupPatchPayload(existing)
			if test.change != nil {
				test.change(&want)
			}
			var wantLoad pgtype.UUID
			if test.wantLoad != "" {
				wantLoad = mustPatchCoreUUID(t, test.wantLoad)
				want.BlueprintID = wantLoad
			}

			decision, err := buildServerGroupPatchDecision(existing, test.req)
			require.NoError(t, err, "pure patch decision should accept the characterized field value")
			assert.Equal(t, wantLoad, decision.blueprintIDToLoad, "decision should request only explicitly supplied blueprint loads")
			got, err := decision.complete()
			require.NoError(t, err, "pure patch completion should accept the characterized field value")
			assert.Equal(t, want, *got, "computed write payload should preserve exact PATCH merge semantics")
		})
	}
}

func TestPatchServerGroupPropertiesPreserveNilEmptyAndNull(t *testing.T) {
	tests := []struct {
		name      string
		existing  []byte
		requested map[string]interface{}
		want      []byte
	}{
		{name: "nil existing omitted", existing: nil, requested: nil, want: nil},
		{name: "empty existing omitted", existing: []byte{}, requested: nil, want: []byte{}},
		{name: "JSON null existing omitted", existing: []byte(`null`), requested: nil, want: []byte(`null`)},
		{name: "empty object existing omitted", existing: []byte(`{}`), requested: nil, want: []byte(`{}`)},
		{name: "empty patch against no bytes becomes object", existing: []byte{}, requested: map[string]interface{}{}, want: []byte(`{}`)},
		{name: "empty patch against JSON null remains null", existing: []byte(`null`), requested: map[string]interface{}{}, want: []byte(`null`)},
		{name: "property null is retained", existing: []byte(`{"key":"value"}`), requested: map[string]interface{}{"key": nil}, want: []byte(`{"key":null}`)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := patchServerGroupProperties(test.existing, test.requested)
			require.NoError(t, err, "property merge should preserve the characterized nil/empty/null case")
			assert.Equal(t, test.want, got, "property bytes should retain nil/empty/null distinctions")
		})
	}
}

func TestPatchServerGroupNullBlueprintPreservesExistingBlueprint(t *testing.T) {
	existing := serverGroupPatchExisting(t)
	existing.SourceType = util.SourceTypeBlueprint
	existing.BlueprintID = mustPatchCoreUUID(t, "30000000-0000-0000-0000-000000000011")
	existing.Image = pgtype.Text{}
	req := models.PatchServerGroupRequest{Source: &models.SourceConfig{
		Type:      util.SourceTypeBlueprint,
		Blueprint: nil,
	}}

	decision, err := buildServerGroupPatchDecision(existing, req)
	require.NoError(t, err, "null blueprint should fall back to the existing blueprint")
	assert.False(t, decision.blueprintIDToLoad.Valid, "preserved blueprint should not be loaded again")
	got, err := decision.complete()
	require.NoError(t, err, "existing blueprint should satisfy the required source field")
	assert.Equal(t, existing.BlueprintID, got.BlueprintID, "null blueprint should preserve the existing ID")
}

func serverGroupPatchExisting(t *testing.T) db.ServerGroup {
	t.Helper()
	return db.ServerGroup{
		Name:               "target-group",
		Type:               "SERVER",
		MinMemory:          512,
		MaxMemory:          2048,
		MaxPlayers:         20,
		Priority:           5,
		Tags:               []string{"original", "stable"},
		Properties:         []byte(`{"alpha":"original","keep":true}`),
		DeploymentStrategy: "column-value-is-not-used",
		DeploymentConfig:   []byte(`{"strategy":"replace","hosts":[{"name":"host-a","priority":1}]}`),
		ScalingConfig:      []byte(`{"min_servers":1,"max_servers":3,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}`),
		WorkflowsConfig:    []byte(`{"when":{"start":["start-old"],"stop":["stop-old"]},"manual":["manual-old"]}`),
		SourceType:         util.SourceTypeImage,
		Image:              pgtype.Text{String: "example/original:1", Valid: true},
		Active:             true,
	}
}

func serverGroupPatchPayload(existing db.ServerGroup) serverGroupWritePayload {
	return serverGroupWritePayload{
		Name:               existing.Name,
		Type:               existing.Type,
		MinMemory:          existing.MinMemory,
		MaxMemory:          existing.MaxMemory,
		MaxPlayers:         existing.MaxPlayers,
		Priority:           existing.Priority,
		Tags:               existing.Tags,
		Properties:         existing.Properties,
		DeploymentStrategy: "replace",
		DeploymentConfig:   existing.DeploymentConfig,
		ScalingConfig:      existing.ScalingConfig,
		WorkflowsConfig:    existing.WorkflowsConfig,
		SourceType:         existing.SourceType,
		Image:              existing.Image,
		Active:             existing.Active,
	}
}

func mustPatchCoreUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	require.NoError(t, id.Scan(value), "test UUID must be valid")
	return id
}

func patchString(value string) *string { return &value }
func patchInt(value int) *int          { return &value }
func patchBool(value bool) *bool       { return &value }
