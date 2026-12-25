package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"controller-v2/internal/logger"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"go.uber.org/zap"
)

// JWTVerifier verifies signed access tokens against an authorization server's key set.
type JWTVerifier struct {
	jwksURL       string
	allowedURLs   jwt.Audience
	keySet        *jose.JSONWebKeySet
	keySetMu      sync.RWMutex
	lastFetch     time.Time
	cacheDuration time.Duration
	httpClient    *http.Client
}

var supportedJWTSignatureAlgorithms = []jose.SignatureAlgorithm{
	jose.EdDSA,
	jose.ES256,
	jose.ES384,
	jose.ES512,
	jose.RS256,
	jose.RS384,
	jose.RS512,
	jose.PS256,
	jose.PS384,
	jose.PS512,
}

// NewJWTVerifier creates a verifier that accepts the configured token issuer and audience URLs.
func NewJWTVerifier(authServerURL string, allowedURLs []string) (*JWTVerifier, error) {
	authServerURL = strings.TrimRight(strings.TrimSpace(authServerURL), "/")
	if authServerURL == "" {
		return nil, fmt.Errorf("auth server URL is required")
	}
	if len(allowedURLs) == 0 {
		return nil, fmt.Errorf("at least one allowed JWT URL is required")
	}

	normalizedURLs := make(jwt.Audience, 0, len(allowedURLs))
	for i, allowedURL := range allowedURLs {
		allowedURL = strings.TrimRight(strings.TrimSpace(allowedURL), "/")
		if allowedURL == "" {
			return nil, fmt.Errorf("allowed JWT URL at position %d is empty", i+1)
		}
		if !slices.Contains(normalizedURLs, allowedURL) {
			normalizedURLs = append(normalizedURLs, allowedURL)
		}
	}

	return &JWTVerifier{
		jwksURL:       authServerURL + "/api/auth/jwks",
		allowedURLs:   normalizedURLs,
		cacheDuration: time.Hour,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}, nil
}

// ParseSignedJWT explicitly parses a signed JWT without validating its claims.
func ParseSignedJWT(tokenString string) (*jwt.JSONWebToken, error) {
	return jwt.ParseSigned(tokenString, supportedJWTSignatureAlgorithms)
}

// VerifyToken validates a token's signature, issuer, audience, and expiration.
// When the key set cannot be fetched, the token cannot be checked, so the error
// wraps ErrNetworkCredentialValidation.
func (v *JWTVerifier) VerifyToken(ctx context.Context, tokenString string) (*Claims, error) {
	token, err := ParseSignedJWT(tokenString)
	if err != nil {
		return nil, fmt.Errorf("failed to parse token: %w", err)
	}

	keySet, err := v.getKeySet(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to get JWKS: %w", ErrNetworkCredentialValidation, err)
	}

	var claims Claims
	var stdClaims jwt.Claims
	if err := token.Claims(keySet, &claims, &stdClaims); err != nil {
		return nil, fmt.Errorf("failed to verify token claims: %w", err)
	}

	if stdClaims.Expiry == nil {
		return nil, fmt.Errorf("token missing required exp claim")
	}
	if !slices.Contains(v.allowedURLs, stdClaims.Issuer) {
		return nil, fmt.Errorf("invalid token claims: issuer %q is not allowed", stdClaims.Issuer)
	}
	if err := stdClaims.Validate(jwt.Expected{
		AnyAudience: v.allowedURLs,
		Time:        time.Now(),
	}); err != nil {
		return nil, fmt.Errorf("invalid token claims: %w", err)
	}
	claims.ExpiresAt = stdClaims.Expiry.Time().Unix()

	return &claims, nil
}

func (v *JWTVerifier) getKeySet(ctx context.Context, token *jwt.JSONWebToken) (*jose.JSONWebKeySet, error) {
	v.keySetMu.RLock()
	cached := v.keySet
	lastFetch := v.lastFetch
	v.keySetMu.RUnlock()

	if cached != nil && time.Since(lastFetch) < v.cacheDuration {
		if v.hasMatchingKey(cached, token) {
			return cached, nil
		}
	}

	return v.fetchKeySet(ctx)
}

func (v *JWTVerifier) hasMatchingKey(keySet *jose.JSONWebKeySet, token *jwt.JSONWebToken) bool {
	for _, header := range token.Headers {
		if header.KeyID != "" {
			keys := keySet.Key(header.KeyID)
			if len(keys) > 0 {
				return true
			}
		}
	}
	return len(keySet.Keys) > 0
}

func (v *JWTVerifier) fetchKeySet(ctx context.Context) (*jose.JSONWebKeySet, error) {
	v.keySetMu.Lock()
	defer v.keySetMu.Unlock()

	if v.keySet != nil && time.Since(v.lastFetch) < 5*time.Second {
		return v.keySet, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch JWKS: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.Warn(
				"Failed to close JWKS response body",
				zap.String("operation", "fetch_jwks"),
				zap.String("url", v.jwksURL),
				zap.Error(closeErr),
			)
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read JWKS response: %w", err)
	}

	var fetchedKeySet jose.JSONWebKeySet
	if err := json.Unmarshal(body, &fetchedKeySet); err != nil {
		return nil, fmt.Errorf("failed to parse JWKS: %w", err)
	}

	v.keySet = &fetchedKeySet
	v.lastFetch = time.Now()

	return &fetchedKeySet, nil
}
