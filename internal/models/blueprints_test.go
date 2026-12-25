package models

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBlueprintServerURLJSONField(t *testing.T) {
	t.Parallel()

	serverURL := "https://example.com/server"
	tests := []struct {
		name  string
		value any
	}{
		{name: "create request", value: CreateBlueprintRequest{ServerURL: serverURL}},
		{name: "update request", value: UpdateBlueprintRequest{ServerURL: serverURL}},
		{name: "patch request", value: PatchBlueprintRequest{ServerURL: &serverURL}},
		{name: "create response", value: CreateBlueprintResponse{ServerURL: serverURL}},
		{name: "update response", value: UpdateBlueprintResponse{ServerURL: serverURL}},
		{name: "summary", value: BlueprintSummary{ServerURL: serverURL}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			field, ok := reflect.TypeOf(test.value).FieldByName("ServerURL")
			if !ok {
				t.Fatal("ServerURL field is missing")
			}
			if got, want := field.Tag.Get("json"), expectedServerURLJSONTag(test.value); got != want {
				t.Fatalf("ServerURL JSON tag = %q, want %q", got, want)
			}
			if got, want := field.Tag.Get("example"), serverURL; got != want {
				t.Fatalf("ServerURL example tag = %q, want %q", got, want)
			}

			encoded, err := json.Marshal(test.value)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			var payload map[string]any
			if err := json.Unmarshal(encoded, &payload); err != nil {
				t.Fatalf("unmarshal encoded payload: %v", err)
			}
			if got, ok := payload["server_url"]; !ok || got != serverURL {
				t.Fatalf("server_url = %#v, present = %t; want %q", got, ok, serverURL)
			}
			if _, ok := payload["ServerURL"]; ok {
				t.Fatalf("unexpected Go identifier exposed in JSON: %s", encoded)
			}
		})
	}
}

func expectedServerURLJSONTag(value any) string {
	if _, ok := value.(PatchBlueprintRequest); ok {
		return "server_url,omitempty"
	}
	return "server_url"
}
