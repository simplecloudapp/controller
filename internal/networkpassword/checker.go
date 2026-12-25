// Package networkpassword hashes and checks network passwords, the credentials
// that servers and plugins authenticate to the controller with.
package networkpassword

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// Querier reads a network's active passwords.
type Querier interface {
	GetActiveNetworkPasswords(ctx context.Context, mcNetworkID pgtype.UUID) ([]db.McNetworkPassword, error)
}

// Checker validates network passwords against the database,
// through the auth cache when it has one.
type Checker struct {
	queries   Querier
	authCache *cache.AuthCache
}

// NewChecker creates a checker. A nil authCache checks every
// password against the database.
func NewChecker(queries Querier, authCache *cache.AuthCache) *Checker {
	return &Checker{
		queries:   queries,
		authCache: authCache,
	}
}

// Validate validates network credentials against the database
// and returns the ID of the matched network password.
// With an auth cache, it checks the cache first and caches successful validations.
// A password that only has a bcrypt hash never matches: every password used
// since 2026-11-08 has a SHA-256, and bcrypt checks cost tens of milliseconds
// of CPU for each wrong password.
func (c *Checker) Validate(
	ctx context.Context,
	networkID string,
	password string,
) (string, bool, error) {
	if ctx == nil {
		return "", false, errors.New("nil context")
	}
	if c.queries == nil {
		return "", false, errors.New("network password querier is required")
	}

	event := wideevent.FromContext(ctx)

	networkUUID, err := uuid.Parse(networkID)
	if err != nil {
		return "", false, fmt.Errorf("invalid network ID format: %w", err)
	}
	// One spelling per network, so that Forget finds every entry.
	networkID = networkUUID.String()

	// Check cache first if available
	if c.authCache != nil {
		if cachedKeyID, ok := c.authCache.ValidKeyID(ctx, networkID, password); ok {
			if event != nil {
				event.Add(zap.Bool("auth_cache_hit", true))
			}
			return cachedKeyID, true, nil
		}
		if event != nil {
			event.Add(zap.Bool("auth_cache_hit", false))
		}
	}

	storedPasswords, err := c.queries.GetActiveNetworkPasswords(ctx, pgtype.UUID{
		Bytes: networkUUID,
		Valid: true,
	})
	if err != nil {
		return "", false, fmt.Errorf("failed to get network passwords: %w", err)
	}

	passwordSHA256 := Hash(password)
	if matched, ok := matchingSHA256Password(passwordSHA256, storedPasswords); ok {
		keyID := passwordKeyID(matched)
		c.cacheValidCredentials(ctx, networkID, password, keyID, event)
		return keyID, true, nil
	}

	return "", false, nil
}

// Forget makes the next check of a deleted password ask the database. Without
// it, the auth cache accepts the password until its entry expires.
func (c *Checker) Forget(ctx context.Context, networkID uuid.UUID, passwordSHA256 []byte) error {
	if c.authCache == nil {
		return nil
	}
	return c.authCache.Forget(ctx, networkID.String(), passwordSHA256)
}

func matchingSHA256Password(passwordSHA256 []byte, storedPasswords []db.McNetworkPassword) (db.McNetworkPassword, bool) {
	for _, storedPassword := range storedPasswords {
		if subtle.ConstantTimeCompare(storedPassword.PasswordSha256, passwordSHA256) == 1 {
			return storedPassword, true
		}
	}
	return db.McNetworkPassword{}, false
}

// passwordKeyID returns the stored password's row ID, or "" when the row has none.
func passwordKeyID(storedPassword db.McNetworkPassword) string {
	if !storedPassword.ID.Valid {
		return ""
	}
	return uuid.UUID(storedPassword.ID.Bytes).String()
}

func (c *Checker) cacheValidCredentials(
	ctx context.Context,
	networkID string,
	password string,
	keyID string,
	event *wideevent.WideEvent,
) {
	if c.authCache == nil {
		return
	}

	cacheErr := c.authCache.SetValidKeyID(ctx, networkID, password, keyID)
	if cacheErr == nil {
		return
	}
	if event != nil {
		event.Add(zap.NamedError("auth_cache_store_error", cacheErr))
		return
	}

	logger.Warn(
		"Failed to cache auth credentials",
		zap.String("network_id", networkID),
		zap.Error(cacheErr),
	)
}
