package cache

import (
	"context"
	"fmt"
	"time"
)

// metadataStore implements MetadataStore using a Store backend
type metadataStore struct {
	store       Store
	metadataTTL time.Duration
}

// NewMetadataStore creates a new MetadataStore using the provided Store
func NewMetadataStore(store Store, metadataTTL time.Duration) MetadataStore {
	if metadataTTL == 0 {
		metadataTTL = 5 * time.Minute
	}

	return &metadataStore{
		store:       store,
		metadataTTL: metadataTTL,
	}
}

// SetServerMetadata stores server metadata
func (m *metadataStore) SetServerMetadata(ctx context.Context, serverID string, metadata ServerMetadata) error {
	key := fmt.Sprintf("server:%s:metadata", serverID)
	return m.store.Set(ctx, key, metadata, m.metadataTTL)
}

// GetServerMetadata retrieves server metadata
func (m *metadataStore) GetServerMetadata(ctx context.Context, serverID string) (*ServerMetadata, error) {
	key := fmt.Sprintf("server:%s:metadata", serverID)
	var metadata ServerMetadata
	err := m.store.Get(ctx, key, &metadata)
	if err != nil {
		return nil, err
	}
	return &metadata, nil
}

// DeleteServerMetadata removes server metadata from cache
func (m *metadataStore) DeleteServerMetadata(ctx context.Context, serverID string) error {
	key := fmt.Sprintf("server:%s:metadata", serverID)
	return m.store.Delete(ctx, key)
}

// Close closes the underlying store
func (m *metadataStore) Close() error {
	return m.store.Close()
}
