package web

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
)

func TestBlueprintPatchPayloadPreservesExistingValuesWhenNoFieldsArePresent(t *testing.T) {
	existing := validBlueprint()
	payload, err := blueprintPatchPayload(models.PatchBlueprintRequest{}, existing)
	if err != nil {
		t.Fatalf("blueprint patch payload error = %v", err)
	}
	if payload == nil {
		t.Fatal("blueprint patch payload = nil, want payload")
	}

	want := blueprintWritePayload{
		Name:             existing.Name,
		Configurator:     existing.Configurator,
		MinecraftVersion: existing.MinecraftVersion,
		ServerURL:        existing.ServerUrl,
		ServerSoftware:   existing.ServerSoftware,
		SoftwareVersion:  existing.SoftwareVersion,
		RuntimeConfig:    existing.RuntimeConfig,
		WorkflowSteps:    existing.WorkflowSteps,
	}
	if !reflect.DeepEqual(*payload, want) {
		t.Fatalf("payload = %#v, want %#v", *payload, want)
	}
}

func TestBlueprintPatchPayloadAppliesIndividualPointerUpdates(t *testing.T) {
	tests := []struct {
		name   string
		req    models.PatchBlueprintRequest
		change func(*blueprintWritePayload)
	}{
		{
			name: "name",
			req:  models.PatchBlueprintRequest{Name: blueprintTestPointer("updated-blueprint")},
			change: func(payload *blueprintWritePayload) {
				payload.Name = "updated-blueprint"
			},
		},
		{
			name: "configurator",
			req:  models.PatchBlueprintRequest{Configurator: blueprintTestPointer("updated-configurator")},
			change: func(payload *blueprintWritePayload) {
				payload.Configurator = "updated-configurator"
			},
		},
		{
			name: "Minecraft version",
			req:  models.PatchBlueprintRequest{MinecraftVersion: blueprintTestPointer("1.22")},
			change: func(payload *blueprintWritePayload) {
				payload.MinecraftVersion = "1.22"
			},
		},
		{
			name: "server URL",
			req:  models.PatchBlueprintRequest{ServerURL: blueprintTestPointer("https://example.invalid/updated.jar")},
			change: func(payload *blueprintWritePayload) {
				payload.ServerURL = "https://example.invalid/updated.jar"
			},
		},
		{
			name: "server software",
			req:  models.PatchBlueprintRequest{ServerSoftware: blueprintTestPointer("VELOCITY")},
			change: func(payload *blueprintWritePayload) {
				payload.ServerSoftware = "VELOCITY"
			},
		},
		{
			name: "software version",
			req:  models.PatchBlueprintRequest{SoftwareVersion: blueprintTestPointer("3.4.0")},
			change: func(payload *blueprintWritePayload) {
				payload.SoftwareVersion = "3.4.0"
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := validBlueprint()
			payload, err := blueprintPatchPayload(test.req, existing)
			if err != nil {
				t.Fatalf("blueprint patch payload error = %v", err)
			}
			if payload == nil {
				t.Fatal("blueprint patch payload = nil, want payload")
			}

			want := blueprintWritePayload{
				Name:             existing.Name,
				Configurator:     existing.Configurator,
				MinecraftVersion: existing.MinecraftVersion,
				ServerURL:        existing.ServerUrl,
				ServerSoftware:   existing.ServerSoftware,
				SoftwareVersion:  existing.SoftwareVersion,
				RuntimeConfig:    existing.RuntimeConfig,
				WorkflowSteps:    existing.WorkflowSteps,
			}
			test.change(&want)
			if !reflect.DeepEqual(*payload, want) {
				t.Fatalf("payload = %#v, want %#v", *payload, want)
			}
		})
	}
}

func TestBlueprintPatchPayloadMarshalsPresentRuntimeConfig(t *testing.T) {
	existing := validBlueprint()
	runtimeConfig := models.RuntimeConfig{
		Type: "java",
		With: map[string]interface{}{
			"java_version": float64(22),
			"debug":        true,
		},
	}
	payload, err := blueprintPatchPayload(models.PatchBlueprintRequest{RuntimeConfig: &runtimeConfig}, existing)
	if err != nil {
		t.Fatalf("blueprint patch payload error = %v", err)
	}
	if payload == nil {
		t.Fatal("blueprint patch payload = nil, want payload")
	}
	if reflect.DeepEqual(payload.RuntimeConfig, existing.RuntimeConfig) {
		t.Fatalf("runtime config = %s, want updated config", payload.RuntimeConfig)
	}
	var got models.RuntimeConfig
	if err := json.Unmarshal(payload.RuntimeConfig, &got); err != nil {
		t.Fatalf("decode runtime config: %v", err)
	}
	if !reflect.DeepEqual(got, runtimeConfig) {
		t.Fatalf("runtime config = %#v, want %#v", got, runtimeConfig)
	}
}

func TestBlueprintPatchPayloadDistinguishesWorkflowPresence(t *testing.T) {
	tests := []struct {
		name string
		req  models.PatchBlueprintRequest
		want []string
	}{
		{
			name: "nil preserves existing workflows",
			req:  models.PatchBlueprintRequest{},
			want: []string{"download", "configure"},
		},
		{
			name: "explicit empty workflows clear existing workflows",
			req:  models.PatchBlueprintRequest{WorkflowSteps: []string{}},
			want: []string{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload, err := blueprintPatchPayload(test.req, validBlueprint())
			if err != nil {
				t.Fatalf("blueprint patch payload error = %v", err)
			}
			if payload == nil {
				t.Fatal("blueprint patch payload = nil, want payload")
			}
			if !reflect.DeepEqual(payload.WorkflowSteps, test.want) {
				t.Fatalf("workflow steps = %#v, want %#v", payload.WorkflowSteps, test.want)
			}
		})
	}
}

func TestBlueprintPatchPayloadRejectsAnExplicitEmptyName(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := models.PatchBlueprintRequest{Name: blueprintTestPointer("")}

	payload, err := blueprintPatchPayload(request, validBlueprint())
	if err != nil {
		newBlueprintWriteTestRequest().respondWithOperationError(recorder, err)
	}

	assertBlueprintWriteError(t, recorder, payload, err == nil, "Blueprint name is required")
}

func validBlueprint() db.Blueprint {
	return db.Blueprint{
		Name:             "existing-blueprint",
		Configurator:     "existing-configurator",
		MinecraftVersion: "1.21.7",
		ServerUrl:        "https://example.invalid/existing.jar",
		ServerSoftware:   "FOLIA",
		SoftwareVersion:  "1.21.7-15",
		RuntimeConfig: []byte(
			"{\n  \"type\": \"java\",\n  \"with\": {\"java_version\": 21}\n}",
		),
		WorkflowSteps: []string{"download", "configure"},
	}
}

func blueprintTestPointer[T any](value T) *T {
	return &value
}
