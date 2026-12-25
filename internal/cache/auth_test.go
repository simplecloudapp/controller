package cache

import (
	"context"
	"testing"
	"time"
)

const (
	authTestNetworkID = "123e4567-e89b-12d3-a456-426614174000"
	authTestPassword  = "network-password"
	authTestKeyID     = "0f8fad5b-d9cb-469f-a165-70867728950e"
)

// rawStringStore mirrors ValkeyStore for string values: they are stored and
// read back verbatim, which is what entries written by older instances look like.
type rawStringStore struct {
	values map[string]string
}

func newRawStringStore() *rawStringStore {
	return &rawStringStore{values: map[string]string{}}
}

func (s *rawStringStore) Set(_ context.Context, key string, value interface{}, _ time.Duration) error {
	s.values[key] = value.(string)
	return nil
}

func (s *rawStringStore) Get(_ context.Context, key string, dest interface{}) error {
	value, ok := s.values[key]
	if !ok {
		return ErrKeyNotFound
	}
	*dest.(*string) = value
	return nil
}

func (s *rawStringStore) Delete(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func (s *rawStringStore) Exists(_ context.Context, key string) bool {
	_, ok := s.values[key]
	return ok
}

func (s *rawStringStore) Close() error { return nil }

func TestAuthCacheReturnsStoredKeyID(t *testing.T) {
	store := newRawStringStore()
	authCache := NewAuthCache(store, time.Minute)

	if err := authCache.SetValidKeyID(t.Context(), authTestNetworkID, authTestPassword, authTestKeyID); err != nil {
		t.Fatalf("SetValidKeyID() error = %v", err)
	}

	keyID, ok := authCache.ValidKeyID(t.Context(), authTestNetworkID, authTestPassword)
	if !ok {
		t.Fatal("ValidKeyID() ok = false, want true")
	}
	if keyID != authTestKeyID {
		t.Fatalf("ValidKeyID() = %q, want %q", keyID, authTestKeyID)
	}

	// Instances from before key IDs were cached only check that the entry exists.
	key := authCache.cacheKey(authTestNetworkID, authTestPassword)
	if !store.Exists(t.Context(), key) {
		t.Fatal("cache entry does not exist for existence-checking instances")
	}
	if got := store.values[key]; got != authTestKeyID {
		t.Fatalf("stored value = %q, want %q", got, authTestKeyID)
	}
}

func TestAuthCacheTreatsNonKeyIDValuesAsMiss(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "legacy marker", value: "1"},
		{name: "empty", value: ""},
		{name: "not a UUID", value: "not-a-uuid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newRawStringStore()
			authCache := NewAuthCache(store, time.Minute)
			store.values[authCache.cacheKey(authTestNetworkID, authTestPassword)] = tt.value

			if keyID, ok := authCache.ValidKeyID(t.Context(), authTestNetworkID, authTestPassword); ok {
				t.Fatalf("ValidKeyID() = %q, true; want miss", keyID)
			}
		})
	}
}

func TestAuthCacheMissesUncachedCredentials(t *testing.T) {
	authCache := NewAuthCache(newRawStringStore(), time.Minute)

	if keyID, ok := authCache.ValidKeyID(t.Context(), authTestNetworkID, authTestPassword); ok {
		t.Fatalf("ValidKeyID() = %q, true; want miss", keyID)
	}
}

func TestAuthCacheRejectsNonUUIDKeyID(t *testing.T) {
	store := newRawStringStore()
	authCache := NewAuthCache(store, time.Minute)

	if err := authCache.SetValidKeyID(t.Context(), authTestNetworkID, authTestPassword, "1"); err == nil {
		t.Fatal("SetValidKeyID() error = nil, want error")
	}
	if len(store.values) != 0 {
		t.Fatalf("stored values = %v, want none", store.values)
	}
}
