//go:build integration

package web

import (
	"fmt"
	"net/http"
)

type patchServerGroupPersistedContract struct {
	name               string
	serverType         string
	minMemory          int32
	maxMemory          int32
	maxPlayers         int32
	priority           int32
	tags               []string
	properties         any
	deploymentStrategy string
	deployment         any
	scaling            any
	workflows          any
	sourceType         string
	blueprintID        *string
	image              *string
	active             bool
}

func patchServerGroupContractExpectation(
	name string,
	f patchServerGroupContractFixture,
) httpContractExpectation {
	if status, message, ok := patchServerGroupErrorContract(name); ok {
		return errorJSONContract(status, message)
	}

	fields := map[string]any{
		"server_group_id": f.serverGroupID,
		"updated_at":      "2030-04-05T06:07:08.009Z",
	}
	if !applyServerGroupScalarContract(name, fields) &&
		!applyServerGroupPropertiesContract(name, fields) &&
		!applyServerGroupConfigContract(name, fields, f) {
		panic(fmt.Sprintf("PATCH server-group case %q has no deliberate contract", name))
	}
	return successfulJSONContract(fields)
}

func patchServerGroupPersistedExpectation(
	name string,
	f patchServerGroupContractFixture,
) patchServerGroupPersistedContract {
	want := originalServerGroupPersistedContract()
	if name == "source_blueprint_null" {
		want = blueprintServerGroupPersistedContract(f)
	}

	return applyServerGroupPersistedOverride(name, f, want)
}

func applyServerGroupPersistedOverride(
	name string,
	f patchServerGroupContractFixture,
	want patchServerGroupPersistedContract,
) patchServerGroupPersistedContract {
	switch name {
	case "all_fields_present":
		want = allFieldsServerGroupPersistedContract()
	case "all_fields_omitted", "tags_null", "properties_empty", "properties_null",
		"deployment_null", "scaling_null", "workflows_null", "source_null", "source_empty":
	case "name_set":
		want.name = "renamed-group"
	case "type_set":
		want.serverType = "PROXY"
	case "min_memory_set":
		want.minMemory = 768
	case "max_memory_set":
		want.maxMemory = 1536
	case "max_players_set":
		want.maxPlayers = 64
	case "negative_priority_accepted":
		want.priority = -7
	case "tags_set":
		want.tags = []string{"updated", "ordered"}
	case "tags_empty":
		want.tags = []string{}
	case "properties_set":
		want.properties = map[string]any{"alpha": "updated", "keep": true, "new": jsonNumber(42)}
	case "properties_value_null":
		want.properties = map[string]any{"alpha": nil, "keep": true}
	case "deployment_set":
		want.deploymentStrategy = "spread"
		want.deployment = map[string]any{
			"strategy": "spread",
			"hosts":    []any{map[string]any{"name": "host-c", "priority": jsonNumber(3)}},
		}
	case "deployment_hosts_empty":
		want.deployment = map[string]any{"strategy": "replace", "hosts": []any{}}
	case "scaling_set":
		want.scaling = scalingContract(2, 5, "SLOTS", 7, 0.6, "11m", true)
	case "scaling_nested_empty":
		want.scaling = scalingContract(1, 3, "SERVERS", 10, 0.8, "", false)
	case "workflows_set":
		want.workflows = workflowsContract(
			[]any{"prepare"},
			[]any{"archive"},
			[]any{"snapshot"},
		)
	case "workflows_lists_empty":
		want.workflows = workflowsContract([]any{}, []any{}, []any{})
	case "workflows_empty":
		want.workflows = nilWorkflowsContract()
	case "source_image_set":
		want.image = contractString("example/new:3")
	case "source_image_empty":
		want.image = contractString("")
	case "source_blueprint_set":
		want.sourceType = "blueprint"
		want.blueprintID = contractString(f.blueprintID)
		want.image = nil
	case "source_blueprint_null":
	case "active_set":
		want.active = false
	default:
		panic(fmt.Sprintf("PATCH server-group case %q has no persisted-row contract", name))
	}
	return want
}

func allFieldsServerGroupPersistedContract() patchServerGroupPersistedContract {
	return patchServerGroupPersistedContract{
		name:               "all-fields",
		serverType:         "PROXY",
		minMemory:          768,
		maxMemory:          1536,
		maxPlayers:         64,
		priority:           17,
		tags:               []string{"edge", "proxy"},
		properties:         map[string]any{"alpha": "replaced", "keep": true, "new": true},
		deploymentStrategy: "whitelist",
		deployment: map[string]any{
			"strategy": "whitelist",
			"hosts":    []any{map[string]any{"name": "host-b", "priority": jsonNumber(2)}},
		},
		scaling:    scalingContract(1, 4, "SLOTS", 12, 0.75, "9m", true),
		workflows:  workflowsContract([]any{"boot"}, []any{"drain"}, []any{"backup"}),
		sourceType: "image",
		image:      contractString("example/all-fields:2"),
		active:     false,
	}
}

func originalServerGroupPersistedContract() patchServerGroupPersistedContract {
	return patchServerGroupPersistedContract{
		name:               "target-group",
		serverType:         "SERVER",
		minMemory:          512,
		maxMemory:          2048,
		maxPlayers:         20,
		priority:           5,
		tags:               []string{"original", "stable"},
		properties:         map[string]any{"alpha": "original", "keep": true},
		deploymentStrategy: "replace",
		deployment: map[string]any{
			"strategy": "replace",
			"hosts":    []any{map[string]any{"name": "host-a", "priority": jsonNumber(1)}},
		},
		scaling:    scalingContract(1, 3, "SERVERS", 10, 0.8, "3m", false),
		workflows:  workflowsContract([]any{"start-old"}, []any{"stop-old"}, []any{"manual-old"}),
		sourceType: "image",
		image:      contractString("example/original:1"),
		active:     true,
	}
}

func blueprintServerGroupPersistedContract(
	f patchServerGroupContractFixture,
) patchServerGroupPersistedContract {
	return patchServerGroupPersistedContract{
		name:               "blueprint-group",
		serverType:         "SERVER",
		minMemory:          1024,
		maxMemory:          2048,
		maxPlayers:         30,
		priority:           6,
		tags:               []string{"blueprint"},
		properties:         map[string]any{"kind": "blueprint"},
		deploymentStrategy: "replace",
		deployment:         map[string]any{"strategy": "replace", "hosts": []any{}},
		scaling:            scalingContract(0, 2, "SERVERS", 5, 0.5, "4m", false),
		workflows:          workflowsContract([]any{}, []any{}, []any{}),
		sourceType:         "blueprint",
		blueprintID:        contractString(f.blueprintID),
		active:             true,
	}
}

func scalingContract(
	minServers int,
	maxServers int,
	mode string,
	availableSlots int,
	playerThreshold float64,
	idleTime string,
	ignorePlayers bool,
) map[string]any {
	return map[string]any{
		"min_servers":      jsonNumber(minServers),
		"max_servers":      jsonNumber(maxServers),
		"scaling_mode":     mode,
		"available_slots":  jsonNumber(availableSlots),
		"player_threshold": playerThreshold,
		"scale_down": map[string]any{
			"idle_time":      idleTime,
			"ignore_players": ignorePlayers,
		},
	}
}

func workflowsContract(start, stop, manual []any) map[string]any {
	return map[string]any{
		"when": map[string]any{
			"start": start,
			"stop":  stop,
		},
		"manual": manual,
	}
}

func nilWorkflowsContract() map[string]any {
	return map[string]any{
		"when": map[string]any{
			"start": nil,
			"stop":  nil,
		},
		"manual": nil,
	}
}

func applyServerGroupScalarContract(name string, fields map[string]any) bool {
	switch name {
	case "all_fields_present":
		fields["name"] = "all-fields"
		fields["type"] = "PROXY"
		fields["min_memory"] = jsonNumber(768)
		fields["max_memory"] = jsonNumber(1536)
		fields["max_players"] = jsonNumber(64)
		fields["priority"] = jsonNumber(17)
		fields["tags"] = []any{"edge", "proxy"}
		fields["properties"] = map[string]any{"alpha": "replaced", "keep": true, "new": true}
		fields["deployment.strategy"] = "whitelist"
		fields["deployment.hosts"] = []any{map[string]any{"name": "host-b", "priority": jsonNumber(2)}}
		fields["scaling.min_servers"] = jsonNumber(1)
		fields["scaling.max_servers"] = jsonNumber(4)
		fields["scaling.scaling_mode"] = "SLOTS"
		fields["scaling.available_slots"] = jsonNumber(12)
		fields["scaling.player_threshold"] = 0.75
		fields["scaling.scale_down.idle_time"] = "9m"
		fields["scaling.scale_down.ignore_players"] = true
		fields["workflows.when.start"] = []any{"boot"}
		fields["workflows.when.stop"] = []any{"drain"}
		fields["workflows.manual"] = []any{"backup"}
		fields["source.type"] = "image"
		fields["source.image"] = "example/all-fields:2"
		fields["active"] = false
	case "all_fields_omitted":
		fields["name"] = "target-group"
		fields["type"] = "SERVER"
		fields["min_memory"] = jsonNumber(512)
		fields["max_memory"] = jsonNumber(2048)
		fields["max_players"] = jsonNumber(20)
		fields["priority"] = jsonNumber(5)
		fields["tags"] = []any{"original", "stable"}
		fields["properties"] = map[string]any{"alpha": "original", "keep": true}
		fields["deployment.strategy"] = "replace"
		fields["deployment.hosts"] = []any{map[string]any{"name": "host-a", "priority": jsonNumber(1)}}
		fields["scaling.min_servers"] = jsonNumber(1)
		fields["scaling.max_servers"] = jsonNumber(3)
		fields["scaling.scaling_mode"] = "SERVERS"
		fields["scaling.available_slots"] = jsonNumber(10)
		fields["scaling.player_threshold"] = 0.8
		fields["scaling.scale_down.idle_time"] = "3m"
		fields["scaling.scale_down.ignore_players"] = false
		fields["workflows.when.start"] = []any{"start-old"}
		fields["workflows.when.stop"] = []any{"stop-old"}
		fields["workflows.manual"] = []any{"manual-old"}
		fields["source.type"] = "image"
		fields["source.image"] = "example/original:1"
		fields["active"] = true
	case "name_set":
		fields["name"] = "renamed-group"
	case "type_set":
		fields["type"] = "PROXY"
	case "min_memory_set":
		fields["min_memory"] = jsonNumber(768)
	case "max_memory_set":
		fields["max_memory"] = jsonNumber(1536)
	case "max_players_set":
		fields["max_players"] = jsonNumber(64)
	case "negative_priority_accepted":
		fields["priority"] = jsonNumber(-7)
	case "tags_set":
		fields["tags"] = []any{"updated", "ordered"}
	case "tags_empty":
		fields["tags"] = []any{}
	case "tags_null":
		fields["tags"] = []any{"original", "stable"}
	default:
		return false
	}
	return true
}

func applyServerGroupPropertiesContract(name string, fields map[string]any) bool {
	switch name {
	case "properties_set":
		fields["properties.alpha"] = "updated"
		fields["properties.new"] = jsonNumber(42)
		fields["properties.keep"] = true
	case "properties_empty", "properties_null":
		fields["properties"] = map[string]any{"alpha": "original", "keep": true}
	case "properties_value_null":
		fields["properties"] = map[string]any{"alpha": nil, "keep": true}
	case "deployment_set":
		fields["deployment.strategy"] = "spread"
		fields["deployment.hosts"] = []any{map[string]any{"name": "host-c", "priority": jsonNumber(3)}}
	case "deployment_hosts_empty":
		fields["deployment.strategy"] = "replace"
		fields["deployment.hosts"] = []any{}
	case "deployment_null":
		fields["deployment.strategy"] = "replace"
		fields["deployment.hosts"] = []any{map[string]any{"name": "host-a", "priority": jsonNumber(1)}}
	default:
		return false
	}
	return true
}

func applyServerGroupConfigContract(
	name string,
	fields map[string]any,
	f patchServerGroupContractFixture,
) bool {
	switch name {
	case "scaling_set":
		fields["scaling.min_servers"] = jsonNumber(2)
		fields["scaling.max_servers"] = jsonNumber(5)
		fields["scaling.scaling_mode"] = "SLOTS"
		fields["scaling.available_slots"] = jsonNumber(7)
		fields["scaling.player_threshold"] = 0.6
		fields["scaling.scale_down.idle_time"] = "11m"
		fields["scaling.scale_down.ignore_players"] = true
	case "scaling_nested_empty":
		fields["scaling.scale_down.idle_time"] = ""
		fields["scaling.scale_down.ignore_players"] = false
	case "scaling_null":
		fields["scaling.min_servers"] = jsonNumber(1)
		fields["scaling.max_servers"] = jsonNumber(3)
		fields["scaling.scaling_mode"] = "SERVERS"
		fields["scaling.available_slots"] = jsonNumber(10)
		fields["scaling.player_threshold"] = 0.8
		fields["scaling.scale_down.idle_time"] = "3m"
		fields["scaling.scale_down.ignore_players"] = false
	case "workflows_set":
		fields["workflows.when.start"] = []any{"prepare"}
		fields["workflows.when.stop"] = []any{"archive"}
		fields["workflows.manual"] = []any{"snapshot"}
	case "workflows_lists_empty":
		fields["workflows.when.start"] = []any{}
		fields["workflows.when.stop"] = []any{}
		fields["workflows.manual"] = []any{}
	case "workflows_empty":
		fields["workflows.when.start"] = nil
		fields["workflows.when.stop"] = nil
		fields["workflows.manual"] = nil
	case "workflows_null":
		fields["workflows.when.start"] = []any{"start-old"}
		fields["workflows.when.stop"] = []any{"stop-old"}
		fields["workflows.manual"] = []any{"manual-old"}
	case "source_image_set":
		fields["source.type"] = "image"
		fields["source.image"] = "example/new:3"
	case "source_image_empty":
		fields["source.type"] = "image"
		fields["source.image"] = ""
	case "source_null", "source_empty":
		fields["source.type"] = "image"
		fields["source.image"] = "example/original:1"
	case "source_blueprint_set":
		fields["source.type"] = "blueprint"
		fields["source.blueprint"] = f.blueprintID
	case "source_blueprint_null":
		fields["server_group_id"] = f.blueprintGroupID
		fields["source.type"] = "blueprint"
		fields["source.blueprint"] = f.blueprintID
	case "active_set":
		fields["active"] = false
	default:
		return false
	}
	return true
}

var patchServerGroupErrorContracts = map[string]namedErrorContract{
	"body_required":                     {http.StatusBadRequest, "request body is required"},
	"malformed_json":                    {http.StatusBadRequest, "invalid JSON"},
	"invalid_field_type":                {http.StatusBadRequest, `invalid value for field "min_memory"`},
	"unknown_field":                     {http.StatusBadRequest, `unknown field "unknown"`},
	"multiple_json_objects":             {http.StatusBadRequest, "request body must contain a single JSON object"},
	"name_required":                     {http.StatusBadRequest, "Server group name is required"},
	"name_too_long":                     {http.StatusBadRequest, "Server group name must be 100 characters or less"},
	"name_invalid_characters":           {http.StatusBadRequest, "Server group name may only contain ASCII letters, numbers, underscores, and hyphens"},
	"name_conflict":                     {http.StatusConflict, "Server group with this name already exists"},
	"type_invalid":                      {http.StatusBadRequest, "Server group type must be either 'SERVER' or 'PROXY'"},
	"min_memory_not_positive":           {http.StatusBadRequest, "Min memory must be greater than 0"},
	"max_memory_not_positive":           {http.StatusBadRequest, "Max memory must be greater than 0"},
	"min_memory_greater_than_max":       {http.StatusBadRequest, "Min memory cannot be greater than max memory"},
	"max_players_not_positive":          {http.StatusBadRequest, "Max players must be greater than 0"},
	"properties_too_large":              {http.StatusBadRequest, "properties size exceeds maximum allowed size of 4096 bytes"},
	"deployment_strategy_required":      {http.StatusBadRequest, "Deployment strategy is required"},
	"scaling_min_servers_negative":      {http.StatusBadRequest, "Min servers cannot be negative"},
	"scaling_max_servers_not_positive":  {http.StatusBadRequest, "Max servers must be greater than 0"},
	"scaling_min_greater_than_max":      {http.StatusBadRequest, "Min servers cannot be greater than max servers"},
	"scaling_mode_invalid":              {http.StatusBadRequest, "Scaling mode must be either 'SLOTS' or 'SERVERS'"},
	"scaling_player_threshold_too_low":  {http.StatusBadRequest, "Player threshold must be between 0 and 1"},
	"scaling_player_threshold_too_high": {http.StatusBadRequest, "Player threshold must be between 0 and 1"},
	"source_type_invalid":               {http.StatusBadRequest, "Source type must be either 'blueprint' or 'image'"},
	"source_blueprint_id_invalid":       {http.StatusBadRequest, "Invalid blueprint ID format"},
	"source_blueprint_required":         {http.StatusBadRequest, "Blueprint ID is required when source type is 'blueprint'"},
	"source_blueprint_not_found":        {http.StatusNotFound, "Blueprint not found"},
	"source_image_required":             {http.StatusBadRequest, "Image is required when source type is 'image'"},
	"server_group_id_missing":           {http.StatusBadRequest, "Missing or invalid resource identifier"},
	"server_group_id_invalid":           {http.StatusBadRequest, "Missing or invalid resource identifier"},
	"server_group_not_found":            {http.StatusNotFound, "Server group not found"},
	"cross_network_server_group":        {http.StatusNotFound, "Server group not found"},
}

func patchServerGroupErrorContract(name string) (int, string, bool) {
	contract, ok := patchServerGroupErrorContracts[name]
	return contract.status, contract.message, ok
}
