package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
)

func TestBuildServerListDBCacheKey(t *testing.T) {
	t.Parallel()

	first := buildServerListDBCacheKey("network-1", "name=citybuild&numerical_id=1")
	second := buildServerListDBCacheKey("network-1", "name=citybuild&numerical_id=1")
	otherNetwork := buildServerListDBCacheKey("network-2", "name=citybuild&numerical_id=1")
	otherQuery := buildServerListDBCacheKey("network-1", "name=lobby&numerical_id=1")

	if !strings.HasPrefix(first, serverListDBCacheNamespace+":") {
		t.Fatalf("cache key %q does not use versioned namespace %q", first, serverListDBCacheNamespace)
	}
	if first != second {
		t.Fatalf("same input produced different cache keys: %q != %q", first, second)
	}
	if first == otherNetwork {
		t.Fatalf("different networks produced same cache key: %q", first)
	}
	if first == otherQuery {
		t.Fatalf("different queries produced same cache key: %q", first)
	}
}

func TestServerListDBCacheKeyDoesNotReuseLegacyNamespace(t *testing.T) {
	t.Parallel()

	store := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Fatalf("close cache store: %v", err)
		}
	})

	newKey := buildServerListDBCacheKey("network-1", "limit=10&server_id=server-1")
	legacyKey := strings.Replace(newKey, serverListDBCacheNamespace+":", "servers:list:db:", 1)
	if err := store.Set(context.Background(), legacyKey, []string{"unfiltered"}, time.Minute); err != nil {
		t.Fatalf("seed legacy cache entry: %v", err)
	}

	var cached []string
	if err := store.Get(context.Background(), newKey, &cached); err == nil {
		t.Fatalf("versioned key %q read legacy cache entry %q", newKey, legacyKey)
	}
}
