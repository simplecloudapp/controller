package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type scopedLoaderResource struct{}

func TestLoadResourceForNetworkPreservesLookupErrors(t *testing.T) {
	tests := []struct {
		name       string
		queryError error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "not found",
			queryError: pgx.ErrNoRows,
			wantStatus: http.StatusNotFound,
			wantBody:   "{\"error\":\"Resource not found\"}\n",
		},
		{
			name:       "internal query failure",
			queryError: errors.New("database unavailable"),
			wantStatus: http.StatusInternalServerError,
			wantBody:   "{\"error\":\"Failed to retrieve resource\"}\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			scopedRequest := &HTTPNetworkScopedRequest{}

			resource, ok := loadResourceForNetwork(
				t.Context(),
				recorder,
				scopedRequest,
				pgtype.UUID{},
				func(context.Context, pgtype.UUID) (scopedLoaderResource, error) {
					return scopedLoaderResource{}, tt.queryError
				},
				"Resource not found",
				"Failed to retrieve resource",
			)

			if ok {
				t.Fatal("loadResourceForNetwork() ok = true, want false")
			}
			if resource != nil {
				t.Fatalf("loadResourceForNetwork() resource = %#v, want nil", resource)
			}
			if recorder.Code != tt.wantStatus {
				t.Fatalf("loadResourceForNetwork() status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			if recorder.Body.String() != tt.wantBody {
				t.Fatalf("loadResourceForNetwork() body = %q, want %q", recorder.Body.String(), tt.wantBody)
			}
		})
	}
}
