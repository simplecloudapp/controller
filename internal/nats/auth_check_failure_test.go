package nats

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"

	"github.com/jackc/pgx/v5/pgtype"
)

type fakeNATSPasswordQuerier struct {
	passwords []db.McNetworkPassword
	err       error
}

func (q fakeNATSPasswordQuerier) GetActiveNetworkPasswords(context.Context, pgtype.UUID) ([]db.McNetworkPassword, error) {
	return q.passwords, q.err
}

// The auth callout answers "internal error" when it could not check the
// credentials, and "invalid credentials" only when it checked and rejected them.
func TestAuthServiceAnswersInvalidCredentialsOnlyForRejectedCredentials(t *testing.T) {
	const networkID = "123e4567-e89b-12d3-a456-426614174000"
	appJWT := signedAppJWT(t)
	keySetUnavailable := fmt.Errorf("%w: failed to get JWKS", auth.ErrNetworkCredentialValidation)

	tests := []struct {
		name        string
		networkID   string
		credential  string
		verifierErr error
		queryErr    error
		wantErr     string
	}{
		{
			name:        "key set cannot be fetched",
			networkID:   networkID,
			credential:  appJWT,
			verifierErr: keySetUnavailable,
			wantErr:     "internal error",
		},
		{
			name:       "password lookup fails",
			networkID:  networkID,
			credential: "network-password",
			queryErr:   errors.New("database unavailable"),
			wantErr:    "internal error",
		},
		{
			name:       "wrong password",
			networkID:  networkID,
			credential: "network-password",
			wantErr:    "invalid credentials",
		},
		{
			name:       "password with malformed network ID",
			networkID:  "not-a-uuid",
			credential: "network-password",
			wantErr:    "invalid credentials",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := fakeNATSPasswordQuerier{err: tt.queryErr}
			verifier := &fakeNATSJWTVerifier{err: tt.verifierErr}
			authenticator := auth.NewNetworkCredentialAuthenticator(queries, nil, verifier)
			service := newTestAuthService(t, authenticator)
			request := newTestAuthRequest(t, tt.networkID, tt.credential)

			_, err := service.authorizationHandler.handler(request)

			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("handler() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// The broker gives every network ID it sees its own limits, so one network must
// not be able to log in under several spellings of its ID.
func TestAuthServiceAcceptsOnlyNormalSpellingOfNetworkID(t *testing.T) {
	const networkID = "e23e4567-e89b-12d3-a456-42661417abcd"
	queries := fakeNATSPasswordQuerier{passwords: []db.McNetworkPassword{
		{PasswordSha256: networkpassword.Hash("network-password")},
	}}
	service := newTestAuthService(t, auth.NewNetworkCredentialAuthenticator(queries, nil, nil))

	claims, err := service.authorizationHandler.handler(newTestAuthRequest(t, networkID, "network-password"))
	if err != nil {
		t.Fatalf("handler() error = %v", err)
	}
	if claims.Name != networkID {
		t.Fatalf("claims.Name = %q, want %q", claims.Name, networkID)
	}

	otherSpellings := []string{
		strings.ToUpper(networkID),
		strings.ReplaceAll(networkID, "-", ""),
		"{" + networkID + "}",
		"x" + networkID + "y",
		"urn:uuid:" + networkID,
	}
	for _, spelling := range otherSpellings {
		t.Run(spelling, func(t *testing.T) {
			_, err := service.authorizationHandler.handler(newTestAuthRequest(t, spelling, "network-password"))
			if err == nil || err.Error() != "invalid credentials" {
				t.Fatalf("handler() error = %v, want invalid credentials", err)
			}
		})
	}
}
