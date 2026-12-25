package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"github.com/go-jose/go-jose/v4"
)

// A network-scoped route answers 401 only when the credentials were checked
// and rejected. When the check itself fails, it answers 5xx so the client
// retries instead of treating its credentials as rejected.
func TestNetworkScopedRequestAnswers401OnlyForRejectedCredentials(t *testing.T) {
	const storedPassword = "correct-password"

	tests := []struct {
		name           string
		networkID      string
		password       string
		queryErr       error
		wantStatus     int
		wantError      string
		wantQueryCalls int
		wantEventError string
	}{
		{
			name:           "password lookup fails",
			networkID:      registerAuthNetworkID,
			password:       storedPassword,
			queryErr:       errors.New("database unavailable"),
			wantStatus:     http.StatusInternalServerError,
			wantError:      "Failed to verify credentials",
			wantQueryCalls: 1,
			wantEventError: wideEventErrorTypeService,
		},
		{
			name:           "password lookup times out",
			networkID:      registerAuthNetworkID,
			password:       storedPassword,
			queryErr:       context.DeadlineExceeded,
			wantStatus:     http.StatusGatewayTimeout,
			wantError:      "Request timed out",
			wantQueryCalls: 1,
			wantEventError: wideEventErrorTypeTimeout,
		},
		{
			name:           "wrong password",
			networkID:      registerAuthNetworkID,
			password:       "wrong-password",
			wantStatus:     http.StatusUnauthorized,
			wantError:      "invalid credentials",
			wantQueryCalls: 1,
			wantEventError: "client_error",
		},
		{
			name:           "malformed network ID",
			networkID:      "not-a-uuid",
			password:       storedPassword,
			wantStatus:     http.StatusUnauthorized,
			wantError:      "invalid credentials: invalid network ID",
			wantEventError: "client_error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := authenticatedNetworkQueries(t, storedPassword)
			queries.err = tt.queryErr
			server := &HTTPServer{networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil)}
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/serverhosts/verify", nil)
			request.Header.Set("X-Network-ID", tt.networkID)
			request.Header.Set(networkCredentialHeaderName, tt.password)
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/serverhosts/verify")
			recorder := httptest.NewRecorder()

			_, loaded := server.loadNetworkScopedRequest(NewResponseCapture(recorder, event), request)

			if loaded {
				t.Fatal("loadNetworkScopedRequest() loaded the request, want an authentication failure")
			}
			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{"error": tt.wantError})
			if queries.calls != tt.wantQueryCalls {
				t.Fatalf("password query calls = %d, want %d", queries.calls, tt.wantQueryCalls)
			}
			if event.ErrorType != tt.wantEventError {
				t.Fatalf("wide-event error type = %q, want %q", event.ErrorType, tt.wantEventError)
			}
		})
	}
}

type failingTokenVerifier struct {
	err error
}

func (v failingTokenVerifier) VerifyToken(context.Context, string) (*auth.Claims, error) {
	return nil, v.err
}

// Admin access requires a JWT, so on the admin network list a key set that
// cannot be fetched must answer 5xx, and a rejected token must keep its 401.
func TestListAllNetworksAnswers401OnlyForRejectedToken(t *testing.T) {
	tests := []struct {
		name        string
		verifierErr error
		wantStatus  int
		wantError   string
	}{
		{
			name:        "key set cannot be fetched",
			verifierErr: fmt.Errorf("%w: failed to get JWKS", auth.ErrNetworkCredentialValidation),
			wantStatus:  http.StatusInternalServerError,
			wantError:   "Failed to verify credentials",
		},
		{
			name:        "token rejected",
			verifierErr: errors.New("token expired"),
			wantStatus:  http.StatusUnauthorized,
			wantError:   "invalid JWT: token expired",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier := failingTokenVerifier{err: tt.verifierErr}
			server := &HTTPServer{networkAuthenticator: auth.NewNetworkCredentialAuthenticator(nil, nil, verifier)}
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/admin/networks", nil)
			request.Header.Set("Authorization", "Bearer some-token")
			recorder := httptest.NewRecorder()

			server.ListAllNetworks(recorder, request)

			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{"error": tt.wantError})
		})
	}
}

// VerifyNetwork accepts a JWT as the credential too, so a key set that cannot
// be fetched must answer 500 there, and a rejected token must keep its 401.
func TestVerifyNetworkAnswers401OnlyForRejectedToken(t *testing.T) {
	tests := []struct {
		name        string
		verifierErr error
		wantStatus  int
		wantMessage string
	}{
		{
			name:        "key set cannot be fetched",
			verifierErr: fmt.Errorf("%w: failed to get JWKS", auth.ErrNetworkCredentialValidation),
			wantStatus:  http.StatusInternalServerError,
			wantMessage: "Internal server error",
		},
		{
			name:        "token rejected",
			verifierErr: errors.New("token expired"),
			wantStatus:  http.StatusUnauthorized,
			wantMessage: "Invalid network credentials",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier := failingTokenVerifier{err: tt.verifierErr}
			server := &HTTPServer{networkAuthenticator: auth.NewNetworkCredentialAuthenticator(nil, nil, verifier)}
			requestBody, err := json.Marshal(models.VerifyNetworkRequest{
				NetworkID:       registerAuthNetworkID,
				NetworkPassword: signedTestJWT(t),
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/networks/verify", bytes.NewReader(requestBody))
			recorder := httptest.NewRecorder()

			server.VerifyNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{
				"valid":   false,
				"message": tt.wantMessage,
			})
		})
	}
}

// signedTestJWT returns a token that parses as a signed JWT, so a network
// credential reaches JWT verification instead of the password lookup.
func signedTestJWT(t *testing.T) string {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: privateKey}, nil)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	signed, err := signer.Sign([]byte(`{}`))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize token: %v", err)
	}
	return token
}
