package cache

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ValkeyStore implements Store using Valkey (Redis-compatible)
type ValkeyStore struct {
	client     valkey.Client
	defaultTTL time.Duration
	ownsClient bool
}

// NewValkeyStore creates a new Valkey-based cache store
func NewValkeyStore(ctx context.Context, url string, defaultTTL time.Duration) (*ValkeyStore, error) {
	client, err := NewValkeyClient(ctx, ValkeyClientConfig{URL: url})
	if err != nil {
		return nil, fmt.Errorf("new valkey client: %w", err)
	}

	return &ValkeyStore{
		client:     client,
		defaultTTL: defaultTTL,
		ownsClient: true,
	}, nil
}

// NewValkeyStoreFromClient creates a Valkey-backed cache store sharing an existing client.
func NewValkeyStoreFromClient(client valkey.Client, defaultTTL time.Duration) *ValkeyStore {
	return &ValkeyStore{
		client:     client,
		defaultTTL: defaultTTL,
	}
}

// Set stores a value with TTL
func (v *ValkeyStore) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	var b []byte
	var err error

	switch x := value.(type) {
	case []byte:
		b = x
	case string:
		b = []byte(x)
	case encoding.BinaryMarshaler:
		b, err = x.MarshalBinary()
		if err != nil {
			return fmt.Errorf("failed to marshal value (binary): %w", err)
		}
	default:
		// Fall back to JSON for structs and other types
		b, err = json.Marshal(value)
		if err != nil {
			return fmt.Errorf("failed to marshal value (json): %w", err)
		}
	}

	if ttl == 0 {
		ttl = v.defaultTTL
	}

	val := valkey.BinaryString(b)
	var cmd valkey.Completed
	if ttl > 0 {
		cmd = v.client.B().Set().Key(key).Value(val).Ex(ttl).Build()
	} else {
		cmd = v.client.B().Set().Key(key).Value(val).Build()
	}

	return v.client.Do(ctx, cmd).Error()
}

// Get retrieves a value and fills dest
func (v *ValkeyStore) Get(ctx context.Context, key string, dest interface{}) error {
	resp := v.client.Do(ctx, v.client.B().Get().Key(key).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return ErrKeyNotFound
		}
		return fmt.Errorf("failed to get key %s: %w", key, err)
	}

	data, err := resp.AsBytes()
	if err != nil {
		return fmt.Errorf("failed to read response bytes: %w", err)
	}

	switch d := dest.(type) {
	case *[]byte:
		*d = append((*d)[:0], data...)
		return nil
	case *string:
		*d = string(data)
		return nil
	case encoding.BinaryUnmarshaler:
		return d.UnmarshalBinary(data)
	default:
		// Fall back to JSON for structs and other types
		if err := json.Unmarshal(data, dest); err != nil {
			return fmt.Errorf("failed to unmarshal value (json): %w", err)
		}
		return nil
	}
}

// Delete removes a key
func (v *ValkeyStore) Delete(ctx context.Context, key string) error {
	return v.client.Do(ctx, v.client.B().Del().Key(key).Build()).Error()
}

// Exists checks if a key exists
func (v *ValkeyStore) Exists(ctx context.Context, key string) bool {
	resp := v.client.Do(ctx, v.client.B().Exists().Key(key).Build())
	if resp.Error() != nil {
		return false
	}

	count, err := resp.AsInt64()
	return err == nil && count > 0
}

// Close closes the Valkey connection
func (v *ValkeyStore) Close() error {
	if v.ownsClient {
		v.client.Close()
	}
	return nil
}
