package cache

import (
	"context"
	"sync"
)

// memoryPlayerStore implements PlayerStore using in-memory storage (fallback)
type memoryPlayerStore struct {
	players     map[string]OnlinePlayerData // key: networkID:playerID
	onlineIndex map[string]map[string]bool  // networkID -> set of playerIDs
	proxyIndex  map[string]map[string]bool  // networkID:proxyName -> set of playerIDs
	serverIndex map[string]map[string]bool  // networkID:serverName -> set of playerIDs
	mu          sync.RWMutex
}

// NewMemoryPlayerStore creates a new in-memory player store
func NewMemoryPlayerStore() PlayerStore {
	return &memoryPlayerStore{
		players:     make(map[string]OnlinePlayerData),
		onlineIndex: make(map[string]map[string]bool),
		proxyIndex:  make(map[string]map[string]bool),
		serverIndex: make(map[string]map[string]bool),
	}
}

func (m *memoryPlayerStore) playerKey(networkID, playerID string) string {
	return networkID + ":" + playerID
}

func (m *memoryPlayerStore) serverKey(networkID, serverName string) string {
	return networkID + ":" + serverName
}

func (m *memoryPlayerStore) proxyKey(networkID, proxyName string) string {
	return networkID + ":" + proxyName
}

func (m *memoryPlayerStore) SetOnlinePlayer(_ context.Context, networkID, playerID string, data OnlinePlayerData) error {
	if err := data.CheckFieldLengths(); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	if existing, exists := m.players[key]; exists {
		if existing.ConnectedProxyName != "" && existing.ConnectedProxyName != data.ConnectedProxyName {
			delete(m.proxyIndex[m.proxyKey(networkID, existing.ConnectedProxyName)], playerID)
		}
		if existing.ConnectedServerName != "" && existing.ConnectedServerName != data.ConnectedServerName {
			delete(m.serverIndex[m.serverKey(networkID, existing.ConnectedServerName)], playerID)
		}
	}
	m.players[key] = data

	if m.onlineIndex[networkID] == nil {
		m.onlineIndex[networkID] = make(map[string]bool)
	}
	m.onlineIndex[networkID][playerID] = true

	if data.ConnectedProxyName != "" {
		proxyKey := m.proxyKey(networkID, data.ConnectedProxyName)
		if m.proxyIndex[proxyKey] == nil {
			m.proxyIndex[proxyKey] = make(map[string]bool)
		}
		m.proxyIndex[proxyKey][playerID] = true
	}

	if data.ConnectedServerName != "" {
		serverKey := m.serverKey(networkID, data.ConnectedServerName)
		if m.serverIndex[serverKey] == nil {
			m.serverIndex[serverKey] = make(map[string]bool)
		}
		m.serverIndex[serverKey][playerID] = true
	}

	return nil
}

func (m *memoryPlayerStore) GetOnlinePlayer(_ context.Context, networkID, playerID string) (*OnlinePlayerData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists {
		return nil, ErrKeyNotFound
	}

	return &player, nil
}

func (m *memoryPlayerStore) RemoveOnlinePlayer(_ context.Context, networkID, playerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists {
		return nil
	}

	if player.ConnectedProxyName != "" {
		proxyKey := m.proxyKey(networkID, player.ConnectedProxyName)
		delete(m.proxyIndex[proxyKey], playerID)
	}
	if player.ConnectedServerName != "" {
		serverKey := m.serverKey(networkID, player.ConnectedServerName)
		delete(m.serverIndex[serverKey], playerID)
	}

	delete(m.onlineIndex[networkID], playerID)
	delete(m.players, key)

	return nil
}

func (m *memoryPlayerStore) GetOnlinePlayers(_ context.Context, networkID string) ([]OnlinePlayerData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	index := m.onlineIndex[networkID]
	if index == nil {
		return []OnlinePlayerData{}, nil
	}

	players := make([]OnlinePlayerData, 0, len(index))
	for playerID := range index {
		key := m.playerKey(networkID, playerID)
		if player, exists := m.players[key]; exists {
			players = append(players, player)
		}
	}

	return players, nil
}

func (m *memoryPlayerStore) GetPlayersOnProxy(_ context.Context, networkID, proxyName string) ([]OnlinePlayerData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	proxyKey := m.proxyKey(networkID, proxyName)
	index := m.proxyIndex[proxyKey]
	if index == nil {
		return []OnlinePlayerData{}, nil
	}

	players := make([]OnlinePlayerData, 0, len(index))
	for playerID := range index {
		key := m.playerKey(networkID, playerID)
		if player, exists := m.players[key]; exists {
			players = append(players, player)
		}
	}

	return players, nil
}

func (m *memoryPlayerStore) GetPlayerIDsOnProxy(_ context.Context, networkID, proxyName string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	index := m.proxyIndex[m.proxyKey(networkID, proxyName)]
	if index == nil {
		return []string{}, nil
	}

	ids := make([]string, 0, len(index))
	for playerID := range index {
		ids = append(ids, playerID)
	}

	return ids, nil
}

func (m *memoryPlayerStore) GetOnlinePlayerIDs(_ context.Context, networkID string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	index := m.onlineIndex[networkID]
	if index == nil {
		return []string{}, nil
	}

	ids := make([]string, 0, len(index))
	for playerID := range index {
		ids = append(ids, playerID)
	}

	return ids, nil
}

func (m *memoryPlayerStore) GetOnlinePlayerCount(_ context.Context, networkID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	index := m.onlineIndex[networkID]
	if index == nil {
		return 0, nil
	}

	return int64(len(index)), nil
}

func (m *memoryPlayerStore) GetPlayersOnServer(_ context.Context, networkID, serverName string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	serverKey := m.serverKey(networkID, serverName)
	index := m.serverIndex[serverKey]
	if index == nil {
		return []string{}, nil
	}

	ids := make([]string, 0, len(index))
	for playerID := range index {
		ids = append(ids, playerID)
	}

	return ids, nil
}

func (m *memoryPlayerStore) GetOnlinePlayersOnServer(_ context.Context, networkID, serverName string) ([]OnlinePlayerData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	serverKey := m.serverKey(networkID, serverName)
	index := m.serverIndex[serverKey]
	if index == nil {
		return []OnlinePlayerData{}, nil
	}

	players := make([]OnlinePlayerData, 0, len(index))
	for playerID := range index {
		key := m.playerKey(networkID, playerID)
		if player, exists := m.players[key]; exists {
			players = append(players, player)
		}
	}

	return players, nil
}

func (m *memoryPlayerStore) ComputeProxyHash(ctx context.Context, networkID, proxyName string) (uint32, error) {
	players, err := m.GetPlayersOnProxy(ctx, networkID, proxyName)
	if err != nil {
		return 0, err
	}
	return computeProxyHashFromPlayers(players), nil
}

func (m *memoryPlayerStore) UpdatePlayerServer(_ context.Context, networkID, playerID, _ string, newServer string) error {
	if err := checkConnectedServerNameLength(newServer); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists {
		return ErrKeyNotFound
	}

	if player.ConnectedServerName != "" {
		oldServerKey := m.serverKey(networkID, player.ConnectedServerName)
		delete(m.serverIndex[oldServerKey], playerID)
	}

	if newServer != "" {
		newServerKey := m.serverKey(networkID, newServer)
		if m.serverIndex[newServerKey] == nil {
			m.serverIndex[newServerKey] = make(map[string]bool)
		}
		m.serverIndex[newServerKey][playerID] = true
	}

	player.ConnectedServerName = newServer
	m.players[key] = player

	return nil
}

func (m *memoryPlayerStore) SetOnlinePlayerProjectionIfMissing(_ context.Context, networkID, playerID string, projection OnlinePlayerProjection) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists || !player.FirstSeen.IsZero() {
		return nil
	}

	player.FirstSeen = projection.FirstSeen
	player.LastSeen = projection.LastSeen
	player.OnlineTimeSeconds = projection.OnlineTimeSeconds
	player.Properties = cloneStringMap(projection.Properties)
	m.players[key] = player
	return nil
}

func (m *memoryPlayerStore) UpdateOnlinePlayerProjection(_ context.Context, networkID, playerID string, projection OnlinePlayerProjection) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists {
		return nil
	}

	player.FirstSeen = projection.FirstSeen
	player.LastSeen = projection.LastSeen
	player.OnlineTimeSeconds = projection.OnlineTimeSeconds
	player.Properties = cloneStringMap(projection.Properties)
	m.players[key] = player
	return nil
}

func (m *memoryPlayerStore) UpdateOnlinePlayerProperties(_ context.Context, networkID, playerID string, properties map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.playerKey(networkID, playerID)
	player, exists := m.players[key]
	if !exists {
		return nil
	}

	player.Properties = cloneStringMap(properties)
	m.players[key] = player
	return nil
}

func (m *memoryPlayerStore) IsPlayerOnline(_ context.Context, networkID, playerID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	index := m.onlineIndex[networkID]
	if index == nil {
		return false
	}

	return index[playerID]
}

func (m *memoryPlayerStore) Close() error {
	return nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
