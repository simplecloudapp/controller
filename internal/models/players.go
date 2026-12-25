package models

// PlayerResponse represents a player in responses
// @Description Player information
type PlayerResponse struct {
	ID                  string            `json:"id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"` // Minecraft UUID
	Name                string            `json:"name" example:"Steve"`
	DisplayName         string            `json:"display_name" example:"Steve"`
	FirstSeen           string            `json:"first_seen" example:"2023-01-01T12:00:00Z"`
	LastSeen            string            `json:"last_seen" example:"2023-06-15T18:30:00Z"`
	OnlineTimeSeconds   int64             `json:"online_time_seconds" example:"36000"`
	PlaytimeSeconds     int64             `json:"playtime_seconds" example:"36000"`
	Properties          map[string]string `json:"properties"`
	Online              bool              `json:"online" example:"true"`
	ConnectedServerName *string           `json:"connected_server_name,omitempty" example:"lobby-1"`
	ConnectedProxyName  *string           `json:"connected_proxy_name,omitempty" example:"proxy-1"`
	SessionID           *string           `json:"session_id,omitempty" example:"sess_abc123"`
}

// ListPlayersResponse represents the response for listing players
// @Description Response for listing players
type ListPlayersResponse struct {
	Players []PlayerResponse `json:"players"`
	Count   int              `json:"count" example:"25"`
	Total   int64            `json:"total" example:"1000"`
}

// OnlinePlayersResponse represents the response for listing online players
// @Description Response for listing online players
type OnlinePlayersResponse struct {
	Players []OnlinePlayerResponse `json:"players"`
	Count   int                    `json:"count" example:"100"`
}

// OnlinePlayerResponse represents an online player
// @Description Online player information
type OnlinePlayerResponse struct {
	ID                  string            `json:"id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"` // Minecraft UUID
	Name                string            `json:"name" example:"Steve"`
	DisplayName         string            `json:"display_name" example:"Steve"`
	FirstSeen           string            `json:"first_seen,omitempty" example:"2023-01-01T12:00:00Z"`
	LastSeen            string            `json:"last_seen,omitempty" example:"2023-06-15T18:30:00Z"`
	OnlineTimeSeconds   int64             `json:"online_time_seconds" example:"36000"`
	PlaytimeSeconds     int64             `json:"playtime_seconds" example:"36000"`
	Properties          map[string]string `json:"properties"`
	Online              bool              `json:"online" example:"true"`
	ConnectedServerName *string           `json:"connected_server_name,omitempty" example:"lobby-1"`
	ConnectedProxyName  *string           `json:"connected_proxy_name,omitempty" example:"proxy-1"`
	SessionID           *string           `json:"session_id,omitempty" example:"sess_abc123"`
}

// OnlinePlayerCountResponse represents the online player count
// @Description Online player count
type OnlinePlayerCountResponse struct {
	Count int64 `json:"count" example:"100"`
}

// KickPlayerRequest represents the request to kick a player
// @Description Request to kick a player
type KickPlayerRequest struct {
	Reason string `json:"reason" example:"You have been kicked!"`
}

// KickPlayerResponse represents the response for kicking a player
// @Description Response for kicking a player
type KickPlayerResponse struct {
	Success  bool   `json:"success" example:"true"`
	PlayerID string `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	Message  string `json:"message" example:"Kick request sent"`
}

// ConnectPlayerRequest represents the request to connect a player to a server
// @Description Request to connect a player. Set exactly one of server_id, server_name, server_group_id, server_group_name and persistent_server_id.
type ConnectPlayerRequest struct {
	// Server UUID
	ServerID *string `json:"server_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	// Cloud server name, matched case-insensitively: a persistent server's name, or "<group>-<numerical_id>". This is the name the cloud gives the server, not the name a proxy registered it under. A name of both a persistent server and a group server is a 409.
	ServerName *string `json:"server_name,omitempty" example:"lobby-1"`
	// Server group UUID
	ServerGroupID *string `json:"server_group_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	// Server group name, matched case-insensitively
	ServerGroupName *string `json:"server_group_name,omitempty" example:"lobby"`
	// Persistent server UUID
	PersistentServerID *string `json:"persistent_server_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	// How to pick a server of a group: RANDOM (default); MIN_PLAYERS or MAX_PLAYERS by reported player count; FIRST, the lowest numerical ID. Validated for every target, but only group targets use it: an unknown value is a 400.
	SelectionMode string `json:"selection_mode,omitempty" example:"RANDOM"`
}

// ConnectResult is how a connect ended.
// @Description How a connect ended. SUCCESS: the proxy sent the player to the server. ALREADY_CONNECTED: the player already is on it. NO_SERVER_AVAILABLE: the target exists, but has no game server in state AVAILABLE, so nothing was sent; an unknown target is a 404 instead. SERVER_NOT_FOUND: the proxy does not know the server, typically because it has not registered it yet. FAILED: the proxy could not send the player.
type ConnectResult string

// ConnectResult values.
const (
	ConnectResultSuccess           ConnectResult = "SUCCESS"
	ConnectResultAlreadyConnected  ConnectResult = "ALREADY_CONNECTED"
	ConnectResultNoServerAvailable ConnectResult = "NO_SERVER_AVAILABLE"
	ConnectResultServerNotFound    ConnectResult = "SERVER_NOT_FOUND"
	ConnectResultFailed            ConnectResult = "FAILED"
)

// ConnectPlayerResponse represents the response for connecting a player
// @Description Response for connecting a player
type ConnectPlayerResponse struct {
	Success bool `json:"success" example:"true"`
	// How the connect ended. Older clients read message instead: NO_SERVER_AVAILABLE and SERVER_NOT_FOUND both have the message "Target server not found".
	Result   ConnectResult `json:"result" example:"SUCCESS"`
	PlayerID string        `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	// Cloud name of the server the connect was last tried on; absent when no server was available
	ServerName *string `json:"server_name,omitempty" example:"lobby-1"`
	Message    string  `json:"message" example:"Player connected successfully"`
}

// PlayerPropertiesResponse represents the response for getting player properties
// @Description Response for getting player properties
type PlayerPropertiesResponse struct {
	PlayerID   string            `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	Properties map[string]string `json:"properties"`
}

// UpdatePlayerPropertiesRequest represents the request to update player properties
// @Description Request to update player properties
type UpdatePlayerPropertiesRequest struct {
	Properties map[string]string `json:"properties"`
}

// UpdatePlayerPropertiesResponse represents the response for updating player properties
// @Description Response for updating player properties
type UpdatePlayerPropertiesResponse struct {
	PlayerID   string            `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	Properties map[string]string `json:"properties"`
	Message    string            `json:"message" example:"Properties updated successfully"`
}

// DeletePlayerPropertiesRequest represents the request to delete player properties
// @Description Request to delete player property keys
type DeletePlayerPropertiesRequest struct {
	Keys []string `json:"keys" example:"key1,key2"`
}

// DeletePlayerPropertiesResponse represents the response for deleting player properties
// @Description Response for deleting player properties
type DeletePlayerPropertiesResponse struct {
	PlayerID string `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	Message  string `json:"message" example:"Properties deleted successfully"`
}

// PatchPlayerRequest represents the request to partially update an existing player
// @Description Request to partially update admin-managed player fields
type PatchPlayerRequest struct {
	OnlineTimeSeconds *int64 `json:"online_time_seconds,omitempty" example:"36000"`
	ResetFirstSeen    bool   `json:"reset_first_seen,omitempty" example:"true"`
	ResetLastSeen     bool   `json:"reset_last_seen,omitempty" example:"true"`
}

// PlayerProfileResponse represents a player profile (name/skin history entry)
// @Description Player profile with name and skin data
type PlayerProfileResponse struct {
	ID        string `json:"id" example:"123e4567-e89b-12d3-a456-426614174000"`
	PlayerID  string `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	Name      string `json:"name" example:"Steve"`
	Texture   string `json:"texture,omitempty" example:"base64-encoded-texture"`
	CreatedAt string `json:"created_at" example:"2023-01-01T12:00:00Z"`
}

// ListPlayerProfilesResponse represents the response for listing player profiles
// @Description Response for listing player profile history
type ListPlayerProfilesResponse struct {
	Profiles []PlayerProfileResponse `json:"profiles"`
	Count    int                     `json:"count" example:"5"`
	Total    int64                   `json:"total" example:"10"`
}

// PlayerSessionResponse represents a player session
// @Description Player session information
type PlayerSessionResponse struct {
	ID              string  `json:"id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID       string  `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	PlayerID        string  `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	AddressHash     string  `json:"address_hash,omitempty" example:"abc123hash"`
	ClientVersion   int32   `json:"client_version" example:"765"`
	OnlineMode      bool    `json:"online_mode" example:"true"`
	LoginTime       string  `json:"login_time" example:"2023-01-01T12:00:00Z"`
	LogoutTime      *string `json:"logout_time,omitempty" example:"2023-01-01T14:00:00Z"`
	DurationSeconds *int64  `json:"duration_seconds,omitempty" example:"7200"`
}

// ListPlayerSessionsResponse represents the response for listing player sessions
// @Description Response for listing player sessions
type ListPlayerSessionsResponse struct {
	Sessions []PlayerSessionResponse `json:"sessions"`
	Count    int                     `json:"count" example:"5"`
	Total    int64                   `json:"total" example:"100"`
}

// PlayerClientVersionCount represents how many players use one client version
// @Description Number of players on one Minecraft client version
type PlayerClientVersionCount struct {
	// Minecraft protocol number. 0 means unknown.
	ClientVersion int32 `json:"client_version" example:"765"`
	PlayerCount   int64 `json:"player_count" example:"120"`
}

// PlayerClientVersionsResponse represents a network's players by client version
// @Description Players of a network by client version, most used version first
type PlayerClientVersionsResponse struct {
	ClientVersions []PlayerClientVersionCount `json:"client_versions"`
}

// CurrentSessionResponse represents the current active session with client settings
// @Description Current session with client settings
type CurrentSessionResponse struct {
	Session  PlayerSessionResponse         `json:"session"`
	Settings *PlayerClientSettingsResponse `json:"settings,omitempty"`
}

// PlayerClientSettingsResponse represents player client settings
// @Description Player client settings
type PlayerClientSettingsResponse struct {
	ChatMode string `json:"chat_mode" example:"ENABLED"`
	// Empty means unknown.
	Locale   string `json:"locale" example:"en_US"`
	MainHand string `json:"main_hand" example:"RIGHT"`
	// In chunks. 0 means unknown.
	ViewDistance         int32    `json:"view_distance" example:"12"`
	ChatColors           bool     `json:"chat_colors" example:"true"`
	ClientListingAllowed bool     `json:"client_listing_allowed" example:"true"`
	SkinParts            []string `json:"skin_parts" example:"CAPE,JACKET,LEFT_SLEEVE"`
}

// UpdateClientSettingsRequest represents the request to update client settings
// @Description Request to update player client settings
type UpdateClientSettingsRequest struct {
	// The chat modes and main hands are listed in descriptions, not as enums:
	// cloud-api generates its client from this spec, and an enum would change
	// the type of its released setters.

	// ENABLED, COMMANDS_ONLY or HIDDEN.
	ChatMode *string `json:"chat_mode,omitempty" example:"ENABLED"`
	// At most 10 characters. Empty means unknown.
	Locale *string `json:"locale,omitempty" example:"en_US" maxLength:"10"`
	// LEFT or RIGHT.
	MainHand *string `json:"main_hand,omitempty" example:"RIGHT"`
	// In chunks, from 2 to 32. 0 means unknown.
	ViewDistance         *int32   `json:"view_distance,omitempty" example:"12" minimum:"0" maximum:"32"`
	ChatColors           *bool    `json:"chat_colors,omitempty" example:"true"`
	ClientListingAllowed *bool    `json:"client_listing_allowed,omitempty" example:"true"`
	SkinParts            []string `json:"skin_parts,omitempty" example:"CAPE,JACKET"`
}

// UpdateClientSettingsResponse represents the response for updating client settings
// @Description Response for updating client settings
type UpdateClientSettingsResponse struct {
	Success  bool                          `json:"success" example:"true"`
	Settings *PlayerClientSettingsResponse `json:"settings,omitempty"`
	Message  string                        `json:"message" example:"Settings updated successfully"`
}

// PlayerOnlineTimeResponse represents the online time for a player
// @Description Player online time information
type PlayerOnlineTimeResponse struct {
	PlayerID          string `json:"player_id" example:"069a79f4-44e9-4726-a5be-fca90e38aaf5"`
	OnlineTimeSeconds int64  `json:"online_time_seconds" example:"36000"`
	FormattedTime     string `json:"formatted_time" example:"10h 0m"`
}
