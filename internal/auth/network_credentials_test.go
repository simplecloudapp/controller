package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	testNetworkID = "123e4567-e89b-12d3-a456-426614174000"
	testAPIKeyID  = "0f8fad5b-d9cb-469f-a165-70867728950e"
)

type fakeJWTVerifier struct {
	claims *Claims
	err    error
	calls  int
}

func (f *fakeJWTVerifier) VerifyToken(_ context.Context, _ string) (*Claims, error) {
	f.calls++
	return f.claims, f.err
}

type fakeNetworkPasswordQuerier struct {
	passwords []db.McNetworkPassword
	err       error
	calls     int
}

func (f *fakeNetworkPasswordQuerier) GetActiveNetworkPasswords(_ context.Context, _ pgtype.UUID) ([]db.McNetworkPassword, error) {
	f.calls++
	return f.passwords, f.err
}

func TestNetworkCredentialAuthenticatorAuthenticatesNetworkPassword(t *testing.T) {
	password := "password-value"
	queries := &fakeNetworkPasswordQuerier{
		passwords: []db.McNetworkPassword{{
			ID:             pgtype.UUID{Bytes: uuid.MustParse(testAPIKeyID), Valid: true},
			PasswordSha256: networkpassword.Hash(password),
		}},
	}
	authenticator := NewNetworkCredentialAuthenticator(queries, nil, nil)

	result, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID, password)
	if err != nil {
		t.Fatalf("AuthenticateNetworkCredential() error = %v", err)
	}
	if result.Method != NetworkCredentialMethodPassword {
		t.Fatalf("method = %q, want %q", result.Method, NetworkCredentialMethodPassword)
	}
	if !result.IsFullAccess {
		t.Fatal("network password auth should grant full access")
	}
	if result.NetworkID != testNetworkID {
		t.Fatalf("networkID = %q, want %q", result.NetworkID, testNetworkID)
	}
	if result.APIKeyID != testAPIKeyID {
		t.Fatalf("APIKeyID = %q, want %q", result.APIKeyID, testAPIKeyID)
	}
	if queries.calls != 1 {
		t.Fatalf("query calls = %d, want 1", queries.calls)
	}
}

func TestNetworkCredentialAuthenticatorAuthenticatesJWTForNetwork(t *testing.T) {
	token := signedJWT(t)
	verifier := &fakeJWTVerifier{
		claims: &Claims{
			ID:        "user-1",
			ExpiresAt: 12345,
			Organizations: []Organization{
				{NetworkID: testNetworkID},
			},
		},
	}
	queries := &fakeNetworkPasswordQuerier{}
	authenticator := NewNetworkCredentialAuthenticator(queries, nil, verifier)

	result, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID, token)
	if err != nil {
		t.Fatalf("AuthenticateNetworkCredential() error = %v", err)
	}
	if result.Method != NetworkCredentialMethodJWT {
		t.Fatalf("method = %q, want %q", result.Method, NetworkCredentialMethodJWT)
	}
	if result.UserID != "user-1" {
		t.Fatalf("userID = %q, want user-1", result.UserID)
	}
	if result.JWTExpiresAt != 12345 {
		t.Fatalf("JWTExpiresAt = %d, want 12345", result.JWTExpiresAt)
	}
	if result.NetworkID != testNetworkID {
		t.Fatalf("networkID = %q, want %q", result.NetworkID, testNetworkID)
	}
	if result.APIKeyID != "" {
		t.Fatalf("APIKeyID = %q, want empty for JWT auth", result.APIKeyID)
	}
	if queries.calls != 0 {
		t.Fatalf("query calls = %d, want 0", queries.calls)
	}
}

func TestNetworkCredentialAuthenticatorRejectsJWTWithInvalidNetworkID(t *testing.T) {
	token := signedJWT(t)
	verifier := &fakeJWTVerifier{
		claims: &Claims{
			ID: "user-1",
			Organizations: []Organization{
				{NetworkID: testNetworkID + ".>"},
			},
		},
	}
	authenticator := NewNetworkCredentialAuthenticator(nil, nil, verifier)

	_, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID+".>", token)
	if !errors.Is(err, ErrInvalidNetworkCredentials) {
		t.Fatalf("error = %v, want ErrInvalidNetworkCredentials", err)
	}
	if verifier.calls != 0 {
		t.Fatalf("verifier calls = %d, want 0", verifier.calls)
	}
}

func TestNetworkCredentialAuthenticatorRejectsJWTWithoutNetworkAccess(t *testing.T) {
	token := signedJWT(t)
	authenticator := NewNetworkCredentialAuthenticator(nil, nil, &fakeJWTVerifier{
		claims: &Claims{
			ID: "user-1",
			Organizations: []Organization{
				{NetworkID: "00000000-0000-0000-0000-000000000000"},
			},
		},
	})

	_, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID, token)
	if !errors.Is(err, ErrNetworkAccessDenied) {
		t.Fatalf("error = %v, want ErrNetworkAccessDenied", err)
	}
}

func TestNetworkCredentialAuthenticatorRejectsInvalidNetworkPassword(t *testing.T) {
	authenticator := NewNetworkCredentialAuthenticator(&fakeNetworkPasswordQuerier{
		passwords: []db.McNetworkPassword{{PasswordSha256: networkpassword.Hash("other-password")}},
	}, nil, nil)

	_, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID, "wrong-password")
	if !errors.Is(err, ErrInvalidNetworkCredentials) {
		t.Fatalf("error = %v, want ErrInvalidNetworkCredentials", err)
	}
}

func signedJWT(t *testing.T) string {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: privateKey}, nil)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}

	object, err := signer.Sign([]byte(`{"sub":"user-1"}`))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	token, err := object.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize token: %v", err)
	}
	return token
}

func TestNetworkCredentialAuthenticatorReportsPasswordLookupFailureAsValidationError(t *testing.T) {
	queries := &fakeNetworkPasswordQuerier{err: errors.New("database unavailable")}
	authenticator := NewNetworkCredentialAuthenticator(queries, nil, nil)

	_, err := authenticator.AuthenticateNetworkCredential(context.Background(), testNetworkID, "password-value")

	if !errors.Is(err, ErrNetworkCredentialValidation) {
		t.Fatalf("error = %v, want ErrNetworkCredentialValidation", err)
	}
	if errors.Is(err, ErrInvalidNetworkCredentials) {
		t.Fatalf("error = %v, want it not to claim the credentials are invalid", err)
	}
}

func TestNetworkCredentialAuthenticatorRejectsPasswordWithMalformedNetworkID(t *testing.T) {
	queries := &fakeNetworkPasswordQuerier{}
	authenticator := NewNetworkCredentialAuthenticator(queries, nil, nil)

	_, err := authenticator.AuthenticateNetworkCredential(context.Background(), "not-a-uuid", "password-value")

	if !errors.Is(err, ErrInvalidNetworkCredentials) {
		t.Fatalf("error = %v, want ErrInvalidNetworkCredentials", err)
	}
	if queries.calls != 0 {
		t.Fatalf("query calls = %d, want 0", queries.calls)
	}
}

func TestNetworkCredentialAuthenticatorDoesNotCallUncheckedJWTInvalid(t *testing.T) {
	verifierErr := fmt.Errorf("%w: failed to get JWKS", ErrNetworkCredentialValidation)
	authenticator := NewNetworkCredentialAuthenticator(nil, nil, &fakeJWTVerifier{err: verifierErr})

	_, err := authenticator.AuthenticateJWT(context.Background(), "token")

	if !errors.Is(err, ErrNetworkCredentialValidation) {
		t.Fatalf("error = %v, want ErrNetworkCredentialValidation", err)
	}
	if strings.HasPrefix(err.Error(), "invalid JWT") {
		t.Fatalf("error = %q, want it not to claim the token is invalid", err)
	}
}
