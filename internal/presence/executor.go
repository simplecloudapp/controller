// Package presence reconciles cached player presence with active proxy state.
package presence

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/player"
	serverpkg "controller-v2/internal/server"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	compareTimeout          = 10 * time.Second
	unsupportedProxyBackoff = 15 * time.Minute
)

type requester interface {
	RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error)
}

type controllerNetworkQueries interface {
	GetNetworksForController(ctx context.Context, assignedControllerID pgtype.Text) ([]db.McNetwork, error)
}

type proxyTarget struct {
	serverID string
	name     string
}

type proxySnapshot struct {
	target        proxyTarget
	localPlayers  []cache.OnlinePlayerData
	remotePlayers []cache.OnlinePlayerData
}

// Executor reconciles player lifecycle state for networks assigned to this controller.
type Executor struct {
	currentControllerID string
	queries             controllerNetworkQueries
	scopeFactory        networkscope.Factory
	metadataStore       cache.MetadataStore
	playerStore         cache.PlayerStore
	playerService       lifecycleService
	requester           requester

	unsupportedMu      sync.Mutex
	unsupportedProxies map[string]time.Time // serverID → backoff expiry
}

type lifecycleService interface {
	ReconcileOnlinePlayer(ctx context.Context, networkID string, data cache.OnlinePlayerData) (*player.ReconcileOnlinePlayerResult, error)
	ForceDisconnect(ctx context.Context, params player.DisconnectParams) error
}

// NewExecutor creates a presence reconciler with the supplied stores and services.
func NewExecutor(
	currentControllerID string,
	queries controllerNetworkQueries,
	scopeFactory networkscope.Factory,
	metadataStore cache.MetadataStore,
	playerStore cache.PlayerStore,
	playerService lifecycleService,
	requester requester,
) *Executor {
	return &Executor{
		currentControllerID: currentControllerID,
		queries:             queries,
		scopeFactory:        scopeFactory,
		metadataStore:       metadataStore,
		playerStore:         playerStore,
		playerService:       playerService,
		requester:           requester,
		unsupportedProxies:  make(map[string]time.Time),
	}
}

// Execute reconciles player presence for every network assigned to this controller.
func (e *Executor) Execute(ctx context.Context) {
	e.purgeExpiredBackoffs()

	networks, err := e.queries.GetNetworksForController(ctx, pgtype.Text{String: e.currentControllerID, Valid: true})
	if err != nil {
		logger.Error("presence reconcile: get networks",
			zap.String("controller_id", e.currentControllerID),
			zap.Error(err))
		return
	}

	for _, network := range networks {
		if err := e.reconcileNetwork(ctx, network); err != nil {
			logger.Error("presence reconcile: network failed",
				zap.String("network_id", network.ID.String()),
				zap.Error(err))
		}
	}
}

func (e *Executor) reconcileNetwork(ctx context.Context, network db.McNetwork) error {
	proxies, err := e.listActiveProxies(ctx, network.ID)
	if err != nil {
		return fmt.Errorf("list active proxies: %w", err)
	}

	if len(proxies) == 0 {
		return nil
	}

	snapshots := make([]proxySnapshot, 0, len(proxies))
	for _, proxy := range proxies {
		if e.isBackedOff(proxy.serverID) {
			continue
		}
		snapshot, changed, err := e.compareProxy(ctx, network.ID.String(), proxy)
		if err != nil {
			e.markUnsupported(proxy.serverID)
			logger.Warn("presence reconcile: proxy compare failed, backing off",
				zap.String("network_id", network.ID.String()),
				zap.String("proxy", proxy.name),
				zap.String("server_id", proxy.serverID),
				zap.Duration("backoff", unsupportedProxyBackoff),
				zap.Error(err))
			continue
		}
		if changed {
			snapshots = append(snapshots, snapshot)
		}
	}

	if len(snapshots) == 0 {
		return nil
	}

	return e.applyProxySnapshots(ctx, network.ID.String(), snapshots)
}

// playerClaims tracks which proxies claim each player, used to detect
// players connected to multiple proxies simultaneously.
type playerClaims struct {
	count map[string]int
	owner map[string]string
}

func buildPlayerClaims(snapshots []proxySnapshot) playerClaims {
	claims := playerClaims{
		count: make(map[string]int),
		owner: make(map[string]string),
	}
	for _, snapshot := range snapshots {
		for _, p := range snapshot.remotePlayers {
			claims.count[p.PlayerID]++
			claims.owner[p.PlayerID] = snapshot.target.name
		}
	}
	return claims
}

func (e *Executor) applyProxySnapshots(ctx context.Context, networkID string, snapshots []proxySnapshot) error {
	claims := buildPlayerClaims(snapshots)

	for _, snapshot := range snapshots {
		e.reconcileRemotePlayers(ctx, networkID, snapshot, claims)
		e.disconnectStalePlayers(ctx, networkID, snapshot, claims)
	}

	return nil
}

func (e *Executor) reconcileRemotePlayers(ctx context.Context, networkID string, snapshot proxySnapshot, claims playerClaims) {
	for _, p := range snapshot.remotePlayers {
		if claims.count[p.PlayerID] > 1 {
			logger.Warn("presence reconcile: duplicate proxy claim",
				zap.String("network_id", networkID),
				zap.String("player_id", p.PlayerID))
			continue
		}
		if _, err := e.playerService.ReconcileOnlinePlayer(ctx, networkID, p); err != nil {
			logger.Warn("presence reconcile: reconcile online player failed",
				zap.String("network_id", networkID),
				zap.String("proxy", snapshot.target.name),
				zap.String("player_id", p.PlayerID),
				zap.Error(err))
		}
	}
}

func (e *Executor) disconnectStalePlayers(ctx context.Context, networkID string, snapshot proxySnapshot, claims playerClaims) {
	remoteIDs := make(map[string]struct{}, len(snapshot.remotePlayers))
	for _, p := range snapshot.remotePlayers {
		remoteIDs[p.PlayerID] = struct{}{}
	}

	for _, localPlayer := range snapshot.localPlayers {
		if _, exists := remoteIDs[localPlayer.PlayerID]; exists {
			continue
		}
		if claims.count[localPlayer.PlayerID] > 1 {
			continue
		}
		if owner, claimed := claims.owner[localPlayer.PlayerID]; claimed && owner != snapshot.target.name {
			continue
		}
		if err := e.playerService.ForceDisconnect(ctx, player.DisconnectParams{
			NetworkID: networkID,
			PlayerID:  localPlayer.PlayerID,
		}); err != nil {
			logger.Warn("presence reconcile: force disconnect failed",
				zap.String("network_id", networkID),
				zap.String("proxy", snapshot.target.name),
				zap.String("player_id", localPlayer.PlayerID),
				zap.Error(err))
		}
	}
}

func (e *Executor) listActiveProxies(ctx context.Context, networkID pgtype.UUID) ([]proxyTarget, error) {
	scope, err := e.scopeFactory.ForNetworkUUID(networkID)
	if err != nil {
		return nil, err
	}

	servers, err := scope.Queries().GetActiveServers(ctx)
	if err != nil {
		return nil, err
	}

	proxies := make([]proxyTarget, 0, len(servers))
	for _, server := range servers {
		metadata := serverpkg.GetOrFetchServerMetadata(ctx, scope, e.metadataStore, uuid.UUID(server.ID.Bytes), &server)
		if metadata == nil || !strings.EqualFold(metadata.ServerType, "PROXY") {
			continue
		}
		proxies = append(proxies, proxyTarget{
			serverID: server.ID.String(),
			name:     metadata.ServerName,
		})
	}

	return proxies, nil
}

func (e *Executor) compareProxy(ctx context.Context, networkID string, proxy proxyTarget) (proxySnapshot, bool, error) {
	localHash, err := e.playerStore.ComputeProxyHash(ctx, networkID, proxy.name)
	if err != nil {
		return proxySnapshot{}, false, fmt.Errorf("compute local proxy hash: %w", err)
	}

	requestBytes, err := proto.Marshal(&controllerv2.PresenceCompareRequest{Hash: localHash})
	if err != nil {
		return proxySnapshot{}, false, fmt.Errorf("marshal compare request: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, compareTimeout)
	defer cancel()

	subject := fmt.Sprintf("%s.server.%s.presence.compare", networkID, proxy.serverID)
	msg, err := e.requester.RequestWithContext(reqCtx, subject, requestBytes)
	if err != nil {
		return proxySnapshot{}, false, fmt.Errorf("request compare: %w", err)
	}

	var response controllerv2.ProxyPresenceCompareResponse
	if err := proto.Unmarshal(msg.Data, &response); err != nil {
		return proxySnapshot{}, false, fmt.Errorf("unmarshal compare response: %w", err)
	}

	if response.GetMatch() {
		return proxySnapshot{}, false, nil
	}

	localPlayers, err := e.playerStore.GetPlayersOnProxy(ctx, networkID, proxy.name)
	if err != nil {
		return proxySnapshot{}, false, fmt.Errorf("load local proxy players: %w", err)
	}

	remotePlayers := make([]cache.OnlinePlayerData, 0, len(response.Players))
	for _, snapshotPlayer := range response.Players {
		remotePlayers = append(remotePlayers, onlinePlayerFromProto(snapshotPlayer, proxy.name))
	}

	return proxySnapshot{
		target:        proxy,
		localPlayers:  localPlayers,
		remotePlayers: remotePlayers,
	}, true, nil
}

func onlinePlayerFromProto(snapshot *controllerv2.ProxyPresencePlayerSnapshot, fallbackProxyName string) cache.OnlinePlayerData {
	if snapshot == nil {
		return cache.OnlinePlayerData{ConnectedProxyName: fallbackProxyName}
	}

	proxyName := snapshot.GetConnectedProxyName()
	if proxyName == "" {
		proxyName = fallbackProxyName
	}
	loginTimestamp := time.Time{}
	if snapshot.GetLoginTimestampUnixMillis() > 0 {
		loginTimestamp = time.UnixMilli(snapshot.GetLoginTimestampUnixMillis()).UTC()
	}

	return cache.OnlinePlayerData{
		PlayerID:            snapshot.GetPlayerId(),
		Name:                snapshot.GetName(),
		DisplayName:         snapshot.GetDisplayName(),
		ConnectedServerName: snapshot.GetConnectedServerName(),
		ConnectedProxyName:  proxyName,
		LoginTimestamp:      loginTimestamp,
		ClientLanguage:      snapshot.GetClientLanguage(),
		ClientVersion:       snapshot.GetClientVersion(),
		OnlineMode:          snapshot.GetOnlineMode(),
		SessionID:           snapshot.GetSessionId(),
	}
}

func (e *Executor) isBackedOff(serverID string) bool {
	e.unsupportedMu.Lock()
	defer e.unsupportedMu.Unlock()

	expiry, exists := e.unsupportedProxies[serverID]
	if !exists {
		return false
	}
	if time.Now().After(expiry) {
		delete(e.unsupportedProxies, serverID)
		return false
	}
	return true
}

func (e *Executor) markUnsupported(serverID string) {
	e.unsupportedMu.Lock()
	defer e.unsupportedMu.Unlock()
	e.unsupportedProxies[serverID] = time.Now().Add(unsupportedProxyBackoff)
}

func (e *Executor) purgeExpiredBackoffs() {
	e.unsupportedMu.Lock()
	defer e.unsupportedMu.Unlock()

	now := time.Now()
	for serverID, expiry := range e.unsupportedProxies {
		if now.After(expiry) {
			delete(e.unsupportedProxies, serverID)
		}
	}
}
