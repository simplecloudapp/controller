package web

import (
	"context"
	"controller-v2/internal/models"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONBodyAllowUnknownFieldsIgnoresExtraFields(t *testing.T) {
	tests := []struct {
		name string
		dst  any
	}{
		{
			name: "server group",
			dst:  &models.UpdateServerGroupRequest{},
		},
		{
			name: "persistent server",
			dst:  &models.UpdatePersistentServerRequest{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"name":"survival","plugins":[{"plugin_name":"Essentials","required":true}],"plugin_collection_ids":["collection-1"],"future_field":true}`
			request := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v0/resources", strings.NewReader(body))
			writer := httptest.NewRecorder()

			if err := decodeJSONBodyAllowUnknownFields(writer, request, tt.dst); err != nil {
				t.Fatalf("decodeJSONBodyAllowUnknownFields() error = %v", err)
			}
		})
	}
}
