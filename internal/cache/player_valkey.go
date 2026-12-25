package cache

import (
	"context"
	"controller-v2/internal/logger"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
	"go.uber.org/zap"
)

// Key format functions for player store
func playerOnlineKey(networkID, playerID string) string {
	return fmt.Sprintf("player:online:%s:%s", networkID, playerID)
}

func playerOnlineIndexKey(networkID string) string {
	return fmt.Sprintf("player:online:index:%s", networkID)
}

func playerServerKey(networkID, serverName string) string {
	return fmt.Sprintf("player:server:%s:%s", networkID, serverName)
}

func playerProxyKey(networkID, proxyName string) string {
	return fmt.Sprintf("player:proxy:%s:%s", networkID, proxyName)
}

var proxyHashLua = valkey.NewLuaScriptReadOnlyNoSha(`
local bit = bit
local network_id = ARGV[1]
local members = redis.call('SMEMBERS', KEYS[1])
if #members == 0 then
	return '0'
end

local records = {}
for _, player_id in ipairs(members) do
	local raw = redis.call('GET', 'player:online:' .. network_id .. ':' .. player_id)
	if raw then
		local player = cjson.decode(raw)
		local record = table.concat({
			player_id,
			player['connected_server_name'] or '',
		}, string.char(31))
		table.insert(records, record)
	end
end

table.sort(records)

local function fnv32a(hash, value)
	for i = 1, #value do
		hash = bit.bxor(hash, string.byte(value, i))
		hash = bit.tobit(
			hash +
			bit.lshift(hash, 1) +
			bit.lshift(hash, 4) +
			bit.lshift(hash, 7) +
			bit.lshift(hash, 8) +
			bit.lshift(hash, 24)
		)
	end
	return hash
end

local hash = 2166136261
for _, record in ipairs(records) do
	hash = fnv32a(hash, record)
end

if hash < 0 then
	hash = hash + 4294967296
end

return tostring(hash)
`)

// Placement and removal must read and mutate presence/indexes in one script.
// oldServer supplied by callers can already be stale when an event is handled.
// The CAS payload is patched in Go to preserve exact JSON numbers and shapes;
// Lua cjson is used only to read the current server name, never to encode it.
// Whole-record SetOnlinePlayer writers and session fencing are separate concerns.
var updatePlayerServerLua = valkey.NewLuaScriptNoSha(`
local raw = redis.call('GET', KEYS[1])
if not raw then
	return 0
end

if raw ~= ARGV[4] then
	return 2
end

local player = cjson.decode(raw)
local old_server = player['connected_server_name']

if old_server and old_server ~= '' then
	redis.call('SREM', ARGV[1] .. old_server, ARGV[2])
end
if ARGV[3] ~= '' then
	redis.call('SADD', ARGV[1] .. ARGV[3], ARGV[2])
end
redis.call('SET', KEYS[1], ARGV[5])
return 1
`)

var removeOnlinePlayerLua = valkey.NewLuaScriptNoSha(`
local raw = redis.call('GET', KEYS[1])
if raw then
	local player = cjson.decode(raw)
	local server = player['connected_server_name']
	local proxy = player['connected_proxy_name']
	if server and server ~= '' then
		redis.call('SREM', ARGV[1] .. server, ARGV[3])
	end
	if proxy and proxy ~= '' then
		redis.call('SREM', ARGV[2] .. proxy, ARGV[3])
	end
end
redis.call('SREM', KEYS[2], ARGV[3])
redis.call('DEL', KEYS[1])
return 1
`)

var setOnlinePlayerProjectionIfMissingLua = valkey.NewLuaScriptNoSha(`
local raw = redis.call('GET', KEYS[1])
if not raw then
	return '0'
end

local player = cjson.decode(raw)
local first_seen = player['first_seen']
if first_seen and first_seen ~= '' and first_seen ~= '0001-01-01T00:00:00Z' then
	return '0'
end

player['first_seen'] = ARGV[1]
player['last_seen'] = ARGV[2]
player['online_time_seconds'] = tonumber(ARGV[3])
player['properties'] = cjson.decode(ARGV[4])

redis.call('SET', KEYS[1], cjson.encode(player))
return '1'
`)

var updateOnlinePlayerProjectionLua = valkey.NewLuaScriptNoSha(`
local raw = redis.call('GET', KEYS[1])
if not raw then
	return '0'
end

local player = cjson.decode(raw)
player['first_seen'] = ARGV[1]
player['last_seen'] = ARGV[2]
player['online_time_seconds'] = tonumber(ARGV[3])
player['properties'] = cjson.decode(ARGV[4])

redis.call('SET', KEYS[1], cjson.encode(player))
return '1'
`)

var updateOnlinePlayerPropertiesLua = valkey.NewLuaScriptNoSha(`
local raw = redis.call('GET', KEYS[1])
if not raw then
	return '0'
end

local player = cjson.decode(raw)
player['properties'] = cjson.decode(ARGV[1])

redis.call('SET', KEYS[1], cjson.encode(player))
return '1'
`)

// valkeyPlayerStore implements PlayerStore using Valkey
type valkeyPlayerStore struct {
	client     valkey.Client
	ownsClient bool
}

// NewValkeyPlayerStore creates a new Valkey-based player store
func NewValkeyPlayerStore(client valkey.Client) PlayerStore {
	return &valkeyPlayerStore{client: client}
}

// NewValkeyPlayerStoreFromURL creates a new Valkey-based player store from a URL
func NewValkeyPlayerStoreFromURL(ctx context.Context, url string) (PlayerStore, error) {
	client, err := NewValkeyClient(ctx, ValkeyClientConfig{URL: url})
	if err != nil {
		return nil, fmt.Errorf("new valkey client: %w", err)
	}

	return &valkeyPlayerStore{client: client, ownsClient: true}, nil
}

func (v *valkeyPlayerStore) SetOnlinePlayer(ctx context.Context, networkID, playerID string, data OnlinePlayerData) error {
	if err := data.CheckFieldLengths(); err != nil {
		return err
	}

	existing, err := v.GetOnlinePlayer(ctx, networkID, playerID)
	if err != nil && !errors.Is(err, ErrKeyNotFound) {
		return fmt.Errorf("lookup existing player: %w", err)
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal player data: %w", err)
	}

	cmds := []valkey.Completed{
		v.client.B().Set().Key(playerOnlineKey(networkID, playerID)).Value(string(jsonData)).Build(),
		v.client.B().Sadd().Key(playerOnlineIndexKey(networkID)).Member(playerID).Build(),
	}

	if existing != nil && existing.ConnectedProxyName != "" && existing.ConnectedProxyName != data.ConnectedProxyName {
		cmds = append(cmds, v.client.B().Srem().Key(playerProxyKey(networkID, existing.ConnectedProxyName)).Member(playerID).Build())
	}
	if existing != nil && existing.ConnectedServerName != "" && existing.ConnectedServerName != data.ConnectedServerName {
		cmds = append(cmds, v.client.B().Srem().Key(playerServerKey(networkID, existing.ConnectedServerName)).Member(playerID).Build())
	}

	if data.ConnectedProxyName != "" {
		cmds = append(cmds, v.client.B().Sadd().Key(playerProxyKey(networkID, data.ConnectedProxyName)).Member(playerID).Build())
	}
	if data.ConnectedServerName != "" {
		cmds = append(cmds, v.client.B().Sadd().Key(playerServerKey(networkID, data.ConnectedServerName)).Member(playerID).Build())
	}

	for _, r := range v.client.DoMulti(ctx, cmds...) {
		if err := r.Error(); err != nil {
			return fmt.Errorf("set online player: %w", err)
		}
	}

	return nil
}

func (v *valkeyPlayerStore) GetOnlinePlayer(ctx context.Context, networkID, playerID string) (*OnlinePlayerData, error) {
	resp := v.client.Do(ctx, v.client.B().Get().Key(playerOnlineKey(networkID, playerID)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return nil, ErrKeyNotFound
		}
		return nil, fmt.Errorf("get player: %w", err)
	}

	data, err := resp.AsBytes()
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	var player OnlinePlayerData
	if err := json.Unmarshal(data, &player); err != nil {
		return nil, fmt.Errorf("unmarshal player: %w", err)
	}

	return &player, nil
}

func (v *valkeyPlayerStore) RemoveOnlinePlayer(ctx context.Context, networkID, playerID string) error {
	resp := removeOnlinePlayerLua.Exec(ctx, v.client, []string{
		playerOnlineKey(networkID, playerID),
		playerOnlineIndexKey(networkID),
	}, []string{
		playerServerKey(networkID, ""),
		playerProxyKey(networkID, ""),
		playerID,
	})
	if err := resp.Error(); err != nil {
		logger.Warn("failed to cleanup player data",
			zap.String("network_id", networkID),
			zap.String("player_id", playerID),
			zap.Error(err))
		return fmt.Errorf("remove online player: %w", err)
	}
	return nil
}

func (v *valkeyPlayerStore) GetOnlinePlayers(ctx context.Context, networkID string) ([]OnlinePlayerData, error) {
	resp := v.client.Do(ctx, v.client.B().Smembers().Key(playerOnlineIndexKey(networkID)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []OnlinePlayerData{}, nil
		}
		return nil, fmt.Errorf("get player index: %w", err)
	}

	playerIDs, err := resp.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("parse player IDs: %w", err)
	}

	if len(playerIDs) == 0 {
		return []OnlinePlayerData{}, nil
	}

	keys := make([]string, len(playerIDs))
	for i, id := range playerIDs {
		keys[i] = playerOnlineKey(networkID, id)
	}

	mgetResp := v.client.Do(ctx, v.client.B().Mget().Key(keys...).Build())
	if err := mgetResp.Error(); err != nil {
		return nil, fmt.Errorf("get player data: %w", err)
	}

	values, err := mgetResp.ToArray()
	if err != nil {
		return nil, fmt.Errorf("parse response array: %w", err)
	}

	players := make([]OnlinePlayerData, 0, len(values))
	for _, val := range values {
		if val.IsNil() {
			continue
		}
		data, err := val.AsBytes()
		if err != nil {
			continue
		}
		var player OnlinePlayerData
		if err := json.Unmarshal(data, &player); err != nil {
			continue
		}
		players = append(players, player)
	}

	return players, nil
}

func (v *valkeyPlayerStore) GetPlayersOnProxy(ctx context.Context, networkID, proxyName string) ([]OnlinePlayerData, error) {
	playerIDs, err := v.GetPlayerIDsOnProxy(ctx, networkID, proxyName)
	if err != nil {
		return nil, err
	}
	return v.loadPlayersByIDs(ctx, networkID, playerIDs)
}

func (v *valkeyPlayerStore) GetPlayerIDsOnProxy(ctx context.Context, networkID, proxyName string) ([]string, error) {
	resp := v.client.Do(ctx, v.client.B().Smembers().Key(playerProxyKey(networkID, proxyName)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("get proxy players: %w", err)
	}

	playerIDs, err := resp.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("parse proxy player IDs: %w", err)
	}

	return playerIDs, nil
}

func (v *valkeyPlayerStore) GetOnlinePlayerIDs(ctx context.Context, networkID string) ([]string, error) {
	resp := v.client.Do(ctx, v.client.B().Smembers().Key(playerOnlineIndexKey(networkID)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("get player index: %w", err)
	}

	playerIDs, err := resp.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("parse player IDs: %w", err)
	}

	return playerIDs, nil
}

func (v *valkeyPlayerStore) GetOnlinePlayerCount(ctx context.Context, networkID string) (int64, error) {
	resp := v.client.Do(ctx, v.client.B().Scard().Key(playerOnlineIndexKey(networkID)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("get player count: %w", err)
	}

	count, err := resp.AsInt64()
	if err != nil {
		return 0, fmt.Errorf("parse count: %w", err)
	}

	return count, nil
}

func (v *valkeyPlayerStore) GetPlayersOnServer(ctx context.Context, networkID, serverName string) ([]string, error) {
	resp := v.client.Do(ctx, v.client.B().Smembers().Key(playerServerKey(networkID, serverName)).Build())
	if err := resp.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("get server players: %w", err)
	}

	playerIDs, err := resp.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("parse player IDs: %w", err)
	}

	return playerIDs, nil
}

func (v *valkeyPlayerStore) GetOnlinePlayersOnServer(ctx context.Context, networkID, serverName string) ([]OnlinePlayerData, error) {
	playerIDs, err := v.GetPlayersOnServer(ctx, networkID, serverName)
	if err != nil {
		return nil, err
	}
	return v.loadPlayersByIDs(ctx, networkID, playerIDs)
}

func (v *valkeyPlayerStore) ComputeProxyHash(ctx context.Context, networkID, proxyName string) (uint32, error) {
	resp := proxyHashLua.Exec(ctx, v.client, []string{playerProxyKey(networkID, proxyName)}, []string{networkID})
	if err := resp.Error(); err != nil {
		return 0, fmt.Errorf("compute proxy hash: %w", err)
	}

	hashString, err := resp.ToString()
	if err != nil {
		return 0, fmt.Errorf("parse proxy hash: %w", err)
	}

	hashValue, err := strconv.ParseUint(hashString, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("parse proxy hash uint32: %w", err)
	}

	return uint32(hashValue), nil
}

func (v *valkeyPlayerStore) UpdatePlayerServer(ctx context.Context, networkID, playerID, _ string, newServer string) error {
	if err := checkConnectedServerNameLength(newServer); err != nil {
		return err
	}

	key := playerOnlineKey(networkID, playerID)
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("update player server: %w", err)
		}
		raw, err := v.client.Do(ctx, v.client.B().Get().Key(key).Build()).ToString()
		if valkey.IsValkeyNil(err) {
			return ErrKeyNotFound
		}
		if err != nil {
			return fmt.Errorf("get player for server update: %w", err)
		}
		updated, err := playerWithServer(raw, newServer)
		if err != nil {
			return err
		}
		result, err := updatePlayerServerLua.Exec(ctx, v.client, []string{key}, []string{
			playerServerKey(networkID, ""), playerID, newServer, raw, updated,
		}).AsInt64()
		if err != nil {
			return fmt.Errorf("update player server: %w", err)
		}
		switch result {
		case 0:
			return ErrKeyNotFound
		case 1:
			return nil
		case 2:
			// A writer changed presence after GET. Re-read it before patching.
			continue
		default:
			return fmt.Errorf("unexpected server update result: %d", result)
		}
	}
}

func playerWithServer(raw, newServer string) (string, error) {
	var player map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &player); err != nil {
		return "", fmt.Errorf("unmarshal player for server update: %w", err)
	}
	if player == nil {
		return "", errors.New("player for server update must be a JSON object")
	}
	server, err := json.Marshal(newServer)
	if err != nil {
		return "", fmt.Errorf("marshal server name: %w", err)
	}
	player["connected_server_name"] = server
	updated, err := json.Marshal(player)
	if err != nil {
		return "", fmt.Errorf("marshal player for server update: %w", err)
	}
	return string(updated), nil
}

func (v *valkeyPlayerStore) SetOnlinePlayerProjectionIfMissing(ctx context.Context, networkID, playerID string, projection OnlinePlayerProjection) error {
	properties := projection.Properties
	if properties == nil {
		properties = map[string]string{}
	}
	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return fmt.Errorf("marshal projection properties: %w", err)
	}

	resp := setOnlinePlayerProjectionIfMissingLua.Exec(ctx, v.client, []string{
		playerOnlineKey(networkID, playerID),
	}, []string{
		projection.FirstSeen.UTC().Format(time.RFC3339Nano),
		projection.LastSeen.UTC().Format(time.RFC3339Nano),
		strconv.FormatInt(projection.OnlineTimeSeconds, 10),
		string(propertiesJSON),
	})
	if err := resp.Error(); err != nil {
		return fmt.Errorf("set online player projection: %w", err)
	}
	return nil
}

func (v *valkeyPlayerStore) UpdateOnlinePlayerProjection(ctx context.Context, networkID, playerID string, projection OnlinePlayerProjection) error {
	properties := projection.Properties
	if properties == nil {
		properties = map[string]string{}
	}
	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return fmt.Errorf("marshal projection properties: %w", err)
	}

	resp := updateOnlinePlayerProjectionLua.Exec(ctx, v.client, []string{
		playerOnlineKey(networkID, playerID),
	}, []string{
		projection.FirstSeen.UTC().Format(time.RFC3339Nano),
		projection.LastSeen.UTC().Format(time.RFC3339Nano),
		strconv.FormatInt(projection.OnlineTimeSeconds, 10),
		string(propertiesJSON),
	})
	if err := resp.Error(); err != nil {
		return fmt.Errorf("update online player projection: %w", err)
	}
	return nil
}

func (v *valkeyPlayerStore) UpdateOnlinePlayerProperties(ctx context.Context, networkID, playerID string, properties map[string]string) error {
	if properties == nil {
		properties = map[string]string{}
	}
	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return fmt.Errorf("marshal projection properties: %w", err)
	}

	resp := updateOnlinePlayerPropertiesLua.Exec(ctx, v.client, []string{
		playerOnlineKey(networkID, playerID),
	}, []string{
		string(propertiesJSON),
	})
	if err := resp.Error(); err != nil {
		return fmt.Errorf("update online player properties: %w", err)
	}
	return nil
}

func (v *valkeyPlayerStore) loadPlayersByIDs(ctx context.Context, networkID string, playerIDs []string) ([]OnlinePlayerData, error) {
	if len(playerIDs) == 0 {
		return []OnlinePlayerData{}, nil
	}

	keys := make([]string, len(playerIDs))
	for i, id := range playerIDs {
		keys[i] = playerOnlineKey(networkID, id)
	}

	mgetResp := v.client.Do(ctx, v.client.B().Mget().Key(keys...).Build())
	if err := mgetResp.Error(); err != nil {
		return nil, fmt.Errorf("get player data: %w", err)
	}

	values, err := mgetResp.ToArray()
	if err != nil {
		return nil, fmt.Errorf("parse response array: %w", err)
	}

	players := make([]OnlinePlayerData, 0, len(values))
	for _, val := range values {
		if val.IsNil() {
			continue
		}
		data, err := val.AsBytes()
		if err != nil {
			continue
		}
		var player OnlinePlayerData
		if err := json.Unmarshal(data, &player); err != nil {
			continue
		}
		players = append(players, player)
	}

	return players, nil
}

func (v *valkeyPlayerStore) IsPlayerOnline(ctx context.Context, networkID, playerID string) bool {
	resp := v.client.Do(ctx, v.client.B().Sismember().Key(playerOnlineIndexKey(networkID)).Member(playerID).Build())
	if resp.Error() != nil {
		return false
	}

	result, err := resp.AsInt64()
	return err == nil && result == 1
}

func (v *valkeyPlayerStore) Close() error {
	if v.ownsClient {
		v.client.Close()
	}
	return nil
}
