//go:build integration

package web

import (
	"fmt"
	"strings"
)

type patchServerGroupScenario struct {
	name      string
	body      string
	networkID string
	password  string
	groupID   string
	want      httpContractExpectation
}

func patchServerGroupContractScenarios(f patchServerGroupContractFixture) []patchServerGroupScenario {
	defaultScenario := patchServerGroupScenario{
		networkID: f.networkAID,
		password:  patchServerGroupPasswordA,
		groupID:   f.serverGroupID,
	}
	scenario := func(name, body string) patchServerGroupScenario {
		test := defaultScenario
		test.name = name
		test.body = body
		return test
	}

	tests := []patchServerGroupScenario{
		scenario("all_fields_present", `{
			"name":"all-fields",
			"type":"PROXY",
			"min_memory":768,
			"max_memory":1536,
			"max_players":64,
			"priority":17,
			"tags":["edge","proxy"],
			"properties":{"alpha":"replaced","new":true},
			"deployment":{"strategy":"whitelist","hosts":[{"name":"host-b","priority":2}]},
			"scaling":{"min_servers":1,"max_servers":4,"scaling_mode":"SLOTS","available_slots":12,"player_threshold":0.75,"scale_down":{"idle_time":"9m","ignore_players":true}},
			"workflows":{"when":{"start":["boot"],"stop":["drain"]},"manual":["backup"]},
			"source":{"type":"image","image":"example/all-fields:2"},
			"active":false
		}`),
		scenario("all_fields_omitted", `{}`),
		scenario("name_set", `{"name":"renamed-group"}`),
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
		scenario("deployment_set", `{"deployment":{"strategy":"spread","hosts":[{"name":"host-c","priority":3}]}}`),
		scenario("deployment_hosts_empty", `{"deployment":{"strategy":"replace","hosts":[]}}`),
		scenario("deployment_null", `{"deployment":null}`),
		scenario("scaling_set", `{"scaling":{"min_servers":2,"max_servers":5,"scaling_mode":"SLOTS","available_slots":7,"player_threshold":0.6,"scale_down":{"idle_time":"11m","ignore_players":true}}}`),
		scenario("scaling_nested_empty", `{"scaling":{"min_servers":1,"max_servers":3,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{}}}`),
		scenario("scaling_null", `{"scaling":null}`),
		scenario("workflows_set", `{"workflows":{"when":{"start":["prepare"],"stop":["archive"]},"manual":["snapshot"]}}`),
		scenario("workflows_lists_empty", `{"workflows":{"when":{"start":[],"stop":[]},"manual":[]}}`),
		scenario("workflows_empty", `{"workflows":{}}`),
		scenario("workflows_null", `{"workflows":null}`),
		scenario("source_image_set", `{"source":{"type":"image","image":"example/new:3"}}`),
		scenario("source_image_empty", `{"source":{"type":"image","image":""}}`),
		scenario("source_null", `{"source":null}`),
		scenario("source_empty", `{"source":{}}`),
		scenario("active_set", `{"active":false}`),

		scenario("body_required", ``),
		scenario("malformed_json", `{"name":`),
		scenario("invalid_field_type", `{"min_memory":"large"}`),
		scenario("unknown_field", `{"unknown":true}`),
		scenario("multiple_json_objects", `{} {}`),
		scenario("name_required", `{"name":""}`),
		scenario("name_too_long", `{"name":"`+strings.Repeat("a", MaxServerNameLength+1)+`"}`),
		scenario("name_invalid_characters", `{"name":"invalid name"}`),
		scenario("name_conflict", `{"name":"CONFLICT-GROUP"}`),
		scenario("type_invalid", `{"type":"INVALID"}`),
		scenario("min_memory_not_positive", `{"min_memory":0}`),
		scenario("max_memory_not_positive", `{"max_memory":0}`),
		scenario("min_memory_greater_than_max", `{"min_memory":2049}`),
		scenario("max_players_not_positive", `{"max_players":0}`),
		scenario("properties_too_large", `{"properties":{"large":"`+strings.Repeat("x", MaxPropertiesSize)+`"}}`),
		scenario("deployment_strategy_required", `{"deployment":{}}`),
		scenario("scaling_min_servers_negative", validScalingPatch(-1, 3, "SERVERS", 0.8)),
		scenario("scaling_max_servers_not_positive", validScalingPatch(0, 0, "SERVERS", 0.8)),
		scenario("scaling_min_greater_than_max", validScalingPatch(4, 3, "SERVERS", 0.8)),
		scenario("scaling_mode_invalid", validScalingPatch(0, 3, "INVALID", 0.8)),
		scenario("scaling_player_threshold_too_low", validScalingPatch(0, 3, "SERVERS", 0)),
		scenario("scaling_player_threshold_too_high", validScalingPatch(0, 3, "SERVERS", 1.1)),
		scenario("source_type_invalid", `{"source":{"type":"archive"}}`),
		scenario("source_blueprint_id_invalid", `{"source":{"type":"blueprint","blueprint":"not-a-uuid"}}`),
		scenario("source_blueprint_required", `{"source":{"type":"blueprint"}}`),
		scenario("source_blueprint_not_found", `{"source":{"type":"blueprint","blueprint":"90000000-0000-0000-0000-000000000099"}}`),
		scenario("source_blueprint_set", `{"source":{"type":"blueprint","blueprint":"`+f.blueprintID+`"}}`),
	}

	imageRequired := scenario("source_image_required", `{"source":{"type":"image"}}`)
	imageRequired.groupID = f.blueprintGroupID
	tests = append(tests, imageRequired)

	blueprintNull := scenario("source_blueprint_null", `{"source":{"type":"blueprint","blueprint":null}}`)
	blueprintNull.groupID = f.blueprintGroupID
	tests = append(tests, blueprintNull)

	missingID := scenario("server_group_id_missing", `{}`)
	missingID.groupID = ""
	tests = append(tests, missingID)

	invalidID := scenario("server_group_id_invalid", `{}`)
	invalidID.groupID = "not-a-uuid"
	tests = append(tests, invalidID)

	notFound := scenario("server_group_not_found", `{}`)
	notFound.groupID = "90000000-0000-0000-0000-000000000098"
	tests = append(tests, notFound)

	crossNetwork := scenario("cross_network_server_group", `{}`)
	crossNetwork.networkID = f.networkBID
	crossNetwork.password = patchServerGroupPasswordB
	tests = append(tests, crossNetwork)

	for index := range tests {
		tests[index].want = patchServerGroupContractExpectation(tests[index].name, f)
	}
	return tests
}

func validScalingPatch(minServers, maxServers int, mode string, threshold float64) string {
	return fmt.Sprintf(
		`{"scaling":{"min_servers":%d,"max_servers":%d,"scaling_mode":%q,"available_slots":10,"player_threshold":%g,"scale_down":{"idle_time":"3m","ignore_players":false}}}`,
		minServers,
		maxServers,
		mode,
		threshold,
	)
}
