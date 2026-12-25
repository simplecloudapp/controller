package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/logger"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const (
	// MaxPropertiesSize is the maximum size of player properties in bytes (4KB)
	MaxPropertiesSize = 4096
)

// ErrPlayerNotFound and the related sentinel errors describe invalid player operations.
var (
	ErrPlayerNotFound         = errors.New("player not found")
	ErrPlayerNotOnline        = errors.New("player not online")
	ErrPropertiesTooLarge     = errors.New("properties exceed maximum size")
	ErrSessionNotFound        = errors.New("session not found")
	ErrInvalidSessionID       = errors.New("invalid session ID")
	ErrPlayerPatchNoChanges   = errors.New("at least one player stat change is required")
	ErrPlayerOnlineTimeBounds = errors.New("online time must be greater than or equal to zero")
)

// Service handles player-related business logic.
type Service struct {
	database    DatabaseDependencies
	playerCache cache.PlayerStore
	publisher   *events.EventPublisher

	legacyHealInFlight atomic.Bool
}

// NewService creates a new Service.
func NewService(database DatabaseDependencies, playerCache cache.PlayerStore, publisher *events.EventPublisher) *Service {
	return &Service{
		database:    database,
		playerCache: playerCache,
		publisher:   publisher,
	}
}

// LoginParams contains parameters for player login
type LoginParams struct {
	NetworkID           string
	PlayerID            string // Minecraft UUID (this IS the player identifier)
	Name                string
	Texture             string // Base64 encoded skin texture
	DisplayName         string
	ConnectedProxyName  string
	ConnectedServerName string
	ClientLanguage      string
	ClientVersion       int32
	OnlineMode          bool
	AddressHash         string
}

// LoginResult contains the result of a player login
type LoginResult struct {
	SessionID         string
	PlayerID          string // Minecraft UUID (this IS the player identifier)
	Name              string
	DisplayName       string
	FirstSeen         time.Time
	LastSeen          time.Time
	OnlineTimeSeconds int64
	Properties        map[string]string
	IsNewPlayer       bool
	NameChanged       bool
	CurrentTexture    string
}

// Login handles player login - creates/updates player in DB and marks as online in cache
func (s *Service) Login(ctx context.Context, params LoginParams) (*LoginResult, error) {
	onlinePlayer := cache.OnlinePlayerData{
		PlayerID:            params.PlayerID,
		Name:                params.Name,
		DisplayName:         params.DisplayName,
		ConnectedServerName: params.ConnectedServerName,
		ConnectedProxyName:  params.ConnectedProxyName,
		ClientLanguage:      params.ClientLanguage,
		ClientVersion:       params.ClientVersion,
		OnlineMode:          params.OnlineMode,
	}
	if err := onlinePlayer.CheckFieldLengths(); err != nil {
		return nil, err
	}

	prepared, err := s.prepareLogin(ctx, params.NetworkID, params.PlayerID, params.Name, &params.Texture, params.ClientVersion)
	if err != nil {
		return nil, err
	}
	applyPreparedProjection(&onlinePlayer, prepared)

	// Preserve the previous single-active-session behavior from the cache-based implementation.
	if _, err := s.database.SessionLifecycle.EndPlayerSessionByPlayer(ctx, db.EndPlayerSessionByPlayerParams{
		NetworkID: prepared.networkUUID,
		PlayerID:  prepared.playerUUID,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("close previous active session: %w", err)
	}

	// Generate session ID
	sessionID := uuid.New().String()
	loginTime := time.Now()
	onlinePlayer.LoginTimestamp = loginTime
	onlinePlayer.SessionID = sessionID

	// Step 4: Set player online in Valkey first
	if err := s.playerCache.SetOnlinePlayer(ctx, params.NetworkID, params.PlayerID, onlinePlayer); err != nil {
		return nil, fmt.Errorf("set player online in cache: %w", err)
	}

	// Step 5: Create session in Postgres
	if _, err := s.createActiveSession(ctx, prepared.networkUUID, prepared.playerUUID, sessionID, loginTime, params.AddressHash, params.ClientVersion, params.OnlineMode); err != nil {
		_ = s.playerCache.RemoveOnlinePlayer(ctx, params.NetworkID, params.PlayerID)
		return nil, fmt.Errorf("create active session: %w", err)
	}

	result := &LoginResult{
		SessionID:         sessionID,
		PlayerID:          params.PlayerID,
		Name:              params.Name,
		DisplayName:       params.DisplayName,
		FirstSeen:         prepared.firstSeen,
		LastSeen:          prepared.lastSeen,
		OnlineTimeSeconds: prepared.onlineTimeSeconds,
		Properties:        prepared.properties,
		IsNewPlayer:       prepared.isNewPlayer,
		NameChanged:       prepared.nameChanged,
		CurrentTexture:    params.Texture,
	}

	s.publishLoginEvent(params.NetworkID, result, onlinePlayer.ConnectedProxyName, onlinePlayer.ConnectedServerName)
	s.publishProfileChangedEvent(params.NetworkID, params.PlayerID, prepared.profileChange)
	return result, nil
}

// DisconnectParams contains parameters for player disconnect
type DisconnectParams struct {
	NetworkID string
	PlayerID  string // Minecraft UUID (this IS the player identifier)
}

// DisconnectResult contains the result of a player disconnect
type DisconnectResult struct {
	SessionID              string
	SessionDurationSeconds int64
}

// ReconcileOnlinePlayerResult describes the online state established during reconciliation.
type ReconcileOnlinePlayerResult struct {
	PublishLogin        bool
	SessionID           string
	PlayerID            string
	Name                string
	DisplayName         string
	FirstSeen           time.Time
	LastSeen            time.Time
	OnlineTimeSeconds   int64
	Properties          map[string]string
	IsNewPlayer         bool
	NameChanged         bool
	ConnectedProxyName  string
	ConnectedServerName string
}

// Disconnect ends the session and credits its playtime before reporting the player offline.
func (s *Service) Disconnect(ctx context.Context, params DisconnectParams) (*DisconnectResult, error) {
	networkID, playerID, err := parseNetworkAndPlayerUUIDs(params.NetworkID, params.PlayerID)
	if err != nil {
		return nil, err
	}
	playerBeforeDisconnect, _ := s.GetPlayer(ctx, params.NetworkID, params.PlayerID)
	result, updatedPlayer, err := s.endSessionAndCreditPlaytime(ctx, networkID, playerID)
	if err != nil {
		return nil, err
	}

	_ = s.playerCache.RemoveOnlinePlayer(ctx, params.NetworkID, params.PlayerID)
	s.publishDisconnectEvent(params, result, playerBeforeDisconnect, updatedPlayer)
	return result, nil
}

// ForceDisconnect also attempts to remove stale presence when no session is open.
func (s *Service) ForceDisconnect(ctx context.Context, params DisconnectParams) error {
	_, err := s.Disconnect(ctx, params)
	if !errors.Is(err, ErrPlayerNotOnline) {
		return err
	}
	_ = s.playerCache.RemoveOnlinePlayer(ctx, params.NetworkID, params.PlayerID)
	logger.Warn("force disconnect found no active session",
		zap.String("network_id", params.NetworkID),
		zap.String("player_id", params.PlayerID))
	return nil
}

// Both writes must commit together. Once the session closes, a later disconnect
// cannot recover its playtime.
func (s *Service) endSessionAndCreditPlaytime(
	ctx context.Context,
	networkID, playerID pgtype.UUID,
) (*DisconnectResult, db.NetworkPlayer, error) {
	tx, err := s.database.Transactions.Begin(ctx)
	if err != nil {
		return nil, db.NetworkPlayer{}, fmt.Errorf("begin disconnect: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	queries := db.New(tx)
	session, err := queries.EndPlayerSessionByPlayer(ctx, db.EndPlayerSessionByPlayerParams{
		NetworkID: networkID,
		PlayerID:  playerID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, db.NetworkPlayer{}, ErrPlayerNotOnline
	}
	if err != nil {
		return nil, db.NetworkPlayer{}, fmt.Errorf("end session: %w", err)
	}

	elapsed := session.LogoutTime.Time.Sub(session.LoginTime.Time)
	seconds := int64(elapsed / time.Second)
	creditedSeconds := max(0, seconds)
	updatedPlayer, err := queries.IncrementNetworkPlayerOnlineTime(ctx, db.IncrementNetworkPlayerOnlineTimeParams{
		NetworkID:         networkID,
		PlayerID:          playerID,
		OnlineTimeSeconds: creditedSeconds,
	})
	if err != nil {
		return nil, db.NetworkPlayer{}, fmt.Errorf("update online time: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, db.NetworkPlayer{}, fmt.Errorf("commit disconnect: %w", err)
	}

	return &DisconnectResult{
		SessionID:              session.ID.String(),
		SessionDurationSeconds: creditedSeconds,
	}, updatedPlayer, nil
}

// SwitchServerParams contains parameters for server switch
type SwitchServerParams struct {
	NetworkID     string
	PlayerID      string // Minecraft UUID (this IS the player identifier)
	NewServerName string
}

// SwitchServer handles player server switch - updates cache
func (s *Service) SwitchServer(ctx context.Context, params SwitchServerParams) error {
	// Get current player data from cache
	onlineData, err := s.playerCache.GetOnlinePlayer(ctx, params.NetworkID, params.PlayerID)
	if err != nil {
		if errors.Is(err, cache.ErrKeyNotFound) {
			return ErrPlayerNotOnline
		}
		return fmt.Errorf("failed to get online player data: %w", err)
	}

	oldServer := onlineData.ConnectedServerName

	// Update player server in cache
	if err := s.playerCache.UpdatePlayerServer(ctx, params.NetworkID, params.PlayerID, oldServer, params.NewServerName); err != nil {
		return fmt.Errorf("failed to update player server: %w", err)
	}

	return nil
}

// ReconcileOnlinePlayer repairs session and cache state for a reported online player.
func (s *Service) ReconcileOnlinePlayer(ctx context.Context, networkID string, reportedPresence cache.OnlinePlayerData) (*ReconcileOnlinePlayerResult, error) {
	if err := reportedPresence.CheckFieldLengths(); err != nil {
		return nil, err
	}

	cachedPresence, presenceExists, err := s.getOnlinePlayerOptional(ctx, networkID, reportedPresence.PlayerID)
	if err != nil {
		return nil, err
	}

	activeSession, sessionExists, err := s.getActiveSessionForPlayerOptional(ctx, networkID, reportedPresence.PlayerID)
	if err != nil {
		return nil, err
	}

	s.resolveLoginTimestamp(&reportedPresence, cachedPresence, activeSession)
	s.resolveSessionID(&reportedPresence, cachedPresence, activeSession)
	// The session ID may come from a customer's proxy, so reject an invalid one before any state changes.
	if _, err := parseSessionID(reportedPresence.SessionID); err != nil {
		return nil, err
	}

	// Existing active session means the player is already logically online.
	// Refresh or recreate the cache presence from the proxy-reported snapshot.
	if sessionExists {
		if err := s.refreshReconciledPresence(ctx, networkID, &reportedPresence, cachedPresence); err != nil {
			return nil, err
		}
		return &ReconcileOnlinePlayerResult{
			PublishLogin: false,
			SessionID:    reportedPresence.SessionID,
			PlayerID:     reportedPresence.PlayerID,
		}, nil
	}

	// Cached presence plus proxy-reported presence means the player is still
	// online, so repair the missing active session without publishing a login.
	if presenceExists {
		if err := s.ensureOnlineProjection(ctx, networkID, &reportedPresence, cachedPresence); err != nil {
			return nil, err
		}
		if err := s.recreateSession(ctx, networkID, reportedPresence); err != nil {
			return nil, err
		}
		if err := s.playerCache.SetOnlinePlayer(ctx, networkID, reportedPresence.PlayerID, reportedPresence); err != nil {
			return nil, fmt.Errorf("refresh presence after session recreation: %w", err)
		}
		return &ReconcileOnlinePlayerResult{
			PublishLogin: false,
			SessionID:    reportedPresence.SessionID,
			PlayerID:     reportedPresence.PlayerID,
		}, nil
	}

	// Neither exists: full login flow.
	return s.reconcileFullLogin(ctx, networkID, reportedPresence)
}

func (s *Service) refreshReconciledPresence(ctx context.Context, networkID string, reconciledPresence *cache.OnlinePlayerData, cachedPresence *cache.OnlinePlayerData) error {
	if err := s.ensureOnlineProjection(ctx, networkID, reconciledPresence, cachedPresence); err != nil {
		return err
	}
	if err := s.playerCache.SetOnlinePlayer(ctx, networkID, reconciledPresence.PlayerID, *reconciledPresence); err != nil {
		return fmt.Errorf("refresh reconciled presence: %w", err)
	}
	return nil
}

func (s *Service) resolveLoginTimestamp(reconciledPresence *cache.OnlinePlayerData, cachedPresence *cache.OnlinePlayerData, activeSession *cache.ActiveSession) {
	if !reconciledPresence.LoginTimestamp.IsZero() {
		return
	}
	switch {
	case activeSession != nil:
		reconciledPresence.LoginTimestamp = activeSession.LoginTime
	case cachedPresence != nil:
		reconciledPresence.LoginTimestamp = cachedPresence.LoginTimestamp
	default:
		reconciledPresence.LoginTimestamp = time.Now().UTC()
	}
}

func (s *Service) resolveSessionID(reconciledPresence *cache.OnlinePlayerData, cachedPresence *cache.OnlinePlayerData, activeSession *cache.ActiveSession) {
	if activeSession != nil {
		reconciledPresence.SessionID = activeSession.ID
		return
	}
	if reconciledPresence.SessionID == "" && cachedPresence != nil && cachedPresence.SessionID != "" {
		reconciledPresence.SessionID = cachedPresence.SessionID
		return
	}
	if reconciledPresence.SessionID == "" {
		reconciledPresence.SessionID = uuid.NewString()
	}
}

func (s *Service) recreateSession(ctx context.Context, networkID string, reconciledPresence cache.OnlinePlayerData) error {
	networkUUID, playerUUID, err := parseNetworkAndPlayerUUIDs(networkID, reconciledPresence.PlayerID)
	if err != nil {
		return err
	}
	if _, err := s.createActiveSession(ctx, networkUUID, playerUUID, reconciledPresence.SessionID, reconciledPresence.LoginTimestamp, "", reconciledPresence.ClientVersion, reconciledPresence.OnlineMode); err != nil {
		return fmt.Errorf("recreate active session: %w", err)
	}
	return nil
}

func (s *Service) reconcileFullLogin(ctx context.Context, networkID string, reportedPresence cache.OnlinePlayerData) (*ReconcileOnlinePlayerResult, error) {
	prepared, err := s.prepareLogin(ctx, networkID, reportedPresence.PlayerID, reportedPresence.Name, nil, reportedPresence.ClientVersion)
	if err != nil {
		return nil, err
	}
	applyPreparedProjection(&reportedPresence, prepared)

	if err := s.playerCache.SetOnlinePlayer(ctx, networkID, reportedPresence.PlayerID, reportedPresence); err != nil {
		return nil, fmt.Errorf("create reconciled presence: %w", err)
	}

	if _, err := s.createActiveSession(ctx, prepared.networkUUID, prepared.playerUUID, reportedPresence.SessionID, reportedPresence.LoginTimestamp, "", reportedPresence.ClientVersion, reportedPresence.OnlineMode); err != nil {
		_ = s.playerCache.RemoveOnlinePlayer(ctx, networkID, reportedPresence.PlayerID)
		return nil, fmt.Errorf("create reconciled active session: %w", err)
	}

	result := &ReconcileOnlinePlayerResult{
		PublishLogin:        true,
		SessionID:           reportedPresence.SessionID,
		PlayerID:            reportedPresence.PlayerID,
		Name:                reportedPresence.Name,
		DisplayName:         reportedPresence.DisplayName,
		FirstSeen:           prepared.firstSeen,
		LastSeen:            prepared.lastSeen,
		OnlineTimeSeconds:   prepared.onlineTimeSeconds,
		Properties:          prepared.properties,
		IsNewPlayer:         prepared.isNewPlayer,
		NameChanged:         prepared.nameChanged,
		ConnectedProxyName:  reportedPresence.ConnectedProxyName,
		ConnectedServerName: reportedPresence.ConnectedServerName,
	}
	s.publishReconciledLoginEvent(networkID, result)
	s.publishProfileChangedEvent(networkID, reportedPresence.PlayerID, prepared.profileChange)
	return result, nil
}

func (s *Service) getOnlinePlayerOptional(ctx context.Context, networkID, playerID string) (*cache.OnlinePlayerData, bool, error) {
	player, err := s.playerCache.GetOnlinePlayer(ctx, networkID, playerID)
	if err != nil {
		if errors.Is(err, cache.ErrKeyNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("get online player: %w", err)
	}
	return player, true, nil
}

type preparedLogin struct {
	networkUUID       pgtype.UUID
	playerUUID        pgtype.UUID
	firstSeen         time.Time
	lastSeen          time.Time
	onlineTimeSeconds int64
	properties        map[string]string
	isNewPlayer       bool
	nameChanged       bool
	profileChange     *profileChange
}

// profileChange is the profile a login created, with the profile it replaced.
type profileChange struct {
	previous db.PlayerProfile
	current  db.PlayerProfile
}

// A nil reportedTexture means presence recovery has no skin information. An
// explicit empty texture from a login still replaces the previous texture.
func (s *Service) prepareLogin(ctx context.Context, networkID, playerID, name string, reportedTexture *string, clientVersion int32) (*preparedLogin, error) {
	networkUUID, playerUUID, err := parseNetworkAndPlayerUUIDs(networkID, playerID)
	if err != nil {
		return nil, err
	}

	globalPlayer, err := s.database.Registration.UpsertGlobalPlayer(ctx, playerUUID)
	if err != nil {
		return nil, fmt.Errorf("upsert global player: %w", err)
	}

	// The proxy's name and texture are unverified, so they only ever enter
	// this network's view of the player's profile history.
	latestProfile, err := s.database.Registration.GetLatestPlayerProfileForLogin(ctx, db.GetLatestPlayerProfileForLoginParams{
		PlayerID:  globalPlayer.ID,
		NetworkID: networkUUID,
	})
	texture := latestProfile.Texture.String
	if reportedTexture != nil {
		texture = *reportedTexture
	}
	nameChanged, createProfile, err := classifyProfileUpdate(latestProfile, err, name, texture)
	if err != nil {
		return nil, err
	}
	var change *profileChange
	if createProfile {
		createdProfile, err := s.database.Registration.CreatePlayerProfile(ctx, db.CreatePlayerProfileParams{
			PlayerID:  globalPlayer.ID,
			NetworkID: networkUUID,
			Name:      name,
			Texture:   pgtype.Text{String: texture, Valid: texture != ""},
		})
		if err != nil {
			return nil, fmt.Errorf("create player profile: %w", err)
		}
		// A player with no earlier profile in this network's view, which also holds
		// the rows without a network, replaces none, so it is no change.
		if latestProfile.ID.Valid {
			change = &profileChange{previous: latestProfile, current: createdProfile}
		}
	}

	networkPlayer, err := s.database.Registration.UpsertNetworkPlayer(ctx, db.UpsertNetworkPlayerParams{
		NetworkID:     networkUUID,
		PlayerID:      globalPlayer.ID,
		ClientVersion: pgtype.Int4{Int32: clientVersion, Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("upsert network player: %w", err)
	}

	properties := make(map[string]string)
	if len(networkPlayer.Properties) > 0 {
		_ = json.Unmarshal(networkPlayer.Properties, &properties)
	}

	return &preparedLogin{
		networkUUID:       networkUUID,
		playerUUID:        playerUUID,
		firstSeen:         networkPlayer.FirstSeen.Time,
		lastSeen:          networkPlayer.LastSeen.Time,
		onlineTimeSeconds: networkPlayer.OnlineTimeSeconds,
		properties:        properties,
		isNewPlayer:       networkPlayer.IsNew,
		nameChanged:       nameChanged,
		profileChange:     change,
	}, nil
}

func classifyProfileUpdate(latestProfile db.PlayerProfile, lookupErr error, name, texture string) (bool, bool, error) {
	if errors.Is(lookupErr, pgx.ErrNoRows) {
		return false, true, nil
	}
	if lookupErr != nil {
		return false, false, fmt.Errorf("get latest player profile: %w", lookupErr)
	}

	nameChanged := latestProfile.Name != name
	skinChanged := !sameProfileTextures(latestProfile.Texture.String, texture)
	return nameChanged, nameChanged || skinChanged, nil
}

func parseNetworkAndPlayerUUIDs(networkID, playerID string) (pgtype.UUID, pgtype.UUID, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("invalid network ID: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("invalid player UUID: %w", err)
	}

	return networkUUID, playerUUID, nil
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
