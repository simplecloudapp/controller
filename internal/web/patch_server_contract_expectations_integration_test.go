//go:build integration

package web

import (
	"fmt"
	"net/http"
)

type patchServerPersistedContract struct {
	minMemory  int64
	maxMemory  int64
	maxPlayers int64
	properties any
	state      string
}

func patchServerContractExpectation(
	name string,
	f patchServerContractFixture,
) httpContractExpectation {
	if status, message, ok := patchServerErrorContract(name); ok {
		return errorJSONContract(status, message)
	}

	fields := map[string]any{
		"server.server_id":    f.serverID,
		"server.updated_at":   "2032-06-07T08:09:10.011Z",
		"server.player_count": jsonNumber(7),
	}
	switch name {
	case "all_fields_present":
		fields["server.min_memory"] = jsonNumber(768)
		fields["server.max_memory"] = jsonNumber(1536)
		fields["server.max_players"] = jsonNumber(64)
		fields["server.properties"] = map[string]any{"alpha": "replaced", "keep": true, "new": true}
		fields["server.state"] = "INGAME"
	case "all_fields_omitted", "all_fields_null":
		fields["server.min_memory"] = jsonNumber(512)
		fields["server.max_memory"] = jsonNumber(2048)
		fields["server.max_players"] = jsonNumber(20)
		fields["server.properties"] = map[string]any{"alpha": "original", "keep": true}
		fields["server.state"] = "AVAILABLE"
	case "min_memory_set":
		fields["server.min_memory"] = jsonNumber(768)
	case "max_memory_set":
		fields["server.max_memory"] = jsonNumber(3072)
	case "max_players_set":
		fields["server.max_players"] = jsonNumber(64)
	case "properties_set":
		fields["server.properties"] = map[string]any{"alpha": "updated", "keep": true, "new": jsonNumber(42)}
	case "properties_empty", "properties_null":
		fields["server.properties"] = map[string]any{"alpha": "original", "keep": true}
	case "properties_value_null":
		fields["server.properties"] = map[string]any{"alpha": nil, "keep": true}
	case "state_set":
		fields["server.state"] = "STOPPING"
	case "persistent_server_parent":
		fields["server.server_id"] = f.persistentServerID
		fields["server.player_count"] = jsonNumber(0)
		fields["server.persistent_server_id"] = f.persistentServerConfigID
		fields["server.properties"] = map[string]any{"persistent": "original"}
	default:
		panic(fmt.Sprintf("PATCH server case %q has no deliberate contract", name))
	}
	expectation := successfulJSONContract(fields)
	if name == "persistent_server_parent" {
		expectation.absent = []string{"server.server_group_id"}
	}
	return expectation
}

func patchServerPersistedExpectation(name string) patchServerPersistedContract {
	want := patchServerPersistedContract{
		minMemory:  512,
		maxMemory:  2048,
		maxPlayers: 20,
		properties: map[string]any{"alpha": "original", "keep": true},
		state:      "AVAILABLE",
	}

	switch name {
	case "all_fields_present":
		want = patchServerPersistedContract{
			minMemory:  768,
			maxMemory:  1536,
			maxPlayers: 64,
			properties: map[string]any{"alpha": "replaced", "keep": true, "new": true},
			state:      "INGAME",
		}
	case "all_fields_omitted", "all_fields_null",
		"properties_empty", "properties_null":
	case "min_memory_set":
		want.minMemory = 768
	case "max_memory_set":
		want.maxMemory = 3072
	case "max_players_set":
		want.maxPlayers = 64
	case "properties_set":
		want.properties = map[string]any{"alpha": "updated", "keep": true, "new": jsonNumber(42)}
	case "properties_value_null":
		want.properties = map[string]any{"alpha": nil, "keep": true}
	case "state_set":
		want.state = "STOPPING"
	case "persistent_server_parent":
		want = patchServerPersistedContract{
			minMemory:  1024,
			maxMemory:  3072,
			maxPlayers: 30,
			properties: map[string]any{"persistent": "original"},
			state:      "AVAILABLE",
		}
	default:
		panic(fmt.Sprintf("PATCH server case %q has no persisted-row contract", name))
	}
	return want
}

var patchServerErrorContracts = map[string]namedErrorContract{
	"body_required":                  {http.StatusBadRequest, "request body is required"},
	"body_too_large":                 {http.StatusBadRequest, "request body exceeds 1048576 bytes"},
	"malformed_json":                 {http.StatusBadRequest, "invalid JSON"},
	"invalid_field_type":             {http.StatusBadRequest, `invalid value for field "min_memory"`},
	"unknown_field":                  {http.StatusBadRequest, `unknown field "unknown"`},
	"player_count_read_only":         {http.StatusBadRequest, `unknown field "player_count"`},
	"multiple_json_objects":          {http.StatusBadRequest, "request body must contain a single JSON object"},
	"min_memory_not_positive":        {http.StatusBadRequest, "Min memory must be greater than 0"},
	"max_memory_not_positive":        {http.StatusBadRequest, "Max memory must be greater than 0"},
	"min_memory_greater_than_max":    {http.StatusBadRequest, "Min memory cannot be greater than max memory"},
	"max_memory_less_than_min":       {http.StatusBadRequest, "Min memory cannot be greater than max memory"},
	"max_players_not_positive":       {http.StatusBadRequest, "Max players must be greater than 0"},
	"state_invalid":                  {http.StatusBadRequest, "Invalid state"},
	"state_empty":                    {http.StatusBadRequest, "Invalid state"},
	"properties_too_large":           {http.StatusBadRequest, "properties size exceeds maximum allowed size of 4096 bytes"},
	"existing_properties_not_object": {http.StatusBadRequest, "Invalid properties format: failed to unmarshal existing properties: json: cannot unmarshal array into Go value of type map[string]interface {}"},
	"response_properties_not_object": {http.StatusInternalServerError, "Failed to decode server data"},
	"server_id_missing":              {http.StatusBadRequest, "Server ID is required"},
	"server_id_invalid":              {http.StatusBadRequest, "Invalid Server ID format"},
	"server_not_found":               {http.StatusNotFound, "Server not found"},
	"cross_network_server":           {http.StatusNotFound, "Server not found"},
	"network_id_header_missing":      {http.StatusBadRequest, "X-Network-ID header is required"},
	"network_credential_missing":     {http.StatusUnauthorized, "Authorization header or X-Network-Credential header is required"},
	"network_credential_invalid":     {http.StatusUnauthorized, "invalid credentials"},
}

func patchServerErrorContract(name string) (int, string, bool) {
	contract, ok := patchServerErrorContracts[name]
	return contract.status, contract.message, ok
}
