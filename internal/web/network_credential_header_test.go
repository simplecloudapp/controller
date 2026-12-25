package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestNetworkCredentialHeaderPrefersCurrentSpelling(t *testing.T) {
	tests := []struct {
		name       string
		credential string
		deprecated string
		want       string
	}{
		{
			name:       "current header only",
			credential: "current-value",
			want:       "current-value",
		},
		{
			name:       "deprecated header only",
			deprecated: "deprecated-value",
			want:       "deprecated-value",
		},
		{
			name:       "both headers prefers current",
			credential: "current-value",
			deprecated: "deprecated-value",
			want:       "current-value",
		},
		{
			name: "neither header",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/servers", nil)
			if tt.credential != "" {
				req.Header.Set(networkCredentialHeaderName, tt.credential)
			}
			if tt.deprecated != "" {
				req.Header.Set(deprecatedNetworkCredentialHeaderName, tt.deprecated)
			}

			if got := networkCredentialHeader(req); got != tt.want {
				t.Fatalf("networkCredentialHeader() = %q; want %q", got, tt.want)
			}
		})
	}
}

// authenticateUser must reach password authentication for both header
// spellings. With no authenticator configured, getting past header extraction
// surfaces a distinct error from the "header is required" rejection, which is
// what separates "the header was read" from "the header was ignored".
func TestAuthenticateUserAcceptsBothCredentialHeaders(t *testing.T) {
	const notConfigured = "network credential authenticator not configured"

	tests := []struct {
		name    string
		header  string
		wantErr string
	}{
		{
			name:    "current header",
			header:  networkCredentialHeaderName,
			wantErr: notConfigured,
		},
		{
			name:    "deprecated header",
			header:  deprecatedNetworkCredentialHeaderName,
			wantErr: notConfigured,
		},
		{
			name:    "no credential header",
			wantErr: "authorization header or X-Network-Credential header is required",
		},
	}

	server := &HTTPServer{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/servers", nil)
			req.Header.Set("X-Network-ID", "123e4567-e89b-12d3-a456-426614174000")
			if tt.header != "" {
				req.Header.Set(tt.header, "network-password-value")
			}

			_, err := server.authenticateUser(req)
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Error() != tt.wantErr {
				t.Fatalf("error = %q; want %q", err.Error(), tt.wantErr)
			}
			if tt.header == "" && !errors.Is(err, errNetworkCredentialRequired) {
				t.Fatalf("error = %v; want errNetworkCredentialRequired", err)
			}
		})
	}
}

func TestAuthenticateAndAuthorizeMissingCredentialResponse(t *testing.T) {
	server := &HTTPServer{}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/servers", nil)
	event := wideevent.NewHTTPEvent(http.MethodGet, "/v0/servers")
	recorder := httptest.NewRecorder()
	rec := NewResponseCapture(recorder, event)

	_, err := server.authenticateAndAuthorize(rec, req, testUUID1)
	if err == nil {
		t.Fatal("expected authentication to fail")
	}
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; want %d", recorder.Code, http.StatusUnauthorized)
	}
	response := decodeErrorResponse(t, recorder)
	const wantMessage = "Authorization header or X-Network-Credential header is required"
	if response.Error != wantMessage {
		t.Fatalf("response error = %q; want %q", response.Error, wantMessage)
	}
	if event.ErrorMessage != wantMessage {
		t.Fatalf("wide-event error = %q; want %q", event.ErrorMessage, wantMessage)
	}
}

func TestListAllNetworksMissingCredentialResponse(t *testing.T) {
	server := &HTTPServer{}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/admin/networks", nil)
	event := wideevent.NewHTTPEvent(http.MethodGet, "/v0/admin/networks")
	recorder := httptest.NewRecorder()
	rec := NewResponseCapture(recorder, event)

	server.ListAllNetworks(rec, req)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; want %d", recorder.Code, http.StatusUnauthorized)
	}
	const wantBody = "{\"error\":\"Authorization header or X-Network-Credential header is required\"}\n"
	if recorder.Body.String() != wantBody {
		t.Fatalf("body = %q; want %q", recorder.Body.String(), wantBody)
	}
	const wantMessage = "Authorization header or X-Network-Credential header is required"
	if event.ErrorMessage != wantMessage {
		t.Fatalf("wide-event error = %q; want %q", event.ErrorMessage, wantMessage)
	}
}

func TestPublicAuthenticationErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "missing credential",
			err:  errNetworkCredentialRequired,
			want: networkCredentialRequiredPublicMessage,
		},
		{
			name: "wrapped missing credential",
			err:  fmt.Errorf("authenticate request: %w", errNetworkCredentialRequired),
			want: networkCredentialRequiredPublicMessage,
		},
		{
			name: "unrelated authentication error",
			err:  errors.New("invalid credentials"),
			want: "invalid credentials",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := publicAuthenticationErrorMessage(tt.err); got != tt.want {
				t.Fatalf("publicAuthenticationErrorMessage() = %q; want %q", got, tt.want)
			}
		})
	}
}

func TestGetRequiredUUIDParamWithAlias(t *testing.T) {
	const (
		currentID    = "123e4567-e89b-12d3-a456-426614174000"
		deprecatedID = "223e4567-e89b-12d3-a456-426614174001"
	)

	tests := []struct {
		name    string
		query   string
		want    string
		wantOK  bool
		wantMsg string
	}{
		{
			name:   "current param only",
			query:  "?password_id=" + currentID,
			want:   currentID,
			wantOK: true,
		},
		{
			name:   "deprecated param only",
			query:  "?secret_id=" + deprecatedID,
			want:   deprecatedID,
			wantOK: true,
		},
		{
			name:   "both params prefers current",
			query:  "?password_id=" + currentID + "&secret_id=" + deprecatedID,
			want:   currentID,
			wantOK: true,
		},
		{
			name:    "neither param",
			query:   "",
			wantOK:  false,
			wantMsg: "Password ID is required",
		},
		{
			name:    "invalid current param",
			query:   "?password_id=not-a-uuid",
			wantOK:  false,
			wantMsg: "Invalid Password ID format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/v0/networks/passwords"+tt.query, nil)
			rec := httptest.NewRecorder()

			got, ok := getRequiredUUIDParamWithAlias(rec, req, "password_id", "secret_id")
			if ok != tt.wantOK {
				t.Fatalf("ok = %v; want %v", ok, tt.wantOK)
			}
			if !tt.wantOK {
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d; want %d", rec.Code, http.StatusBadRequest)
				}
				if !strings.Contains(rec.Body.String(), tt.wantMsg) {
					t.Fatalf("body = %q; want it to contain %q", rec.Body.String(), tt.wantMsg)
				}
				return
			}
			if got.String() != tt.want {
				t.Fatalf("uuid = %q; want %q", got.String(), tt.want)
			}
		})
	}
}

func TestAuthenticateUserCarriesAPIKeyIDForPasswordAuth(t *testing.T) {
	const (
		networkID = "123e4567-e89b-12d3-a456-426614174000"
		password  = "network-password"
		keyID     = "0f8fad5b-d9cb-469f-a165-70867728950e"
	)
	queries := authenticatedNetworkQueries(t, password)
	queries.passwords[0].ID = pgtype.UUID{Bytes: uuid.MustParse(keyID), Valid: true}
	server := &HTTPServer{networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil)}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/servers", nil)
	req.Header.Set("X-Network-ID", networkID)
	req.Header.Set(networkCredentialHeaderName, password)

	result, err := server.authenticateUser(req)
	if err != nil {
		t.Fatalf("authenticateUser() error = %v", err)
	}
	if result.APIKeyID != keyID {
		t.Fatalf("APIKeyID = %q, want %q", result.APIKeyID, keyID)
	}
	if !result.IsFullAccess {
		t.Fatal("password auth should keep full access")
	}
}
