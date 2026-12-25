package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// memoryItem holds a cached value with expiration
type memoryItem struct {
	value     []byte
	expiresAt time.Time
	createdAt time.Time
}

// MemoryStore implements Store using in-memory storage
type MemoryStore struct {
	data       map[string]memoryItem
	mu         sync.RWMutex
	defaultTTL time.Duration
	maxSize    int
	stopCh     chan struct{}
}

// NewMemoryStore creates a new in-memory cache store
func NewMemoryStore(defaultTTL time.Duration, maxSize int) *MemoryStore {
	if maxSize <= 0 {
		maxSize = 10000 // Default max size
	}

	store := &MemoryStore{
		data:       make(map[string]memoryItem),
		defaultTTL: defaultTTL,
		maxSize:    maxSize,
		stopCh:     make(chan struct{}),
	}

	// Start cleanup goroutine
	go store.cleanup()

	return store
}

// Set stores a value with TTL.
// If ttl is 0, the default TTL is used.
// If ttl is negative, the item never expires.
func (m *MemoryStore) Set(_ context.Context, key string, value interface{}, ttl time.Duration) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("failed to marshal value: %w", err)
	}

	// TTL handling:
	// - ttl == 0: use default TTL
	// - ttl < 0: never expires (expiresAt remains zero)
	// - ttl > 0: expires after ttl duration
	if ttl == 0 {
		ttl = m.defaultTTL
	}

	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = time.Now().Add(ttl)
	}
	// If ttl < 0, expiresAt stays as zero value (never expires)

	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	// Check if we need to evict items (only if this is a new key)
	_, exists := m.data[key]
	if !exists && len(m.data) >= m.maxSize {
		m.evictExpired()

		// If still at max size, evict oldest items
		if len(m.data) >= m.maxSize {
			m.evictOldest()
		}
	}

	m.data[key] = memoryItem{
		value:     data,
		expiresAt: expiresAt,
		createdAt: now,
	}

	return nil
}

// Get retrieves a value and unmarshals it into dest
func (m *MemoryStore) Get(_ context.Context, key string, dest interface{}) error {
	m.mu.RLock()
	item, exists := m.data[key]
	m.mu.RUnlock()

	if !exists {
		return ErrKeyNotFound
	}

	// Check if expired
	if !item.expiresAt.IsZero() && time.Now().After(item.expiresAt) {
		m.deleteIfUnchanged(key, item.createdAt)
		return ErrKeyNotFound
	}

	if err := json.Unmarshal(item.value, dest); err != nil {
		return fmt.Errorf("failed to unmarshal value: %w", err)
	}

	return nil
}

// Delete removes a key
func (m *MemoryStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.data, key)
	return nil
}

// Exists checks if a key exists and is not expired
func (m *MemoryStore) Exists(_ context.Context, key string) bool {
	m.mu.RLock()
	item, exists := m.data[key]
	m.mu.RUnlock()

	if !exists {
		return false
	}

	// Check if expired
	if !item.expiresAt.IsZero() && time.Now().After(item.expiresAt) {
		m.deleteIfUnchanged(key, item.createdAt)
		return false
	}

	return true
}

// deleteIfUnchanged deletes a key only if it hasn't been updated since we read it.
// This prevents a race condition where we might delete a newly-set value.
func (m *MemoryStore) deleteIfUnchanged(key string, originalCreatedAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	current, exists := m.data[key]
	if exists && current.createdAt.Equal(originalCreatedAt) {
		delete(m.data, key)
	}
}

// Close stops the cleanup goroutine
func (m *MemoryStore) Close() error {
	close(m.stopCh)
	return nil
}

// cleanup runs periodically to remove expired items
func (m *MemoryStore) cleanup() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			m.mu.Lock()
			m.evictExpired()
			m.mu.Unlock()
		case <-m.stopCh:
			return
		}
	}
}

// evictExpired removes expired items (must be called with write lock held)
func (m *MemoryStore) evictExpired() {
	now := time.Now()
	for key, item := range m.data {
		if !item.expiresAt.IsZero() && now.After(item.expiresAt) {
			delete(m.data, key)
		}
	}
}

// evictOldest removes the oldest items to make room (must be called with write lock held)
func (m *MemoryStore) evictOldest() {
	toRemove := m.maxSize / 10
	if toRemove < 1 {
		toRemove = 1
	}

	// Find the oldest items
	type keyAge struct {
		key       string
		createdAt time.Time
	}

	items := make([]keyAge, 0, len(m.data))
	for key, item := range m.data {
		items = append(items, keyAge{key: key, createdAt: item.createdAt})
	}

	// Partial sort: we only need the oldest `toRemove` items
	// Using simple selection for small toRemove counts
	for i := 0; i < toRemove && i < len(items); i++ {
		minIdx := i
		for j := i + 1; j < len(items); j++ {
			if items[j].createdAt.Before(items[minIdx].createdAt) {
				minIdx = j
			}
		}
		if minIdx != i {
			items[i], items[minIdx] = items[minIdx], items[i]
		}
		delete(m.data, items[i].key)
	}
}
