package web

import (
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
)

func TestConvertServerGroupToResponse(t *testing.T) {
	serverGroup := validServerGroupMapperFixture()
	image := serverGroup.Image.String

	got, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToResponse(serverGroup)
	if err != nil {
		t.Fatalf("convert server group: %v", err)
	}

	want := models.CreateServerGroupResponse{
		ServerGroupID: "11111111-1111-1111-1111-111111111111",
		Name:          "lobby",
		Type:          "PROXY",
		MinMemory:     512,
		MaxMemory:     1536,
		MaxPlayers:    120,
		Priority:      37,
		Tags:          []string{"public", "fallback"},
		Properties:    expectedServerGroupProperties(),
		Deployment:    expectedDecodedServerGroupDeployment(),
		Scaling:       expectedServerGroupScaling(),
		Workflows:     expectedServerGroupWorkflows(),
		Source: models.SourceConfig{
			Type:  util.SourceTypeImage,
			Image: &image,
		},
		Active:    false,
		CreatedAt: "2026-07-30T10:34:56.123456789Z",
		UpdatedAt: "2026-07-31T07:08:09Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %#v, want %#v", got, want)
	}
}

func TestConvertServerGroupToUpdateResponse(t *testing.T) {
	serverGroup := validBlueprintServerGroupMapperFixture()
	blueprintID := serverGroup.BlueprintID.String()

	got, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToUpdateResponse(serverGroup)
	if err != nil {
		t.Fatalf("convert server group: %v", err)
	}

	want := models.UpdateServerGroupResponse{
		ServerGroupID: "11111111-1111-1111-1111-111111111111",
		Name:          "lobby",
		Type:          "PROXY",
		MinMemory:     512,
		MaxMemory:     1536,
		MaxPlayers:    120,
		Priority:      37,
		Tags:          []string{"public", "fallback"},
		Properties:    expectedServerGroupProperties(),
		Deployment:    expectedDecodedServerGroupDeployment(),
		Scaling:       expectedServerGroupScaling(),
		Workflows:     expectedServerGroupWorkflows(),
		Source: models.SourceConfig{
			Type:      util.SourceTypeBlueprint,
			Blueprint: &blueprintID,
		},
		Active:    false,
		CreatedAt: "2026-07-30T10:34:56.123456789Z",
		UpdatedAt: "2026-07-31T07:08:09Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %#v, want %#v", got, want)
	}
}

func TestConvertServerGroupToSummary(t *testing.T) {
	serverGroup := validServerGroupMapperFixture()
	image := serverGroup.Image.String

	got, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToSummary(serverGroup)
	if err != nil {
		t.Fatalf("convert server group: %v", err)
	}

	want := models.ServerGroupSummary{
		ServerGroupID: "11111111-1111-1111-1111-111111111111",
		Name:          "lobby",
		Type:          "PROXY",
		MinMemory:     512,
		MaxMemory:     1536,
		MaxPlayers:    120,
		Priority:      37,
		Tags:          []string{"public", "fallback"},
		Properties:    expectedServerGroupProperties(),
		Deployment:    expectedDecodedServerGroupDeployment(),
		Scaling:       expectedServerGroupScaling(),
		Workflows:     expectedServerGroupWorkflows(),
		Source: models.SourceConfig{
			Type:  util.SourceTypeImage,
			Image: &image,
		},
		Active:    false,
		Stats:     models.ServerGroupStats{},
		CreatedAt: "2026-07-30T10:34:56.123456789Z",
		UpdatedAt: "2026-07-31T07:08:09Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary = %#v, want %#v", got, want)
	}
}

func TestServerGroupResponseMappersMapSourceAndActive(t *testing.T) {
	type mappedSourceAndActive struct {
		source models.SourceConfig
		active bool
	}

	mappers := []struct {
		name    string
		convert func(db.ServerGroup) (mappedSourceAndActive, error)
	}{
		{
			name: "create response",
			convert: func(serverGroup db.ServerGroup) (mappedSourceAndActive, error) {
				response, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToResponse(serverGroup)
				return mappedSourceAndActive{source: response.Source, active: response.Active}, err
			},
		},
		{
			name: "update response",
			convert: func(serverGroup db.ServerGroup) (mappedSourceAndActive, error) {
				response, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToUpdateResponse(serverGroup)
				return mappedSourceAndActive{source: response.Source, active: response.Active}, err
			},
		},
		{
			name: "summary",
			convert: func(serverGroup db.ServerGroup) (mappedSourceAndActive, error) {
				response, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToSummary(serverGroup)
				return mappedSourceAndActive{source: response.Source, active: response.Active}, err
			},
		},
	}

	imageGroup := validServerGroupMapperFixture()
	image := imageGroup.Image.String
	blueprintGroup := validBlueprintServerGroupMapperFixture()
	blueprintID := blueprintGroup.BlueprintID.String()
	dualSourceGroup := validDualSourceServerGroupMapperFixture()
	dualBlueprintID := dualSourceGroup.BlueprintID.String()
	dualImage := dualSourceGroup.Image.String
	cases := []struct {
		name        string
		serverGroup db.ServerGroup
		want        mappedSourceAndActive
	}{
		{
			name:        "inactive image source",
			serverGroup: imageGroup,
			want: mappedSourceAndActive{
				source: models.SourceConfig{Type: util.SourceTypeImage, Image: &image},
				active: false,
			},
		},
		{
			name:        "inactive blueprint source",
			serverGroup: blueprintGroup,
			want: mappedSourceAndActive{
				source: models.SourceConfig{Type: util.SourceTypeBlueprint, Blueprint: &blueprintID},
				active: false,
			},
		},
		{
			name:        "active blueprint source with retained image",
			serverGroup: dualSourceGroup,
			want: mappedSourceAndActive{
				source: models.SourceConfig{
					Type:      util.SourceTypeBlueprint,
					Blueprint: &dualBlueprintID,
					Image:     &dualImage,
				},
				active: true,
			},
		},
	}

	for _, mapper := range mappers {
		t.Run(mapper.name, func(t *testing.T) {
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					got, err := mapper.convert(test.serverGroup)
					if err != nil {
						t.Fatalf("convert server group: %v", err)
					}
					if !reflect.DeepEqual(got, test.want) {
						t.Fatalf("source and active = %#v, want %#v", got, test.want)
					}
				})
			}
		})
	}
}

func TestConvertServerGroupToSummaryRejectsStoredPropertiesThatAreNotAnObject(t *testing.T) {
	serverGroup := validServerGroupMapperFixture()
	serverGroup.Properties = []byte(`[]`)

	if _, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToSummary(serverGroup); err == nil {
		t.Fatal("error = nil, want incompatible JSON shape error")
	}
}

func TestConvertServerGroupToProtoConfigMapsPriority(t *testing.T) {
	tests := []struct {
		name     string
		priority int32
	}{
		{name: "zero remains present", priority: 0},
		{name: "nonzero maps exactly", priority: 37},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			serverGroup := validServerGroupMapperFixture()
			serverGroup.Priority = test.priority

			config, err := (&HTTPNetworkScopedRequest{}).convertServerGroupToProtoConfig(serverGroup)
			if err != nil {
				t.Fatalf("convert server group: %v", err)
			}
			if config.BaseConfig.Priority == nil {
				t.Fatal("priority is absent, want present")
			}
			if got := *config.BaseConfig.Priority; got != test.priority {
				t.Fatalf("priority = %d, want %d", got, test.priority)
			}
		})
	}
}

func validServerGroupMapperFixture() db.ServerGroup {
	location := time.FixedZone("UTC+2", 2*60*60)

	return db.ServerGroup{
		ID: pgtype.UUID{
			Bytes: [16]byte{
				0x11, 0x11, 0x11, 0x11,
				0x11, 0x11,
				0x11, 0x11,
				0x11, 0x11,
				0x11, 0x11, 0x11, 0x11, 0x11, 0x11,
			},
			Valid: true,
		},
		McNetworkID: pgtype.UUID{
			Bytes: [16]byte{
				0x22, 0x22, 0x22, 0x22,
				0x22, 0x22,
				0x22, 0x22,
				0x22, 0x22,
				0x22, 0x22, 0x22, 0x22, 0x22, 0x22,
			},
			Valid: true,
		},
		Name:               "lobby",
		Type:               "PROXY",
		MinMemory:          512,
		MaxMemory:          1536,
		MaxPlayers:         120,
		Priority:           37,
		Tags:               []string{"public", "fallback"},
		Properties:         []byte(`{"motd":"Welcome","online-mode":true,"view-distance":12,"nested":{"enabled":false}}`),
		DeploymentStrategy: "blacklist",
		DeploymentConfig:   []byte(`{"strategy":"whitelist","hosts":[{"name":"edge-a","priority":7},{"name":"edge-b","priority":-2}]}`),
		ScalingConfig:      []byte(`{"min_servers":1,"max_servers":4,"scaling_mode":"SLOTS","available_slots":18,"player_threshold":0.75,"scale_down":{"idle_time":"90s","ignore_players":true}}`),
		WorkflowsConfig:    []byte(`{"when":{"start":["prepare","announce"],"stop":["archive"]},"manual":["backup"]}`),
		SourceType:         util.SourceTypeImage,
		Image: pgtype.Text{
			String: "ghcr.io/simplecloud/proxy:2026.07",
			Valid:  true,
		},
		CreatedAt: pgtype.Timestamptz{
			Time:  time.Date(2026, 7, 30, 12, 34, 56, 123456789, location),
			Valid: true,
		},
		UpdatedAt: pgtype.Timestamptz{
			Time:  time.Date(2026, 7, 31, 9, 8, 9, 0, location),
			Valid: true,
		},
		Active: false,
	}
}

func validBlueprintServerGroupMapperFixture() db.ServerGroup {
	serverGroup := validServerGroupMapperFixture()
	serverGroup.SourceType = util.SourceTypeBlueprint
	serverGroup.BlueprintID = pgtype.UUID{
		Bytes: [16]byte{
			0x33, 0x33, 0x33, 0x33,
			0x33, 0x33,
			0x33, 0x33,
			0x33, 0x33,
			0x33, 0x33, 0x33, 0x33, 0x33, 0x33,
		},
		Valid: true,
	}
	serverGroup.Image = pgtype.Text{}
	return serverGroup
}

func validDualSourceServerGroupMapperFixture() db.ServerGroup {
	serverGroup := validBlueprintServerGroupMapperFixture()
	serverGroup.Image = pgtype.Text{
		String: "ghcr.io/simplecloud/retained-image:2026.06",
		Valid:  true,
	}
	serverGroup.Active = true
	return serverGroup
}

func expectedServerGroupProperties() map[string]interface{} {
	return map[string]interface{}{
		"motd":          "Welcome",
		"online-mode":   true,
		"view-distance": float64(12),
		"nested": map[string]interface{}{
			"enabled": false,
		},
	}
}

func expectedDecodedServerGroupDeployment() models.DeploymentConfig {
	return models.DeploymentConfig{
		Strategy: "whitelist",
		Hosts: []models.DeploymentHost{
			{Name: "edge-a", Priority: 7},
			{Name: "edge-b", Priority: -2},
		},
	}
}

func expectedServerGroupScaling() models.ScalingConfig {
	return models.ScalingConfig{
		MinServers:      1,
		MaxServers:      4,
		ScalingMode:     models.ScalingModeSlots,
		AvailableSlots:  18,
		PlayerThreshold: 0.75,
		ScaleDown: models.ScaleDownConfig{
			IdleTime:      "90s",
			IgnorePlayers: true,
		},
	}
}

func expectedServerGroupWorkflows() models.WorkflowsConfig {
	return models.WorkflowsConfig{
		When: models.WorkflowWhen{
			Start: []string{"prepare", "announce"},
			Stop:  []string{"archive"},
		},
		Manual: []string{"backup"},
	}
}
