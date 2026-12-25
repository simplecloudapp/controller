package cache

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrKeyNotFound is returned when a key is not found in the cache
	ErrKeyNotFound = errors.New("key not found")
)

// DefaultConfig returns a default cache configuration
func DefaultConfig() Config {
	return Config{
		ValkeyURL:     "", // Empty means no Valkey
		ValkeyClient:  nil,
		DefaultTTL:    5 * time.Minute,
		MemoryMaxSize: 10000,
	}
}

// NewStore creates a store for the explicitly selected mode. Configured Valkey
// failures are returned; memory is used only when Valkey is not configured.
func NewStore(ctx context.Context, config Config) (Store, error) {
	if config.ValkeyClient != nil {
		return NewValkeyStoreFromClient(config.ValkeyClient, config.DefaultTTL), nil
	}

	if config.ValkeyURL != "" {
		store, err := NewValkeyStore(ctx, config.ValkeyURL, config.DefaultTTL)
		if err != nil {
			return nil, fmt.Errorf("connect configured Valkey store: %w", err)
		}
		return store, nil
	}

	// No Valkey configuration explicitly selects standalone memory mode.
	return NewMemoryStore(config.DefaultTTL, config.MemoryMaxSize), nil
}

// NewMetricsStoreWithConfig creates a MetricsStore with the given configuration
func NewMetricsStoreWithConfig(ctx context.Context, config Config) (MetricsStore, error) {
	store, err := NewStore(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create store: %w", err)
	}

	retention := config.DefaultTTL
	if retention == 0 {
		retention = DefaultMetricsRetention
	}

	return NewMetricsStore(store, retention), nil
}

// MustNewStore creates a new Store, panicking on error (useful for initialization)
func MustNewStore(ctx context.Context, config Config) Store {
	store, err := NewStore(ctx, config)
	if err != nil {
		panic(fmt.Sprintf("failed to create cache store: %v", err))
	}
	return store
}

// MustNewMetricsStore creates a new MetricsStore, panicking on error (useful for initialization)
func MustNewMetricsStore(ctx context.Context, config Config) MetricsStore {
	store, err := NewMetricsStoreWithConfig(ctx, config)
	if err != nil {
		panic(fmt.Sprintf("failed to create metrics store: %v", err))
	}
	return store
}

// NewMetadataStoreWithConfig creates a MetadataStore with the given configuration
func NewMetadataStoreWithConfig(ctx context.Context, config Config) (MetadataStore, error) {
	store, err := NewStore(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create store: %w", err)
	}

	metadataTTL := config.DefaultTTL
	if metadataTTL == 0 {
		metadataTTL = 5 * time.Minute
	}

	return NewMetadataStore(store, metadataTTL), nil
}

// MustNewMetadataStore creates a new MetadataStore, panicking on error (useful for initialization)
func MustNewMetadataStore(ctx context.Context, config Config) MetadataStore {
	store, err := NewMetadataStoreWithConfig(ctx, config)
	if err != nil {
		panic(fmt.Sprintf("failed to create metadata store: %v", err))
	}
	return store
}

// TestConnection tests if a Valkey connection can be established
func TestConnection(ctx context.Context, valkeyURL string) error {
	if valkeyURL == "" {
		return errors.New("valkey URL is empty")
	}

	store, err := NewValkeyClient(ctx, ValkeyClientConfig{URL: valkeyURL})
	if err != nil {
		return err
	}
	defer store.Close()

	return nil
}
