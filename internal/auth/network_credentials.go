package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"controller-v2/internal/cache"
	"controller-v2/internal/networkpassword"

	"github.com/google/uuid"
)

var (
	// ErrInvalidNetworkCredentials indicates that a supplied credential was rejected.
	ErrInvalidNetworkCredentials = errors.New("invalid credentials")
	// ErrJWTAuthenticationNotConfigured indicates that no JWT verifier is available.
	ErrJWTAuthenticationNotConfigured = errors.New("JWT authentication not configured")
	// ErrNetworkAccessDenied indicates that an identity cannot access the requested network.
	ErrNetworkAccessDenied = errors.New("network access denied")
	// ErrNetworkCredentialValidation indicates that credential validation could not complete.
	ErrNetworkCredentialValidation = errors.New("network credential validation error")
)

// JWTTokenVerifier verifies a signed token and returns its application claims.
// An error wrapping ErrNetworkCredentialValidation means the token could not be
// checked; any other error means the token was rejected.
type JWTTokenVerifier interface {
	VerifyToken(ctx context.Context, tokenString string) (*Claims, error)
}

// NetworkCredentialMethod identifies how a network credential was authenticated.
type NetworkCredentialMethod string

const (
	// NetworkCredentialMethodJWT identifies JSON Web Token authentication.
	NetworkCredentialMethodJWT NetworkCredentialMethod = "jwt"
	// NetworkCredentialMethodPassword identifies network password authentication.
	NetworkCredentialMethodPassword NetworkCredentialMethod = "password"
)

// NetworkCredentialAuthResult contains the identity and access established by authentication.
// APIKeyID is the matched mc_network_passwords ID for password auth and empty for JWT auth.
type NetworkCredentialAuthResult struct {
	NetworkID    string
	UserID       string
	APIKeyID     string
	Method       NetworkCredentialMethod
	Claims       *Claims
	IsFullAccess bool
	JWTExpiresAt int64
}

// NetworkCredentialAuthenticator validates JWT and password network credentials.
type NetworkCredentialAuthenticator struct {
	passwordChecker *networkpassword.Checker
	jwtVerifier     JWTTokenVerifier
}

// NewNetworkCredentialAuthenticator creates an authenticator with password and optional JWT support.
// A nil jwtVerifier disables JWT authentication. Pass a nil interface, not a nil
// *JWTVerifier: an interface holding a nil pointer is not nil, so JWT would count
// as enabled and VerifyToken would run on the nil pointer.
func NewNetworkCredentialAuthenticator(
	queries networkpassword.Querier,
	authCache *cache.AuthCache,
	jwtVerifier JWTTokenVerifier,
) *NetworkCredentialAuthenticator {
	return &NetworkCredentialAuthenticator{
		passwordChecker: networkpassword.NewChecker(queries, authCache),
		jwtVerifier:     jwtVerifier,
	}
}

// HasJWTVerifier reports whether JWT authentication is configured.
func (a *NetworkCredentialAuthenticator) HasJWTVerifier() bool {
	return a != nil && a.jwtVerifier != nil
}

// AuthenticateJWT verifies a token and returns its authenticated identity.
func (a *NetworkCredentialAuthenticator) AuthenticateJWT(ctx context.Context, token string) (*NetworkCredentialAuthResult, error) {
	if a == nil || a.jwtVerifier == nil {
		return nil, ErrJWTAuthenticationNotConfigured
	}

	claims, err := a.jwtVerifier.VerifyToken(ctx, strings.TrimSpace(token))
	switch {
	case errors.Is(err, ErrNetworkCredentialValidation):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("invalid JWT: %w", err)
	}

	return &NetworkCredentialAuthResult{
		UserID:       claims.ID,
		Method:       NetworkCredentialMethodJWT,
		Claims:       claims,
		JWTExpiresAt: claims.ExpiresAt,
	}, nil
}

// AuthenticateNetworkCredential validates a JWT or password for the requested network.
func (a *NetworkCredentialAuthenticator) AuthenticateNetworkCredential(ctx context.Context, networkID, credential string) (*NetworkCredentialAuthResult, error) {
	networkID = strings.TrimSpace(networkID)
	credential = strings.TrimSpace(credential)
	if networkID == "" || credential == "" {
		return nil, ErrInvalidNetworkCredentials
	}
	// Only a UUID is a network ID. Rejecting anything else here keeps the
	// password lookup from failing on it, which would report "could not check"
	// instead of "rejected", and keeps a JWT claim from granting an ID such as
	// "*" that the NATS permissions would treat as a wildcard.
	if _, err := uuid.Parse(networkID); err != nil {
		return nil, fmt.Errorf("%w: invalid network ID", ErrInvalidNetworkCredentials)
	}

	if a.HasJWTVerifier() {
		if _, err := ParseSignedJWT(credential); err == nil {
			return a.authenticateNetworkJWT(ctx, networkID, credential)
		}
	}

	return a.authenticateNetworkPassword(ctx, networkID, credential)
}

// ForgetNetworkPassword ends the use of a deleted network password that the
// auth cache still accepts.
func (a *NetworkCredentialAuthenticator) ForgetNetworkPassword(ctx context.Context, networkID uuid.UUID, passwordSHA256 []byte) error {
	if a == nil {
		return errors.New("network credential authenticator is required")
	}
	return a.passwordChecker.Forget(ctx, networkID, passwordSHA256)
}

func (a *NetworkCredentialAuthenticator) authenticateNetworkJWT(ctx context.Context, networkID, token string) (*NetworkCredentialAuthResult, error) {
	result, err := a.AuthenticateJWT(ctx, token)
	if err != nil {
		return nil, err
	}
	if !HasAccessToNetwork(result.Claims, networkID) {
		return nil, fmt.Errorf("%w: %s", ErrNetworkAccessDenied, networkID)
	}

	result.NetworkID = networkID
	return result, nil
}

func (a *NetworkCredentialAuthenticator) authenticateNetworkPassword(ctx context.Context, networkID, password string) (*NetworkCredentialAuthResult, error) {
	if a == nil {
		return nil, errors.New("network credential authenticator is required")
	}

	keyID, valid, err := a.passwordChecker.Validate(ctx, networkID, password)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNetworkCredentialValidation, err)
	}
	if !valid {
		return nil, ErrInvalidNetworkCredentials
	}

	return &NetworkCredentialAuthResult{
		NetworkID:    networkID,
		APIKeyID:     keyID,
		Method:       NetworkCredentialMethodPassword,
		IsFullAccess: true,
	}, nil
}
