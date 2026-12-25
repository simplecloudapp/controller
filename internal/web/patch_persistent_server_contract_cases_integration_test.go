//go:build integration

package web

import "strings"

type patchPersistentServerScenario struct {
	name               string
	body               string
	networkID          string
	password           string
	persistentServerID string
	want               httpContractExpectation
}

func patchPersistentServerContractScenarios(
	f patchPersistentServerContractFixture,
) []patchPersistentServerScenario {
	tests := patchPersistentServerFieldScenarios(f)
	tests = append(tests, patchPersistentServerValidationScenarios(f)...)
	tests = append(tests, patchPersistentServerLookupScenarios(f)...)
	for index := range tests {
		tests[index].want = patchPersistentServerContractExpectation(tests[index].name, f)
	}
	return tests
}

func patchPersistentServerFieldScenarios(
	f patchPersistentServerContractFixture,
) []patchPersistentServerScenario {
	scenario := newPatchPersistentServerScenarioFactory(f)
	return []patchPersistentServerScenario{
		scenario("all_fields_present", `{
			"name":"all-fields",
			"type":"PROXY",
			"min_memory":768,
			"max_memory":1536,
			"max_players":64,
			"priority":17,
			"tags":["edge","proxy"],
			"properties":{"alpha":"replaced","new":true},
			"serverhost_id":"`+f.serverhostBID+`",
			"workflows":{"when":{"start":["boot"],"stop":["drain"]},"manual":["backup"]},
			"source":{"type":"blueprint","blueprint":"`+f.blueprintID+`"},
			"active":false
		}`),
		scenario("all_fields_omitted", `{}`),
		scenario("all_fields_null", `{
			"name":null,"type":null,"min_memory":null,"max_memory":null,
			"max_players":null,"priority":null,"tags":null,"properties":null,
			"serverhost_id":null,"workflows":null,"source":null,"active":null
		}`),
		scenario("name_set", `{"name":"renamed-persistent"}`),
		scenario("type_set", `{"type":"PROXY"}`),
		scenario("min_memory_set", `{"min_memory":768}`),
		scenario("max_memory_set", `{"max_memory":1536}`),
		scenario("max_players_set", `{"max_players":64}`),
		scenario("negative_priority_accepted", `{"priority":-7}`),
		scenario("tags_set", `{"tags":["updated","ordered"]}`),
		scenario("tags_empty", `{"tags":[]}`),
		scenario("tags_null", `{"tags":null}`),
		scenario("properties_set", `{"properties":{"alpha":"updated","new":42}}`),
		scenario("properties_empty", `{"properties":{}}`),
		scenario("properties_null", `{"properties":null}`),
		scenario("properties_value_null", `{"properties":{"alpha":null}}`),
		scenario("serverhost_set", `{"serverhost_id":"`+f.serverhostBID+`"}`),
		scenario("serverhost_null", `{"serverhost_id":null}`),
		scenario("serverhost_empty", `{"serverhost_id":""}`),
		scenario("workflows_set", `{"workflows":{"when":{"start":["prepare"],"stop":["archive"]},"manual":["snapshot"]}}`),
		scenario("workflows_lists_empty", `{"workflows":{"when":{"start":[],"stop":[]},"manual":[]}}`),
		scenario("workflows_empty", `{"workflows":{}}`),
		scenario("workflows_null", `{"workflows":null}`),
		scenario("source_image_set", `{"source":{"type":"image","image":"example/new:3"}}`),
		scenario("source_image_empty", `{"source":{"type":"image","image":""}}`),
		scenario("source_image_null", `{"source":{"type":"image","image":null}}`),
		scenario("source_null", `{"source":null}`),
		scenario("source_empty", `{"source":{}}`),
		scenario("active_set", `{"active":false}`),
	}
}

func patchPersistentServerValidationScenarios(
	f patchPersistentServerContractFixture,
) []patchPersistentServerScenario {
	scenario := newPatchPersistentServerScenarioFactory(f)
	return []patchPersistentServerScenario{
		scenario("body_required", ``),
		scenario("malformed_json", `{"name":`),
		scenario("invalid_field_type", `{"min_memory":"large"}`),
		scenario("unknown_field", `{"unknown":true}`),
		scenario("multiple_json_objects", `{} {}`),
		scenario("name_required", `{"name":""}`),
		scenario("name_too_long", `{"name":"`+strings.Repeat("a", MaxServerNameLength+1)+`"}`),
		scenario("name_invalid_characters", `{"name":"invalid name"}`),
		scenario("name_conflict", `{"name":"CONFLICT-PERSISTENT"}`),
		scenario("type_invalid", `{"type":"INVALID"}`),
		scenario("min_memory_not_positive", `{"min_memory":0}`),
		scenario("max_memory_not_positive", `{"max_memory":0}`),
		scenario("min_memory_greater_than_max", `{"min_memory":2049}`),
		scenario("max_players_not_positive", `{"max_players":0}`),
		scenario("properties_too_large", `{"properties":{"large":"`+strings.Repeat("x", MaxPropertiesSize)+`"}}`),
		scenario("serverhost_id_invalid", `{"serverhost_id":"not-a-uuid"}`),
		scenario("serverhost_not_found", `{"serverhost_id":"90000000-0000-0000-0000-000000000091"}`),
		scenario("serverhost_cross_network", `{"serverhost_id":"`+f.serverhostCrossNetworkID+`"}`),
		scenario("source_type_invalid", `{"source":{"type":"archive"}}`),
		scenario("source_blueprint_id_invalid", `{"source":{"type":"blueprint","blueprint":"not-a-uuid"}}`),
		scenario("source_blueprint_required", `{"source":{"type":"blueprint"}}`),
		scenario("source_blueprint_not_found", `{"source":{"type":"blueprint","blueprint":"90000000-0000-0000-0000-000000000092"}}`),
		scenario("source_blueprint_set", `{"source":{"type":"blueprint","blueprint":"`+f.blueprintID+`"}}`),
	}
}

func patchPersistentServerLookupScenarios(
	f patchPersistentServerContractFixture,
) []patchPersistentServerScenario {
	scenario := newPatchPersistentServerScenarioFactory(f)

	imageRequired := scenario("source_image_required", `{"source":{"type":"image"}}`)
	imageRequired.persistentServerID = f.blueprintPersistentServerID
	blueprintNull := scenario("source_blueprint_null", `{"source":{"type":"blueprint","blueprint":null}}`)
	missingID := scenario("persistent_server_id_missing", `{}`)
	missingID.persistentServerID = ""
	invalidID := scenario("persistent_server_id_invalid", `{}`)
	invalidID.persistentServerID = "not-a-uuid"
	notFound := scenario("persistent_server_not_found", `{}`)
	notFound.persistentServerID = "90000000-0000-0000-0000-000000000093"
	crossNetwork := scenario("cross_network_persistent_server", `{}`)
	crossNetwork.networkID = f.networkBID
	crossNetwork.password = patchPersistentServerPasswordB

	return []patchPersistentServerScenario{
		imageRequired,
		blueprintNull,
		missingID,
		invalidID,
		notFound,
		crossNetwork,
	}
}

func newPatchPersistentServerScenarioFactory(
	f patchPersistentServerContractFixture,
) func(string, string) patchPersistentServerScenario {
	return func(name, body string) patchPersistentServerScenario {
		return patchPersistentServerScenario{
			name:               name,
			body:               body,
			networkID:          f.networkAID,
			password:           patchPersistentServerPasswordA,
			persistentServerID: f.persistentServerID,
		}
	}
}
