//go:build integration

package web

import "strings"

type patchServerScenario struct {
	name      string
	body      string
	networkID string
	password  string
	serverID  string
	want      httpContractExpectation
}

func patchServerContractScenarios(
	f patchServerContractFixture,
) []patchServerScenario {
	tests := patchServerFieldScenarios(f)
	tests = append(tests, patchServerDecodeScenarios(f)...)
	tests = append(tests, patchServerValidationScenarios(f)...)
	tests = append(tests, patchServerAccessScenarios(f)...)
	for index := range tests {
		tests[index].want = patchServerContractExpectation(tests[index].name, f)
	}
	return tests
}

func patchServerFieldScenarios(
	f patchServerContractFixture,
) []patchServerScenario {
	scenario := newPatchServerScenarioFactory(f)
	persistentParent := scenario("persistent_server_parent", `{}`)
	persistentParent.serverID = f.persistentServerID

	return []patchServerScenario{
		scenario("all_fields_present", `{
			"min_memory":768,
			"max_memory":1536,
			"max_players":64,
			"properties":{"alpha":"replaced","new":true},
			"state":"INGAME"
		}`),
		scenario("all_fields_omitted", `{}`),
		scenario("all_fields_null", `{
			"min_memory":null,
			"max_memory":null,
			"max_players":null,
			"properties":null,
			"state":null
		}`),
		scenario("min_memory_set", `{"min_memory":768}`),
		scenario("max_memory_set", `{"max_memory":3072}`),
		scenario("max_players_set", `{"max_players":64}`),
		scenario("properties_set", `{"properties":{"alpha":"updated","new":42}}`),
		scenario("properties_empty", `{"properties":{}}`),
		scenario("properties_null", `{"properties":null}`),
		scenario("properties_value_null", `{"properties":{"alpha":null}}`),
		scenario("state_set", `{"state":"STOPPING"}`),
		persistentParent,
	}
}

func patchServerDecodeScenarios(
	f patchServerContractFixture,
) []patchServerScenario {
	scenario := newPatchServerScenarioFactory(f)
	return []patchServerScenario{
		scenario("body_required", ``),
		scenario("malformed_json", `{"min_memory":`),
		scenario("invalid_field_type", `{"min_memory":"large"}`),
		scenario("unknown_field", `{"unknown":true}`),
		scenario("player_count_read_only", `{"player_count":19}`),
		scenario("multiple_json_objects", `{} {}`),
		scenario(
			"body_too_large",
			`{"properties":{"large":"`+strings.Repeat("x", int(MaxJSONBodyBytes))+`"}}`,
		),
	}
}

func patchServerValidationScenarios(
	f patchServerContractFixture,
) []patchServerScenario {
	scenario := newPatchServerScenarioFactory(f)
	invalidPropertiesMerge := scenario("existing_properties_not_object", `{"properties":{"new":true}}`)
	invalidPropertiesMerge.serverID = f.invalidPropertiesServerID
	invalidPropertiesResponse := scenario("response_properties_not_object", `{}`)
	invalidPropertiesResponse.serverID = f.invalidPropertiesServerID

	return []patchServerScenario{
		scenario("min_memory_not_positive", `{"min_memory":0}`),
		scenario("max_memory_not_positive", `{"max_memory":0}`),
		scenario("min_memory_greater_than_max", `{"min_memory":2049}`),
		scenario("max_memory_less_than_min", `{"max_memory":511}`),
		scenario("max_players_not_positive", `{"max_players":0}`),
		scenario("state_invalid", `{"state":"INVALID"}`),
		scenario("state_empty", `{"state":""}`),
		scenario(
			"properties_too_large",
			`{"properties":{"large":"`+strings.Repeat("x", MaxPropertiesSize)+`"}}`,
		),
		invalidPropertiesMerge,
		invalidPropertiesResponse,
	}
}

func patchServerAccessScenarios(
	f patchServerContractFixture,
) []patchServerScenario {
	scenario := newPatchServerScenarioFactory(f)

	missingID := scenario("server_id_missing", `{}`)
	missingID.serverID = ""
	invalidID := scenario("server_id_invalid", `{}`)
	invalidID.serverID = "not-a-uuid"
	notFound := scenario("server_not_found", `{}`)
	notFound.serverID = "92000000-0000-0000-0000-000000000091"
	crossNetwork := scenario("cross_network_server", `{}`)
	crossNetwork.serverID = f.crossNetworkServerID
	missingNetworkHeader := scenario("network_id_header_missing", `{}`)
	missingNetworkHeader.networkID = ""
	missingCredential := scenario("network_credential_missing", `{}`)
	missingCredential.password = ""
	invalidCredential := scenario("network_credential_invalid", `{}`)
	invalidCredential.password = "wrong-password"

	return []patchServerScenario{
		missingID,
		invalidID,
		notFound,
		crossNetwork,
		missingNetworkHeader,
		missingCredential,
		invalidCredential,
	}
}

func newPatchServerScenarioFactory(
	f patchServerContractFixture,
) func(string, string) patchServerScenario {
	return func(name, body string) patchServerScenario {
		return patchServerScenario{
			name:      name,
			body:      body,
			networkID: f.networkAID,
			password:  patchServerPasswordA,
			serverID:  f.serverID,
		}
	}
}
