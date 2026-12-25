package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"controller-v2/internal/models"
)

func TestBuildBlueprintWritePayloadMapsCreateRequest(t *testing.T) {
	req := validBlueprintCreateRequest()
	recorder := httptest.NewRecorder()

	payload, ok := newBlueprintWriteTestRequest().buildBlueprintWritePayload(recorder, req)
	if !ok {
		t.Fatalf("build blueprint payload ok = false; body = %s", recorder.Body)
	}
	if payload == nil {
		t.Fatal("build blueprint payload = nil, want payload")
	}

	gotWithoutRuntime := *payload
	gotWithoutRuntime.RuntimeConfig = nil
	wantWithoutRuntime := blueprintWritePayload{
		Name:             req.Name,
		Configurator:     req.Configurator,
		MinecraftVersion: req.MinecraftVersion,
		ServerURL:        req.ServerURL,
		ServerSoftware:   req.ServerSoftware,
		SoftwareVersion:  req.SoftwareVersion,
		WorkflowSteps:    req.WorkflowSteps,
	}
	if !reflect.DeepEqual(gotWithoutRuntime, wantWithoutRuntime) {
		t.Fatalf("payload without runtime config = %#v, want %#v", gotWithoutRuntime, wantWithoutRuntime)
	}

	var runtimeConfig models.RuntimeConfig
	if err := json.Unmarshal(payload.RuntimeConfig, &runtimeConfig); err != nil {
		t.Fatalf("decode runtime config: %v", err)
	}
	if !reflect.DeepEqual(runtimeConfig, req.RuntimeConfig) {
		t.Fatalf("runtime config = %#v, want %#v", runtimeConfig, req.RuntimeConfig)
	}
}

func TestBuildBlueprintWritePayloadValidatesRequiredFieldsAndASCIINameLength(t *testing.T) {
	tests := []struct {
		name        string
		change      func(*models.CreateBlueprintRequest)
		wantOK      bool
		wantMessage string
	}{
		{
			name: "name required",
			change: func(req *models.CreateBlueprintRequest) {
				req.Name = ""
			},
			wantMessage: "Blueprint name is required",
		},
		{
			name: "configurator required",
			change: func(req *models.CreateBlueprintRequest) {
				req.Configurator = ""
			},
			wantMessage: "Configurator is required",
		},
		{
			name: "Minecraft version required",
			change: func(req *models.CreateBlueprintRequest) {
				req.MinecraftVersion = ""
			},
			wantMessage: "Minecraft version is required",
		},
		{
			name: "server URL required",
			change: func(req *models.CreateBlueprintRequest) {
				req.ServerURL = ""
			},
			wantMessage: "Server URL is required",
		},
		{
			name: "server software required",
			change: func(req *models.CreateBlueprintRequest) {
				req.ServerSoftware = ""
			},
			wantMessage: "Server software is required",
		},
		{
			name: "software version required",
			change: func(req *models.CreateBlueprintRequest) {
				req.SoftwareVersion = ""
			},
			wantMessage: "Software version is required",
		},
		{
			name: "100 ASCII characters accepted",
			change: func(req *models.CreateBlueprintRequest) {
				req.Name = strings.Repeat("a", 100)
			},
			wantOK: true,
		},
		{
			name: "101 ASCII characters rejected",
			change: func(req *models.CreateBlueprintRequest) {
				req.Name = strings.Repeat("a", 101)
			},
			wantMessage: "Blueprint name must be 100 characters or less",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := validBlueprintCreateRequest()
			test.change(&req)
			recorder := httptest.NewRecorder()

			payload, ok := newBlueprintWriteTestRequest().buildBlueprintWritePayload(recorder, req)
			if test.wantOK {
				if !ok {
					t.Fatalf("build blueprint payload ok = false; body = %s", recorder.Body)
				}
				if payload == nil {
					t.Fatal("build blueprint payload = nil, want payload")
				}
				if payload.Name != req.Name {
					t.Fatalf("blueprint name = %q, want %q", payload.Name, req.Name)
				}
				return
			}
			assertBlueprintWriteError(t, recorder, payload, ok, test.wantMessage)
		})
	}
}

func TestBuildBlueprintWritePayloadValidatesNameByUnicodeCodePoints(t *testing.T) {
	tests := []struct {
		name          string
		blueprintName string
		wantOK        bool
		wantMessage   string
	}{
		{
			name:          "100 multibyte code points accepted",
			blueprintName: strings.Repeat("界", 100),
			wantOK:        true,
		},
		{
			name:          "101 multibyte code points rejected",
			blueprintName: strings.Repeat("界", 101),
			wantMessage:   "Blueprint name must be 100 characters or less",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := validBlueprintCreateRequest()
			req.Name = test.blueprintName
			encoded, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("marshal HTTP request: %v", err)
			}
			var decoded models.CreateBlueprintRequest
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("unmarshal HTTP request: %v", err)
			}

			recorder := httptest.NewRecorder()
			payload, ok := newBlueprintWriteTestRequest().buildBlueprintWritePayload(recorder, decoded)

			if test.wantOK {
				if !ok {
					t.Fatalf("build blueprint payload ok = false; body = %s", recorder.Body)
				}
				if payload == nil {
					t.Fatal("build blueprint payload = nil, want payload")
				}
				if payload.Name != test.blueprintName {
					t.Fatalf("blueprint name = %q, want %q", payload.Name, test.blueprintName)
				}
				return
			}
			assertBlueprintWriteError(t, recorder, payload, ok, test.wantMessage)
		})
	}
}

func validBlueprintCreateRequest() models.CreateBlueprintRequest {
	return models.CreateBlueprintRequest{
		Name:             "lobby-blueprint",
		Configurator:     "simplecloud",
		MinecraftVersion: "1.21.8",
		ServerURL:        "https://example.invalid/server.jar",
		ServerSoftware:   "PAPER",
		SoftwareVersion:  "1.21.8-40",
		RuntimeConfig: models.RuntimeConfig{
			Type: "java",
			With: map[string]interface{}{
				"java_version": float64(21),
				"flags":        []interface{}{"-XX:+UseG1GC"},
				"debug":        false,
			},
		},
		WorkflowSteps: []string{"download", "configure"},
	}
}

func newBlueprintWriteTestRequest() *HTTPNetworkScopedRequest {
	return &HTTPNetworkScopedRequest{}
}

func assertBlueprintWriteError(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	payload *blueprintWritePayload,
	ok bool,
	wantMessage string,
) {
	t.Helper()

	if ok {
		t.Fatalf("build blueprint payload ok = true, want false; payload = %#v", payload)
	}
	if payload != nil {
		t.Fatalf("build blueprint payload = %#v, want nil", payload)
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	var response models.ErrorResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if response.Error != wantMessage {
		t.Fatalf("error = %q, want %q", response.Error, wantMessage)
	}
}
