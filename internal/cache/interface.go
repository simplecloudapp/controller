package cache

import (
	"context"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Store provides basic key-value caching operations
type Store interface {
	Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error
	Get(ctx context.Context, key string, dest interface{}) error
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) bool
	Close() error
}

// MetricsStore provides specialized operations for server metrics
type MetricsStore interface {
	SetServerMetrics(ctx context.Context, serverID string, metrics ServerMetrics) error
	GetServerMetrics(ctx context.Context, serverID string) (ServerMetrics, error)
	GetBulkServerMetrics(ctx context.Context, serverIDs []string) (map[string]ServerMetrics, error)
	SetServerHeapUsage(ctx context.Context, serverID string, heapUsageMB float64) error
	// GetServerHeapUsage returns nil when the server has no current heap report.
	GetServerHeapUsage(ctx context.Context, serverID string) (*float64, error)
	SetPlayerCount(ctx context.Context, serverID string, count int64) error
	GetPlayerCount(ctx context.Context, serverID string) (int64, error)
	SetServerActivity(ctx context.Context, serverID string, timestamp time.Time) error
	GetServerActivity(ctx context.Context, serverID string) (time.Time, error)
	DeleteServerData(ctx context.Context, serverID string) error
	Close() error
}

// ServerMetrics represents real-time server performance data
type ServerMetrics struct {
	CPUUsage     float64   `json:"cpu_usage"`
	MemoryUsage  float64   `json:"memory_usage"`
	LastActivity time.Time `json:"last_activity"`
	PlayerCount  int64     `json:"player_count"`
	UpdatedAt    time.Time `json:"updated_at"`
	// Use the Controller's clock because ServerHosts have their own clocks.
	// An assumed or carried-over count has no receipt time.
	PlayerCountReceivedAt time.Time `json:"player_count_received_at"`
}

// Config holds cache configuration
type Config struct {
	ValkeyURL     string        `json:"valkey_url"`
	ValkeyClient  valkey.Client `json:"-"`
	DefaultTTL    time.Duration `json:"default_ttl"`
	MemoryMaxSize int           `json:"memory_max_size"`
}

// OnlinePlayerData represents the cached data for an online player
type OnlinePlayerData struct {
	PlayerID            string            `json:"player_id"` // Minecraft UUID (this IS the player identifier)
	Name                string            `json:"name"`
	DisplayName         string            `json:"display_name"`
	FirstSeen           time.Time         `json:"first_seen"`
	LastSeen            time.Time         `json:"last_seen"`
	OnlineTimeSeconds   int64             `json:"online_time_seconds"`
	Properties          map[string]string `json:"properties"`
	ConnectedServerName string            `json:"connected_server_name"`
	ConnectedProxyName  string            `json:"connected_proxy_name"`
	LoginTimestamp      time.Time         `json:"login_timestamp"`
	ClientLanguage      string            `json:"client_language"`
	ClientVersion       int32             `json:"client_version"`
	OnlineMode          bool              `json:"online_mode"`
	SessionID           string            `json:"session_id"`
}

// OnlinePlayerProjection contains database-backed fields cached for an online player.
type OnlinePlayerProjection struct {
	FirstSeen         time.Time
	LastSeen          time.Time
	OnlineTimeSeconds int64
	Properties        map[string]string
}

// PlayerStore provides specialized operations for online player tracking
type PlayerStore interface {
	// SetOnlinePlayer marks a player as online and stores their data. It stores
	// nothing and returns ErrOnlinePlayerFieldTooLong for a field over its limit.
	SetOnlinePlayer(ctx context.Context, networkID, playerID string, data OnlinePlayerData) error
	// GetOnlinePlayer retrieves online player data
	GetOnlinePlayer(ctx context.Context, networkID, playerID string) (*OnlinePlayerData, error)
	// RemoveOnlinePlayer removes a player from the online cache
	RemoveOnlinePlayer(ctx context.Context, networkID, playerID string) error
	// GetOnlinePlayers retrieves all online players for a network
	GetOnlinePlayers(ctx context.Context, networkID string) ([]OnlinePlayerData, error)
	// GetPlayersOnProxy retrieves all online players connected through a specific proxy
	GetPlayersOnProxy(ctx context.Context, networkID, proxyName string) ([]OnlinePlayerData, error)
	// GetPlayerIDsOnProxy returns player IDs connected through a specific proxy
	GetPlayerIDsOnProxy(ctx context.Context, networkID, proxyName string) ([]string, error)
	// GetOnlinePlayerIDs retrieves just the IDs of online players for a network
	GetOnlinePlayerIDs(ctx context.Context, networkID string) ([]string, error)
	// GetOnlinePlayerCount returns the count of online players for a network
	GetOnlinePlayerCount(ctx context.Context, networkID string) (int64, error)
	// GetPlayersOnServer returns player IDs connected to a specific server
	GetPlayersOnServer(ctx context.Context, networkID, serverName string) ([]string, error)
	// GetOnlinePlayersOnServer retrieves all online players connected to a specific server
	GetOnlinePlayersOnServer(ctx context.Context, networkID, serverName string) ([]OnlinePlayerData, error)
	// ComputeProxyHash returns a deterministic proxy-scoped hash for reconcile comparisons
	ComputeProxyHash(ctx context.Context, networkID, proxyName string) (uint32, error)
	// SetOnlinePlayerProjectionIfMissing fills DB-backed fields without replacing current presence data
	SetOnlinePlayerProjectionIfMissing(ctx context.Context, networkID, playerID string, projection OnlinePlayerProjection) error
	// UpdateOnlinePlayerProjection updates DB-backed fields without creating presence or touching indexes
	UpdateOnlinePlayerProjection(ctx context.Context, networkID, playerID string, projection OnlinePlayerProjection) error
	// UpdateOnlinePlayerProperties updates cached properties without creating presence or touching indexes
	UpdateOnlinePlayerProperties(ctx context.Context, networkID, playerID string, properties map[string]string) error
	// UpdatePlayerServer updates placement using the currently stored server for index cleanup.
	// oldServer is a legacy hint; it may be stale and does not gate the update.
	// Missing presence returns ErrKeyNotFound. This operation does not fence sessions.
	// A newServer over its limit changes nothing and returns ErrOnlinePlayerFieldTooLong.
	UpdatePlayerServer(ctx context.Context, networkID, playerID, oldServer, newServer string) error
	// IsPlayerOnline checks if a player is online
	IsPlayerOnline(ctx context.Context, networkID, playerID string) bool
	// Close closes the player store
	Close() error
}

// ActiveSession represents a session that is currently active (stored in Redis during gameplay)
type ActiveSession struct {
	ID            string    `json:"id"`
	NetworkID     string    `json:"network_id"`
	PlayerID      string    `json:"player_id"` // Minecraft UUID (this IS the player identifier)
	AddressHash   string    `json:"address_hash"`
	ClientVersion int32     `json:"client_version"`
	OnlineMode    bool      `json:"online_mode"`
	LoginTime     time.Time `json:"login_time"`
}

// ClientSettings represents the client settings for a session
type ClientSettings struct {
	ChatMode             string   `json:"chat_mode"`
	Locale               string   `json:"locale"`
	MainHand             string   `json:"main_hand"`
	ViewDistance         int32    `json:"view_distance"`
	ChatColors           bool     `json:"chat_colors"`
	ClientListingAllowed bool     `json:"client_listing_allowed"`
	SkinParts            []string `json:"skin_parts"`
}

// MetadataStore provides specialized operations for server metadata caching
type MetadataStore interface {
	// SetServerMetadata stores server metadata
	SetServerMetadata(ctx context.Context, serverID string, metadata ServerMetadata) error
	// GetServerMetadata retrieves server metadata
	GetServerMetadata(ctx context.Context, serverID string) (*ServerMetadata, error)
	// DeleteServerMetadata removes server metadata from cache
	DeleteServerMetadata(ctx context.Context, serverID string) error
	// Close closes the metadata store
	Close() error
}

// ServerMetadata represents cached server metadata for log/telemetry enrichment
type ServerMetadata struct {
	ServerID             string   `json:"server_id"`
	ServerName           string   `json:"server_name"`
	ServerType           string   `json:"server_type"`
	NumericalID          int32    `json:"numerical_id"`
	Tags                 []string `json:"tags"`
	NetworkID            string   `json:"network_id"`
	NetworkName          string   `json:"network_name"`
	ServerGroupID        *string  `json:"server_group_id,omitempty"`
	ServerGroupName      string   `json:"server_group_name"`
	PersistentServerID   *string  `json:"persistent_server_id,omitempty"`
	PersistentServerName string   `json:"persistent_server_name"`
	ServerhostID         *string  `json:"serverhost_id,omitempty"`
	ServerhostName       string   `json:"serverhost_name"`
}
