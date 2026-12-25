package clickhouse

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Client manages a configured ClickHouse connection.
type Client struct {
	conn   driver.Conn
	config Config
}

// NewClient opens and verifies a ClickHouse connection from CLICKHOUSE_DSN.
// It returns a nil client without an error when CLICKHOUSE_DSN is unset.
func NewClient(ctx context.Context, cfg Config) (*Client, error) {
	dsn := os.Getenv("CLICKHOUSE_DSN")
	if dsn == "" {
		return nil, nil
	}

	options, err := clickhouse.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CLICKHOUSE_DSN: %w", err)
	}

	options.MaxOpenConns = cfg.MaxOpenConns
	options.MaxIdleConns = cfg.MaxIdleConns
	options.ConnMaxLifetime = cfg.ConnMaxLifetime
	options.DialTimeout = cfg.DialTimeout
	if options.Compression == nil && !dsnHasCompressionParam(dsn) {
		compression, err := compressionFromConfig(cfg)
		if err != nil {
			return nil, fmt.Errorf("invalid clickhouse compression configuration: %w", err)
		}
		options.Compression = compression
	}

	conn, err := clickhouse.Open(options)
	if err != nil {
		return nil, fmt.Errorf("failed to open clickhouse connection: %w", err)
	}

	if err := conn.Ping(ctx); err != nil {
		return nil, fmt.Errorf("failed to ping clickhouse: %w", err)
	}

	return &Client{conn: conn, config: cfg}, nil
}

func dsnHasCompressionParam(dsn string) bool {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return false
	}
	_, exists := parsed.Query()["compress"]
	return exists
}

func compressionFromConfig(cfg Config) (*clickhouse.Compression, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Compression)) {
	case "", "none":
		return nil, nil
	case "lz4":
		return &clickhouse.Compression{Method: clickhouse.CompressionLZ4, Level: cfg.CompressionLevel}, nil
	case "lz4hc":
		return &clickhouse.Compression{Method: clickhouse.CompressionLZ4HC, Level: cfg.CompressionLevel}, nil
	case "zstd":
		return &clickhouse.Compression{Method: clickhouse.CompressionZSTD, Level: cfg.CompressionLevel}, nil
	case "gzip":
		return &clickhouse.Compression{Method: clickhouse.CompressionGZIP, Level: cfg.CompressionLevel}, nil
	case "deflate":
		return &clickhouse.Compression{Method: clickhouse.CompressionDeflate, Level: cfg.CompressionLevel}, nil
	case "br":
		return &clickhouse.Compression{Method: clickhouse.CompressionBrotli, Level: cfg.CompressionLevel}, nil
	default:
		return nil, fmt.Errorf("unsupported method %q", cfg.Compression)
	}
}

// Conn returns the underlying ClickHouse connection.
func (c *Client) Conn() driver.Conn {
	return c.conn
}

// Config returns the configuration used by the client.
func (c *Client) Config() Config {
	return c.config
}

// Close closes the underlying ClickHouse connection, if present.
func (c *Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// Enabled reports whether the client has a ClickHouse connection.
func (c *Client) Enabled() bool {
	return c.conn != nil
}
