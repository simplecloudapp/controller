package web

import (
	"reflect"
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
)

func TestValidateServerGroupWriteInputPreservesValidationPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*serverGroupWriteInput)
		message string
	}{
		{
			name: "identity before capacity",
			change: func(input *serverGroupWriteInput) {
				input.Name = ""
				input.Type = ""
			},
			message: "Server group name is required",
		},
		{
			name: "type required before source",
			change: func(input *serverGroupWriteInput) {
				input.Type = ""
				input.Source.Type = ""
			},
			message: "Server group type is required",
		},
		{
			name: "minimum memory before maximum memory",
			change: func(input *serverGroupWriteInput) {
				input.MinMemory = 0
				input.MaxMemory = 0
			},
			message: "Min memory must be greater than 0",
		},
		{
			name: "deployment before source",
			change: func(input *serverGroupWriteInput) {
				input.Deployment.Strategy = ""
				input.Source.Type = ""
			},
			message: "Deployment strategy is required",
		},
		{
			name: "source required before scaling",
			change: func(input *serverGroupWriteInput) {
				input.Source.Type = ""
				input.Scaling.MinServers = -1
			},
			message: "Source type is required",
		},
		{
			name: "blueprint value before source type validity",
			change: func(input *serverGroupWriteInput) {
				input.Source = models.SourceConfig{Type: util.SourceTypeBlueprint}
			},
			message: "Blueprint ID is required when source type is 'blueprint'",
		},
		{
			name: "image value before scaling",
			change: func(input *serverGroupWriteInput) {
				input.Source = models.SourceConfig{Type: util.SourceTypeImage}
				input.Scaling.MinServers = -1
			},
			message: "Image is required when source type is 'image'",
		},
		{
			name: "minimum servers before maximum servers",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MinServers = -1
				input.Scaling.MaxServers = 0
			},
			message: "Min servers cannot be negative",
		},
		{
			name: "maximum servers before range",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MinServers = 2
				input.Scaling.MaxServers = 0
			},
			message: "Max servers must be greater than 0",
		},
		{
			name: "maximum servers above limit",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MaxServers = models.MaxServerGroupServers + 1
			},
			message: "Max servers cannot be greater than 1000",
		},
		{
			name: "maximum servers limit before range",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MinServers = 1_000_000_000_000_000
				input.Scaling.MaxServers = 1_000_000_000_000_000
			},
			message: "Max servers cannot be greater than 1000",
		},
		{
			name: "minimum servers above limit via range",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MinServers = models.MaxServerGroupServers + 1
				input.Scaling.MaxServers = models.MaxServerGroupServers
			},
			message: "Min servers cannot be greater than max servers",
		},
		{
			name: "available slots above limit",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.AvailableSlots = models.MaxServerGroupAvailableSlots + 1
			},
			message: "Available slots cannot be greater than 1000000",
		},
		{
			name: "range before mode",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.MinServers = 2
				input.Scaling.MaxServers = 1
				input.Scaling.ScalingMode = ""
			},
			message: "Min servers cannot be greater than max servers",
		},
		{
			name: "mode before threshold",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.ScalingMode = ""
				input.Scaling.PlayerThreshold = 0
			},
			message: "Scaling mode must be either 'SLOTS' or 'SERVERS'",
		},
		{
			name: "threshold last",
			change: func(input *serverGroupWriteInput) {
				input.Scaling.PlayerThreshold = 1.1
			},
			message: "Player threshold must be between 0 and 1",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validServerGroupWriteInput()
			test.change(&input)
			if message := validateServerGroupWriteInput(input); message != test.message {
				t.Fatalf("message = %q, want %q", message, test.message)
			}
		})
	}
}

func TestPlanServerGroupListAccess(t *testing.T) {
	const allowedID = "550e8400-e29b-41d4-a716-446655440000"
	tests := []struct {
		name      string
		filter    auth.ResourceFilter
		wantIDs   []pgtype.UUID
		wantEmpty bool
		wantErr   bool
	}{
		{
			name:   "allow all ignores scoped IDs",
			filter: auth.ResourceFilter{AllowAll: true, AllowedIDs: []string{"invalid"}},
		},
		{
			name:      "empty scope has no access",
			filter:    auth.ResourceFilter{},
			wantIDs:   []pgtype.UUID{},
			wantEmpty: true,
		},
		{
			name:    "malformed scope fails planning",
			filter:  auth.ResourceFilter{AllowedIDs: []string{"invalid"}},
			wantErr: true,
		},
		{
			name:    "valid scope retains order",
			filter:  auth.ResourceFilter{AllowedIDs: []string{allowedID}},
			wantIDs: []pgtype.UUID{serverGroupCoreUUID(t, allowedID)},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ids, empty, err := planServerGroupListAccess(test.filter)
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, test.wantErr)
			}
			if empty != test.wantEmpty {
				t.Fatalf("empty = %v, want %v", empty, test.wantEmpty)
			}
			if !reflect.DeepEqual(ids, test.wantIDs) {
				t.Fatalf("IDs = %#v, want %#v", ids, test.wantIDs)
			}
		})
	}
}

func TestBuildServerGroupListParamsPreservesFiltersAndPagination(t *testing.T) {
	serverGroupID := serverGroupCoreUUID(t, "550e8400-e29b-41d4-a716-446655440000")
	blueprintID := serverGroupCoreUUID(t, "e7b18452-5a54-4f58-820e-f7afb6bde853")
	allowedID := serverGroupCoreUUID(t, "3f51fdb7-8350-4f44-bb50-95f30ea962dc")
	filters := serverGroupListFilters{
		ServerGroupIDs: []pgtype.UUID{serverGroupID},
		Names:          []string{"lobby"},
		Types:          []string{"SERVER"},
		Tags:           []string{"public"},
		Active:         true,
		ActiveSet:      true,
		SourceTypes:    []string{util.SourceTypeBlueprint},
		BlueprintIDs:   []pgtype.UUID{blueprintID},
		Pagination:     listPagination{Enabled: true, Limit: 25, Offset: 50},
	}

	got := buildServerGroupListParams(filters, false, []pgtype.UUID{allowedID})
	want := db.ListServerGroupsWithFiltersParams{
		ServerGroupIds: filters.ServerGroupIDs,
		Names:          filters.Names,
		Types:          filters.Types,
		Tags:           filters.Tags,
		ActiveSet:      filters.ActiveSet,
		Active:         filters.Active,
		SourceTypes:    filters.SourceTypes,
		BlueprintIds:   filters.BlueprintIDs,
		AllowAll:       false,
		AllowedIds:     []pgtype.UUID{allowedID},
		LimitEnabled:   true,
		PageLimit:      25,
		PageOffset:     50,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("params = %#v, want %#v", got, want)
	}
}

func TestServerGroupProtoEnumMappings(t *testing.T) {
	deployments := map[string]pb.DeploymentStrategy{
		"whitelist": pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST,
		"blacklist": pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_BLACKLIST,
		"other":     pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED,
	}
	for input, want := range deployments {
		if got := mapServerGroupDeploymentStrategy(input); got != want {
			t.Errorf("deployment %q = %v, want %v", input, got, want)
		}
	}

	scalingModes := map[models.ScalingMode]pb.ScalingMode{
		models.ScalingModeSlots:     pb.ScalingMode_SCALING_MODE_SLOTS,
		models.ScalingModeServers:   pb.ScalingMode_SCALING_MODE_SERVER,
		models.ScalingMode("other"): pb.ScalingMode_SCALING_MODE_UNSPECIFIED,
	}
	for input, want := range scalingModes {
		if got := mapServerGroupScalingMode(input); got != want {
			t.Errorf("scaling mode %q = %v, want %v", input, got, want)
		}
	}

	serverTypes := map[string]pb.ServerType{
		"SERVER": pb.ServerType_SERVER_TYPE_SERVER,
		"PROXY":  pb.ServerType_SERVER_TYPE_PROXY,
		"other":  pb.ServerType_SERVER_TYPE_UNSPECIFIED,
	}
	for input, want := range serverTypes {
		if got := mapServerGroupType(input); got != want {
			t.Errorf("server type %q = %v, want %v", input, got, want)
		}
	}
}

func TestMapServerGroupSourceRequiresMatchingValidValue(t *testing.T) {
	blueprintID := serverGroupCoreUUID(t, "550e8400-e29b-41d4-a716-446655440000")
	tests := []struct {
		name       string
		group      db.ServerGroup
		sourceType pb.SourceType
		sourceKind interface{}
	}{
		{
			name: "valid blueprint",
			group: db.ServerGroup{
				SourceType:  util.SourceTypeBlueprint,
				BlueprintID: blueprintID,
			},
			sourceType: pb.SourceType_SOURCE_TYPE_BLUEPRINT,
			sourceKind: &pb.SourceConfig_Blueprint{},
		},
		{
			name: "valid image",
			group: db.ServerGroup{
				SourceType: util.SourceTypeImage,
				Image:      pgtype.Text{String: "example/image:latest", Valid: true},
			},
			sourceType: pb.SourceType_SOURCE_TYPE_IMAGE,
			sourceKind: &pb.SourceConfig_Image{},
		},
		{
			name:       "blueprint without ID is unspecified",
			group:      db.ServerGroup{SourceType: util.SourceTypeBlueprint},
			sourceType: pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
		},
		{
			name:       "image without value is unspecified",
			group:      db.ServerGroup{SourceType: util.SourceTypeImage},
			sourceType: pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
		},
		{
			name:       "unknown source is unspecified",
			group:      db.ServerGroup{SourceType: "unknown"},
			sourceType: pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := mapServerGroupSource(test.group)
			if got.SourceType != test.sourceType {
				t.Fatalf("source type = %v, want %v", got.SourceType, test.sourceType)
			}
			if test.sourceKind == nil {
				if got.Source != nil {
					t.Fatalf("source = %#v, want nil", got.Source)
				}
				return
			}
			if reflect.TypeOf(got.Source) != reflect.TypeOf(test.sourceKind) {
				t.Fatalf("source kind = %T, want %T", got.Source, test.sourceKind)
			}
		})
	}
}

func TestServerGroupProtoConfigDecodeErrorPolicy(t *testing.T) {
	tests := []struct {
		name      string
		group     db.ServerGroup
		wantError bool
	}{
		{
			name: "invalid properties and workflows use defaults",
			group: db.ServerGroup{
				Properties:       []byte("{"),
				DeploymentConfig: []byte("{}"),
				WorkflowsConfig:  []byte("{"),
				ScalingConfig:    []byte("{}"),
			},
		},
		{
			name: "invalid deployment fails",
			group: db.ServerGroup{
				Properties:       []byte("{}"),
				DeploymentConfig: []byte("{"),
				WorkflowsConfig:  []byte("{}"),
				ScalingConfig:    []byte("{}"),
			},
			wantError: true,
		},
		{
			name: "invalid scaling fails",
			group: db.ServerGroup{
				Properties:       []byte("{}"),
				DeploymentConfig: []byte("{}"),
				WorkflowsConfig:  []byte("{}"),
				ScalingConfig:    []byte("{"),
			},
			wantError: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decoded, err := decodeServerGroupProtoConfigs(test.group)
			if (err != nil) != test.wantError {
				t.Fatalf("error = %v, wantError %v", err, test.wantError)
			}
			if err == nil && decoded.properties == nil {
				t.Fatal("properties default is nil")
			}
		})
	}
}

func TestMapServerGroupPropertiesPreservesStringJSONAndMarshalFallback(t *testing.T) {
	got := mapServerGroupProperties(map[string]interface{}{
		"string": "plain",
		"number": float64(42),
		"object": map[string]interface{}{"enabled": true},
		"bad":    func() {},
	})
	want := map[string]string{
		"string": "plain",
		"number": "42",
		"object": `{"enabled":true}`,
		"bad":    "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("properties = %#v, want %#v", got, want)
	}
}

func validServerGroupWriteInput() serverGroupWriteInput {
	image := "example/image:latest"
	return serverGroupWriteInput{
		Name:       "lobby",
		Type:       "SERVER",
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 20,
		Deployment: models.DeploymentConfig{Strategy: "whitelist"},
		Scaling: models.ScalingConfig{
			MinServers:      0,
			MaxServers:      1,
			ScalingMode:     models.ScalingModeServers,
			PlayerThreshold: 0.8,
		},
		Source: models.SourceConfig{
			Type:  util.SourceTypeImage,
			Image: &image,
		},
	}
}

func serverGroupCoreUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		t.Fatalf("scan UUID %q: %v", value, err)
	}
	return id
}
