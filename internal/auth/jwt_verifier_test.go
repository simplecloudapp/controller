package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	testJWTIssuer    = "https://auth.example.test"
	testJWTAudience  = "https://controller.example.test"
	testLegacyJWTURL = "https://dashboard.example.test"
	testJWTKeyID     = "test-key"
)

func TestJWTVerifierAcceptsValidToken(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"id":  "user-1",
		"iss": testJWTIssuer,
		"aud": testJWTAudience,
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	claims, err := verifier.VerifyToken(context.Background(), token)
	if err != nil {
		t.Fatalf("VerifyToken() error = %v", err)
	}
	if claims.ID != "user-1" {
		t.Fatalf("claims.ID = %q, want user-1", claims.ID)
	}
	if claims.ExpiresAt == 0 {
		t.Fatal("claims.ExpiresAt = 0, want populated expiry")
	}
}

func TestJWTVerifierRejectsTokenMissingExpiry(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": testJWTAudience,
	})

	_, err := verifier.VerifyToken(context.Background(), token)
	if err == nil || !strings.Contains(err.Error(), "token missing required exp claim") {
		t.Fatalf("VerifyToken() error = %v, want missing exp error", err)
	}
}

func TestJWTVerifierRejectsExpiredToken(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": testJWTAudience,
		"exp": time.Now().Add(-2 * time.Hour).Unix(),
	})

	_, err := verifier.VerifyToken(context.Background(), token)
	if err == nil {
		t.Fatal("VerifyToken() error = nil, want expired token error")
	}
}

func TestJWTVerifierRejectsWrongAudience(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": "https://other.example.test",
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	_, err := verifier.VerifyToken(context.Background(), token)
	if err == nil {
		t.Fatal("VerifyToken() error = nil, want audience error")
	}
}

func TestJWTVerifierAcceptsAudienceArray(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": []string{"https://other.example.test", testJWTAudience},
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	if _, err := verifier.VerifyToken(context.Background(), token); err != nil {
		t.Fatalf("VerifyToken() error = %v", err)
	}
}

func TestJWTVerifierAcceptsAnyConfiguredIssuerAndAudience(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t, testJWTIssuer, testJWTAudience, testLegacyJWTURL)
	token := signer.sign(t, map[string]any{
		"iss": testLegacyJWTURL,
		"aud": testLegacyJWTURL,
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	if _, err := verifier.VerifyToken(context.Background(), token); err != nil {
		t.Fatalf("VerifyToken() error = %v", err)
	}
}

func TestJWTVerifierNormalizesConfiguredURLs(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t, "  "+testJWTIssuer+"/ ", testJWTAudience+"/")
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": testJWTAudience,
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	if _, err := verifier.VerifyToken(context.Background(), token); err != nil {
		t.Fatalf("VerifyToken() error = %v", err)
	}
}

type closeErrorReadCloser struct {
	io.Reader
	err        error
	closeCalls int
}

func (r *closeErrorReadCloser) Close() error {
	r.closeCalls++
	return r.err
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestJWTVerifierCachesKeySetWhenResponseBodyCloseFails(t *testing.T) {
	closeErr := errors.New("close JWKS body")
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	keySetJSON, err := json.Marshal(jose.JSONWebKeySet{
		Keys: []jose.JSONWebKey{{
			Key:       publicKey,
			KeyID:     testJWTKeyID,
			Algorithm: string(jose.EdDSA),
			Use:       "sig",
		}},
	})
	if err != nil {
		t.Fatalf("marshal key set: %v", err)
	}
	requestCount := 0
	responseBody := &closeErrorReadCloser{
		Reader: strings.NewReader(string(keySetJSON)),
		err:    closeErr,
	}
	verifier := &JWTVerifier{
		jwksURL:       "https://auth.example.test/api/auth/jwks",
		cacheDuration: time.Hour,
		httpClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				requestCount++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       responseBody,
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	keySet, err := verifier.fetchKeySet(context.Background())
	if err != nil {
		t.Fatalf("fetchKeySet() error = %v, want nil", err)
	}
	if keySet == nil {
		t.Fatal("fetchKeySet() key set = nil, want decoded key set")
	}
	if verifier.keySet != keySet {
		t.Fatalf("cached key set = %#v, want returned key set %#v", verifier.keySet, keySet)
	}

	cached, err := verifier.fetchKeySet(context.Background())
	if err != nil {
		t.Fatalf("cached fetchKeySet() error = %v, want nil", err)
	}
	if cached != keySet {
		t.Fatalf("cached fetchKeySet() key set = %#v, want %#v", cached, keySet)
	}
	if requestCount != 1 {
		t.Fatalf("JWKS request count = %d, want 1", requestCount)
	}
	if responseBody.closeCalls != 1 {
		t.Fatalf("response body close calls = %d, want 1", responseBody.closeCalls)
	}
}

type testJWTSigner struct {
	privateKey ed25519.PrivateKey
}

func newTestJWTVerifier(t *testing.T, allowedURLs ...string) (*JWTVerifier, *testJWTSigner) {
	t.Helper()
	if len(allowedURLs) == 0 {
		allowedURLs = []string{testJWTIssuer, testJWTAudience}
	}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	keySet := jose.JSONWebKeySet{
		Keys: []jose.JSONWebKey{
			{
				Key:       publicKey,
				KeyID:     testJWTKeyID,
				Algorithm: string(jose.EdDSA),
				Use:       "sig",
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/jwks" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(keySet); err != nil {
			t.Fatalf("encode JWKS: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	verifier, err := NewJWTVerifier(server.URL, allowedURLs)
	if err != nil {
		t.Fatalf("NewJWTVerifier() error = %v", err)
	}
	return verifier, &testJWTSigner{privateKey: privateKey}
}

func (s *testJWTSigner) sign(t *testing.T, claims map[string]any) string {
	t.Helper()

	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.EdDSA, Key: s.privateKey},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader(jose.HeaderKey("kid"), testJWTKeyID),
	)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	object, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	token, err := object.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize token: %v", err)
	}
	return token
}

func TestJWTVerifierReportsUnavailableKeySetAsValidationError(t *testing.T) {
	_, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": testJWTIssuer,
		"aud": testJWTAudience,
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	unavailableAuthServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unavailableAuthServer.Close)
	verifier, err := NewJWTVerifier(unavailableAuthServer.URL, []string{testJWTIssuer, testJWTAudience})
	if err != nil {
		t.Fatalf("NewJWTVerifier() error = %v", err)
	}

	_, err = verifier.VerifyToken(context.Background(), token)

	if !errors.Is(err, ErrNetworkCredentialValidation) {
		t.Fatalf("VerifyToken() error = %v, want ErrNetworkCredentialValidation", err)
	}
}

func TestJWTVerifierDoesNotReportRejectedTokenAsValidationError(t *testing.T) {
	verifier, signer := newTestJWTVerifier(t)
	token := signer.sign(t, map[string]any{
		"iss": "https://unknown-issuer.example.test",
		"aud": testJWTAudience,
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	_, err := verifier.VerifyToken(context.Background(), token)

	if err == nil {
		t.Fatal("VerifyToken() error = nil, want a rejected token")
	}
	if errors.Is(err, ErrNetworkCredentialValidation) {
		t.Fatalf("VerifyToken() error = %v, want it not to be a validation error", err)
	}
}
