//go:build integration

package web

import (
	"fmt"
	"net/http"
)

type patchPersistentServerPersistedContract struct {
	name         string
	serverType   string
	minMemory    int32
	maxMemory    int32
	maxPlayers   int32
	priority     int32
	tags         []string
	properties   any
	serverhostID *string
	workflows    any
	sourceType   string
	blueprintID  *string
	image        *string
	active       bool
}

func patchPersistentServerContractExpectation(
	name string,
	f patchPersistentServerContractFixture,
) httpContractExpectation {
	if status, message, ok := patchPersistentServerErrorContract(name); ok {
		return errorJSONContract(status, message)
	}

	fields := map[string]any{
		"persistent_server_id": f.persistentServerID,
		"updated_at":           "2031-05-06T07:08:09.01Z",
		"player_count":         jsonNumber(0),
	}
	if !applyPersistentServerScalarContract(name, fields, f) &&
		!applyPersistentServerPropertiesContract(name, fields, f) &&
		!applyPersistentServerSourceContract(name, fields, f) {
		panic(fmt.Sprintf("PATCH persistent-server case %q has no deliberate contract", name))
	}
	return successfulJSONContract(fields)
}

func patchPersistentServerPersistedExpectation(
	name string,
	f patchPersistentServerContractFixture,
) patchPersistentServerPersistedContract {
	want := originalPersistentServerPersistedContract(f)
	return applyPersistentServerPersistedOverride(name, f, want)
}

func originalPersistentServerPersistedContract(
	f patchPersistentServerContractFixture,
) patchPersistentServerPersistedContract {
	return patchPersistentServerPersistedContract{
		name:         "target-persistent",
		serverType:   "SERVER",
		minMemory:    512,
		maxMemory:    2048,
		maxPlayers:   20,
		priority:     5,
		tags:         []string{"original", "stable"},
		properties:   map[string]any{"alpha": "original", "keep": true},
		serverhostID: contractString(f.serverhostAID),
		workflows:    workflowsContract([]any{"start-old"}, []any{"stop-old"}, []any{"manual-old"}),
		sourceType:   "image",
		image:        contractString("example/original:1"),
		active:       true,
	}
}

func applyPersistentServerPersistedOverride(
	name string,
	f patchPersistentServerContractFixture,
	want patchPersistentServerPersistedContract,
) patchPersistentServerPersistedContract {
	switch name {
	case "all_fields_present":
		want = allFieldsPersistentServerPersistedContract(f)
	case "all_fields_omitted", "all_fields_null", "tags_null", "properties_empty",
		"properties_null", "serverhost_null", "workflows_null", "source_image_null",
		"source_null", "source_empty":
	case "name_set":
		want.name = "renamed-persistent"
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
	case "serverhost_set":
		want.serverhostID = contractString(f.serverhostBID)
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
	case "active_set":
		want.active = false
	default:
		panic(fmt.Sprintf("PATCH persistent-server case %q has no persisted-row contract", name))
	}
	return want
}

func allFieldsPersistentServerPersistedContract(
	f patchPersistentServerContractFixture,
) patchPersistentServerPersistedContract {
	return patchPersistentServerPersistedContract{
		name:         "all-fields",
		serverType:   "PROXY",
		minMemory:    768,
		maxMemory:    1536,
		maxPlayers:   64,
		priority:     17,
		tags:         []string{"edge", "proxy"},
		properties:   map[string]any{"alpha": "replaced", "keep": true, "new": true},
		serverhostID: contractString(f.serverhostBID),
		workflows:    workflowsContract([]any{"boot"}, []any{"drain"}, []any{"backup"}),
		sourceType:   "blueprint",
		blueprintID:  contractString(f.blueprintID),
		active:       false,
	}
}

func applyPersistentServerScalarContract(
	name string,
	fields map[string]any,
	f patchPersistentServerContractFixture,
) bool {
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
		fields["serverhost_id"] = f.serverhostBID
		fields["workflows.when.start"] = []any{"boot"}
		fields["workflows.when.stop"] = []any{"drain"}
		fields["workflows.manual"] = []any{"backup"}
		fields["source.type"] = "blueprint"
		fields["source.blueprint"] = f.blueprintID
		fields["active"] = false
	case "all_fields_omitted", "all_fields_null":
		fields["name"] = "target-persistent"
		fields["type"] = "SERVER"
		fields["min_memory"] = jsonNumber(512)
		fields["max_memory"] = jsonNumber(2048)
		fields["max_players"] = jsonNumber(20)
		fields["priority"] = jsonNumber(5)
		fields["tags"] = []any{"original", "stable"}
		fields["properties"] = map[string]any{"alpha": "original", "keep": true}
		fields["serverhost_id"] = f.serverhostAID
		fields["workflows.when.start"] = []any{"start-old"}
		fields["workflows.when.stop"] = []any{"stop-old"}
		fields["workflows.manual"] = []any{"manual-old"}
		fields["source.type"] = "image"
		fields["source.image"] = "example/original:1"
		fields["active"] = true
	case "name_set":
		fields["name"] = "renamed-persistent"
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

func applyPersistentServerPropertiesContract(
	name string,
	fields map[string]any,
	f patchPersistentServerContractFixture,
) bool {
	switch name {
	case "properties_set":
		fields["properties.alpha"] = "updated"
		fields["properties.new"] = jsonNumber(42)
		fields["properties.keep"] = true
	case "properties_empty", "properties_null":
		fields["properties"] = map[string]any{"alpha": "original", "keep": true}
	case "properties_value_null":
		fields["properties"] = map[string]any{"alpha": nil, "keep": true}
	case "serverhost_set":
		fields["serverhost_id"] = f.serverhostBID
	case "serverhost_null":
		fields["serverhost_id"] = f.serverhostAID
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
	default:
		return false
	}
	return true
}

func applyPersistentServerSourceContract(
	name string,
	fields map[string]any,
	f patchPersistentServerContractFixture,
) bool {
	switch name {
	case "source_image_set":
		fields["source.type"] = "image"
		fields["source.image"] = "example/new:3"
	case "source_image_empty":
		fields["source.type"] = "image"
		fields["source.image"] = ""
	case "source_image_null", "source_null", "source_empty":
		fields["source.type"] = "image"
		fields["source.image"] = "example/original:1"
	case "source_blueprint_set":
		fields["source.type"] = "blueprint"
		fields["source.blueprint"] = f.blueprintID
	case "active_set":
		fields["active"] = false
	default:
		return false
	}
	return true
}

var patchPersistentServerErrorContracts = map[string]namedErrorContract{
	"body_required":                   {http.StatusBadRequest, "request body is required"},
	"malformed_json":                  {http.StatusBadRequest, "invalid JSON"},
	"invalid_field_type":              {http.StatusBadRequest, `invalid value for field "min_memory"`},
	"unknown_field":                   {http.StatusBadRequest, `unknown field "unknown"`},
	"multiple_json_objects":           {http.StatusBadRequest, "request body must contain a single JSON object"},
	"name_required":                   {http.StatusBadRequest, "Persistent server name is required"},
	"name_too_long":                   {http.StatusBadRequest, "Persistent server name must be 100 characters or less"},
	"name_invalid_characters":         {http.StatusBadRequest, "Persistent server name may only contain ASCII letters, numbers, underscores, and hyphens"},
	"name_conflict":                   {http.StatusConflict, "Persistent server with this name already exists"},
	"type_invalid":                    {http.StatusBadRequest, "Persistent server type must be either 'SERVER' or 'PROXY'"},
	"min_memory_not_positive":         {http.StatusBadRequest, "Min memory must be greater than 0"},
	"max_memory_not_positive":         {http.StatusBadRequest, "Max memory must be greater than 0"},
	"min_memory_greater_than_max":     {http.StatusBadRequest, "Min memory cannot be greater than max memory"},
	"max_players_not_positive":        {http.StatusBadRequest, "Max players must be greater than 0"},
	"properties_too_large":            {http.StatusBadRequest, "properties size exceeds maximum allowed size of 4096 bytes"},
	"serverhost_empty":                {http.StatusBadRequest, "Invalid serverhost ID format"},
	"serverhost_id_invalid":           {http.StatusBadRequest, "Invalid serverhost ID format"},
	"serverhost_not_found":            {http.StatusNotFound, "Serverhost not found"},
	"serverhost_cross_network":        {http.StatusNotFound, "Serverhost not found"},
	"source_type_invalid":             {http.StatusBadRequest, "Source type must be either 'blueprint' or 'image'"},
	"source_blueprint_id_invalid":     {http.StatusBadRequest, "Invalid blueprint ID format"},
	"source_blueprint_required":       {http.StatusBadRequest, "Blueprint ID is required when source type is 'blueprint'"},
	"source_blueprint_null":           {http.StatusBadRequest, "Blueprint ID is required when source type is 'blueprint'"},
	"source_blueprint_not_found":      {http.StatusNotFound, "Blueprint not found"},
	"source_image_required":           {http.StatusBadRequest, "Image is required when source type is 'image'"},
	"persistent_server_id_missing":    {http.StatusBadRequest, "Persistent Server ID is required"},
	"persistent_server_id_invalid":    {http.StatusBadRequest, "Invalid Persistent Server ID format"},
	"persistent_server_not_found":     {http.StatusNotFound, "Persistent server not found"},
	"cross_network_persistent_server": {http.StatusNotFound, "Persistent server not found"},
}

func patchPersistentServerErrorContract(name string) (int, string, bool) {
	contract, ok := patchPersistentServerErrorContracts[name]
	return contract.status, contract.message, ok
}
