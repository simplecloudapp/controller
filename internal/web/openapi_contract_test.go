package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPublishedOpenAPIContract(t *testing.T) {
	mux := http.NewServeMux()
	(&HTTPServer{}).SetupSwagger(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/openapi/doc.json", nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected specification response: %d %s", response.Code, response.Header().Get("Content-Type"))
	}
	var spec struct {
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Components struct {
			SecuritySchemes map[string]struct {
				Type   string `json:"type"`
				Scheme string `json:"scheme"`
				In     string `json:"in"`
				Name   string `json:"name"`
			} `json:"securitySchemes"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			OperationID string                `json:"operationId"`
			Security    []map[string][]string `json:"security"`
			Parameters  []struct {
				Name     string `json:"name"`
				In       string `json:"in"`
				Required bool   `json:"required"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if len(spec.Servers) != 1 || spec.Servers[0].URL != "https://controller.simplecloud.app/" {
		t.Fatalf("incorrect public API server: %+v", spec.Servers)
	}
	bearer := spec.Components.SecuritySchemes["BearerAuth"]
	if bearer.Type != "http" || bearer.Scheme != "bearer" {
		t.Fatalf("invalid bearer scheme: %+v", bearer)
	}
	for _, name := range []string{"NetworkCredential", "NetworkJWT"} {
		scheme := spec.Components.SecuritySchemes[name]
		if scheme.Type != "apiKey" || scheme.In != "header" || scheme.Name != networkCredentialHeaderName {
			t.Fatalf("invalid %s scheme: %+v", name, scheme)
		}
	}
	ids := map[string]string{}
	for path, methods := range spec.Paths {
		for method, operation := range methods {
			key := method + " " + path
			if operation.OperationID == "" {
				t.Fatalf("%s has no operation ID", key)
			}
			if previous, exists := ids[operation.OperationID]; exists {
				t.Fatalf("%s and %s share operation ID %s", previous, key, operation.OperationID)
			}
			ids[operation.OperationID] = key
			var wantSecurity []map[string][]string
			if path != "/v0/networks/verify" && path != "/v0/ip" {
				credential := "NetworkCredential"
				if path == "/v0/admin/networks" {
					credential = "NetworkJWT"
				}
				wantSecurity = []map[string][]string{{"BearerAuth": {}}, {credential: {}}}
			}
			if path == "/v0/network-state" {
				wantSecurity = []map[string][]string{{"NetworkCredential": {}}}
			}
			if !reflect.DeepEqual(operation.Security, wantSecurity) {
				t.Errorf("%s security = %v; want %v", key, operation.Security, wantSecurity)
			}
			networkHeaderFound := false
			for _, parameter := range operation.Parameters {
				if parameter.In != "header" {
					continue
				}
				if parameter.Name == networkCredentialHeaderName {
					t.Errorf("%s duplicates credential scheme as a header parameter", key)
				}
				if parameter.Name == "X-Network-ID" {
					networkHeaderFound = true
					if parameter.Required != (path != "/v0/networks/register") {
						t.Errorf("%s has incorrect network header requirement", key)
					}
				}
			}
			wantNetworkHeader := path != "/v0/networks/verify" && path != "/v0/admin/networks" && path != "/v0/ip"
			if networkHeaderFound != wantNetworkHeader {
				t.Errorf("%s network header present = %v; want %v", key, networkHeaderFound, wantNetworkHeader)
			}
		}
	}
	for _, route := range loadRouteInventory(t) {
		if route.operation == "" {
			continue
		}
		operation, exists := spec.Paths[route.path][strings.ToLower(route.method)]
		if !exists || operation.OperationID != route.operation {
			t.Errorf("%s %s: published operation ID %q does not match registered operation %q", route.method, route.path, operation.OperationID, route.operation)
		}
	}
}
