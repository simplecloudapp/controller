// Package cache provides in-memory and Valkey-backed controller caches.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// AuthCache provides caching for authentication credentials
// to avoid repeated DB queries
type AuthCache struct {
	store Store
	ttl   time.Duration
}

// NewAuthCache creates a new AuthCache with the given store and TTL
func NewAuthCache(store Store, ttl time.Duration) *AuthCache {
	return &AuthCache{
		store: store,
		ttl:   ttl,
	}
}

// cacheKey generates a cache key from networkID and password
// Uses SHA256 of password to avoid storing plaintext passwords as keys
func (c *AuthCache) cacheKey(networkID, password string) string {
	passwordSHA256 := sha256.Sum256([]byte(password))
	return cacheKeyOfHash(networkID, passwordSHA256[:])
}

func cacheKeyOfHash(networkID string, passwordSHA256 []byte) string {
	return fmt.Sprintf("auth:%s:%s", networkID, hex.EncodeToString(passwordSHA256))
}

// ValidKeyID returns the network password ID cached for valid credentials.
// A missing entry, a store error, or a value that is not a UUID (such as the
// legacy "1" marker) is a miss, so the caller re-validates against the database.
func (c *AuthCache) ValidKeyID(ctx context.Context, networkID, password string) (string, bool) {
	var value string
	if err := c.store.Get(ctx, c.cacheKey(networkID, password), &value); err != nil {
		return "", false
	}
	return parseCachedKeyID(value)
}

// SetValidKeyID caches credentials as valid for the network password with keyID.
// Any non-empty value still counts as valid for instances that only check
// whether the entry exists.
func (c *AuthCache) SetValidKeyID(ctx context.Context, networkID, password, keyID string) error {
	canonicalKeyID, ok := parseCachedKeyID(keyID)
	if !ok {
		return fmt.Errorf("network password ID %q is not a UUID", keyID)
	}
	return c.store.Set(ctx, c.cacheKey(networkID, password), canonicalKeyID, c.ttl)
}

// parseCachedKeyID returns the canonical key ID stored in a cache value.
func parseCachedKeyID(value string) (string, bool) {
	keyID, err := uuid.Parse(value)
	if err != nil {
		return "", false
	}
	return keyID.String(), true
}

// Forget removes a network password's entry. It takes the password's SHA-256,
// which the database stores, because nobody knows a deleted password itself.
func (c *AuthCache) Forget(ctx context.Context, networkID string, passwordSHA256 []byte) error {
	return c.store.Delete(ctx, cacheKeyOfHash(networkID, passwordSHA256))
}

// Close closes the underlying store
func (c *AuthCache) Close() error {
	return c.store.Close()
}
