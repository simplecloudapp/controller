package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// The values player_client_settings accepts: these chat modes and main hands,
// view distances from 2 to 32 chunks (the range the vanilla client offers),
// and locales of up to 10 characters. Postgres also refuses the NUL character
// in the locale and the skin parts.
const (
	storedChatModeEnabled      = "ENABLED"
	storedChatModeCommandsOnly = "COMMANDS_ONLY"
	storedChatModeHidden       = "HIDDEN"
	storedMainHandLeft         = "LEFT"
	storedMainHandRight        = "RIGHT"
	minStoredViewDistance      = 2
	maxStoredViewDistance      = 32
	maxStoredLocaleLength      = 10
)

// The values that stand for an unknown view distance and locale. Both are
// stored as NULL: the table's range check refuses a view distance of 0.
const (
	unknownViewDistance = 0
	unknownLocale       = ""
)

var (
	storedChatModes = []string{storedChatModeEnabled, storedChatModeCommandsOnly, storedChatModeHidden}
	storedMainHands = []string{storedMainHandLeft, storedMainHandRight}
)

// ErrInvalidClientSettings reports client settings that player_client_settings
// can't store, such as an unknown chat mode.
var ErrInvalidClientSettings = errors.New("invalid client settings")

// The column defaults of player_client_settings. GetClientSettings returns
// them for a session without stored settings, and the proxy settings handler
// stores them for an unset or unknown value.
const (
	defaultChatMode = storedChatModeEnabled
	defaultMainHand = storedMainHandRight
)

// UpdateClientSettings updates client settings for a player's active session.
// Settings the table can't store return ErrInvalidClientSettings with the
// reason. View distance 0 and an empty locale mean unknown.
func (s *Service) UpdateClientSettings(ctx context.Context, networkID, playerID string, settings cache.ClientSettings) error {
	if err := validateClientSettings(settings); err != nil {
		return err
	}

	session, err := s.getActiveSessionForPlayer(ctx, networkID, playerID)
	if err != nil {
		return err
	}

	skinPartsJSON, err := json.Marshal(settings.SkinParts)
	if err != nil {
		return fmt.Errorf("marshal client settings skin parts: %w", err)
	}

	row, err := s.database.ClientSettings.UpsertPlayerClientSettings(ctx, db.UpsertPlayerClientSettingsParams{
		SessionID:            pgtype.UUID{Bytes: uuid.MustParse(session.ID), Valid: true},
		ChatMode:             settings.ChatMode,
		Locale:               pgtype.Text{String: settings.Locale, Valid: settings.Locale != unknownLocale},
		MainHand:             settings.MainHand,
		ViewDistance:         toViewDistanceColumn(settings.ViewDistance),
		ChatColors:           settings.ChatColors,
		ClientListingAllowed: settings.ClientListingAllowed,
		SkinParts:            skinPartsJSON,
	})
	if err != nil {
		return fmt.Errorf("upsert client settings: %w", err)
	}

	s.publishClientSettingsUpdatedEvent(networkID, playerID, row, settings.SkinParts)
	return nil
}

// validateClientSettings checks settings against the checks and column sizes
// of player_client_settings, so a caller gets the reason instead of a database
// error that refuses the whole row.
func validateClientSettings(settings cache.ClientSettings) error {
	if !slices.Contains(storedChatModes, settings.ChatMode) {
		return fmt.Errorf("%w: chat_mode %q is not one of %s", ErrInvalidClientSettings, settings.ChatMode, strings.Join(storedChatModes, ", "))
	}
	if !slices.Contains(storedMainHands, settings.MainHand) {
		return fmt.Errorf("%w: main_hand %q is not one of %s", ErrInvalidClientSettings, settings.MainHand, strings.Join(storedMainHands, ", "))
	}
	viewDistanceKnown := settings.ViewDistance != unknownViewDistance
	if viewDistanceKnown && !fitsViewDistanceRange(settings.ViewDistance) {
		return fmt.Errorf("%w: view_distance %d is not between %d and %d, or %d for unknown", ErrInvalidClientSettings, settings.ViewDistance, minStoredViewDistance, maxStoredViewDistance, unknownViewDistance)
	}
	if !fitsLocaleColumn(settings.Locale) {
		return fmt.Errorf("%w: locale %q is longer than %d characters or contains a NUL character", ErrInvalidClientSettings, settings.Locale, maxStoredLocaleLength)
	}
	for _, skinPart := range settings.SkinParts {
		if !fitsSkinPartsColumn(skinPart) {
			return fmt.Errorf("%w: skin part %q contains a NUL character", ErrInvalidClientSettings, skinPart)
		}
	}
	return nil
}

// fitsLocaleColumn reports whether player_client_settings can hold locale: at
// most 10 characters, and no NUL character, which Postgres refuses in text.
func fitsLocaleColumn(locale string) bool {
	fitsLength := utf8.RuneCountInString(locale) <= maxStoredLocaleLength
	return fitsLength && !strings.ContainsRune(locale, 0)
}

// fitsSkinPartsColumn reports whether player_client_settings can hold skinPart.
// Postgres refuses the NUL character in its JSONB column.
func fitsSkinPartsColumn(skinPart string) bool {
	return !strings.ContainsRune(skinPart, 0)
}

// fitsViewDistanceRange reports whether viewDistance is in the range that
// player_client_settings accepts for a known view distance. An unknown view
// distance is stored as NULL instead.
func fitsViewDistanceRange(viewDistance int32) bool {
	return viewDistance >= minStoredViewDistance && viewDistance <= maxStoredViewDistance
}

// toViewDistanceColumn returns the column value for a view distance, with 0
// as NULL. GetClientSettings returns 0 when no view distance is stored, so an
// update that merges into those settings passes 0 back, and the table's range
// check accepts only NULL for an unknown view distance.
func toViewDistanceColumn(viewDistance int32) pgtype.Int4 {
	known := viewDistance != unknownViewDistance
	return pgtype.Int4{Int32: viewDistance, Valid: known}
}

// GetClientSettings retrieves client settings for a player's active session.
func (s *Service) GetClientSettings(ctx context.Context, networkID, playerID string) (*cache.ClientSettings, error) {
	session, err := s.getActiveSessionForPlayer(ctx, networkID, playerID)
	if err != nil {
		return nil, err
	}

	row, err := s.database.ClientSettings.GetPlayerClientSettings(ctx, pgtype.UUID{Bytes: uuid.MustParse(session.ID), Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &cache.ClientSettings{
				ChatMode:             defaultChatMode,
				MainHand:             defaultMainHand,
				ChatColors:           true,
				ClientListingAllowed: true,
				SkinParts:            []string{},
			}, nil
		}
		return nil, fmt.Errorf("get client settings: %w", err)
	}

	var skinParts []string
	if len(row.SkinParts) > 0 {
		if err := json.Unmarshal(row.SkinParts, &skinParts); err != nil {
			return nil, fmt.Errorf("unmarshal client settings skin parts: %w", err)
		}
	}

	return &cache.ClientSettings{
		ChatMode:             row.ChatMode,
		Locale:               row.Locale.String,
		MainHand:             row.MainHand,
		ViewDistance:         row.ViewDistance.Int32,
		ChatColors:           row.ChatColors,
		ClientListingAllowed: row.ClientListingAllowed,
		SkinParts:            skinParts,
	}, nil
}

// Session represents a play session.
type Session struct {
	ID            string
	NetworkID     string
	PlayerID      string // Minecraft UUID (this IS the player identifier)
	AddressHash   string
	ClientVersion int32
	OnlineMode    bool
	LoginTime     time.Time
	LogoutTime    *time.Time
}

// GetPlayerSessions retrieves session history for a player on a network.
func (s *Service) GetPlayerSessions(ctx context.Context, networkID, playerID string, limit, offset int32) ([]Session, int64, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, 0, fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return nil, 0, fmt.Errorf("invalid player UUID format: %w", err)
	}

	count, err := s.database.SessionHistory.CountPlayerSessions(ctx, db.CountPlayerSessionsParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count sessions: %w", err)
	}

	sessions, err := s.database.SessionHistory.ListPlayerSessions(ctx, db.ListPlayerSessionsParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list sessions: %w", err)
	}

	result := make([]Session, 0, len(sessions))
	for _, sess := range sessions {
		ps := Session{
			ID:            sess.ID.String(),
			NetworkID:     sess.NetworkID.String(),
			PlayerID:      sess.PlayerID.String(),
			AddressHash:   sess.AddressHash.String,
			ClientVersion: sess.ClientVersion.Int32,
			OnlineMode:    sess.OnlineMode,
			LoginTime:     sess.LoginTime.Time,
		}
		if sess.LogoutTime.Valid {
			logoutTime := sess.LogoutTime.Time
			ps.LogoutTime = &logoutTime
		}
		result = append(result, ps)
	}

	return result, count, nil
}

// ClientVersionCount is how many players use one client version.
type ClientVersionCount struct {
	ClientVersion int32 // Minecraft protocol number; 0 when it was not recorded
	PlayerCount   int64
}

// CountPlayersByClientVersion counts the players seen on a network since the
// given time, each once by the client version of their latest login, with the
// most used version first.
func (s *Service) CountPlayersByClientVersion(ctx context.Context, networkID string, since time.Time) ([]ClientVersionCount, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID format: %w", err)
	}

	rows, err := s.database.SessionHistory.CountPlayersByClientVersion(ctx, db.CountPlayersByClientVersionParams{
		NetworkID: networkUUID,
		Since:     pgtype.Timestamptz{Time: since, Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("count players by client version: %w", err)
	}

	counts := make([]ClientVersionCount, 0, len(rows))
	for _, row := range rows {
		counts = append(counts, ClientVersionCount{ClientVersion: row.ClientVersion, PlayerCount: row.PlayerCount})
	}
	return counts, nil
}

// GetCurrentSession retrieves the current active session for a player.
func (s *Service) GetCurrentSession(ctx context.Context, networkID, playerID string) (*Session, *cache.ClientSettings, error) {
	session, err := s.getActiveSessionForPlayer(ctx, networkID, playerID)
	if err != nil {
		return nil, nil, err
	}

	ps := &Session{
		ID:            session.ID,
		NetworkID:     session.NetworkID,
		PlayerID:      session.PlayerID,
		AddressHash:   session.AddressHash,
		ClientVersion: session.ClientVersion,
		OnlineMode:    session.OnlineMode,
		LoginTime:     session.LoginTime,
	}

	settings, _ := s.GetClientSettings(ctx, networkID, playerID)

	return ps, settings, nil
}

// GetSessionBySessionID retrieves an active session by its session ID.
func (s *Service) GetSessionBySessionID(ctx context.Context, sessionID string) (*cache.ActiveSession, error) {
	sessionUUID, err := parseSessionID(sessionID)
	if err != nil {
		return nil, err
	}

	row, err := s.database.ActiveSessions.GetActiveSessionByID(ctx, pgtype.UUID{Bytes: sessionUUID, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("get active session by ID: %w", err)
	}

	return playerSessionRowToActiveSession(row), nil
}

func (s *Service) getActiveSessionForPlayer(ctx context.Context, networkID, playerID string) (*cache.ActiveSession, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return nil, fmt.Errorf("invalid player UUID: %w", err)
	}

	row, err := s.database.ActiveSessions.GetActiveSessionForPlayer(ctx, db.GetActiveSessionForPlayerParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotOnline
		}
		return nil, fmt.Errorf("get active session: %w", err)
	}

	return playerSessionRowToActiveSession(row), nil
}

func (s *Service) getActiveSessionForPlayerOptional(ctx context.Context, networkID, playerID string) (*cache.ActiveSession, bool, error) {
	session, err := s.getActiveSessionForPlayer(ctx, networkID, playerID)
	if err != nil {
		if errors.Is(err, ErrPlayerNotOnline) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return session, true, nil
}

func playerSessionRowToActiveSession(row db.PlayerSession) *cache.ActiveSession {
	return &cache.ActiveSession{
		ID:            row.ID.String(),
		NetworkID:     row.NetworkID.String(),
		PlayerID:      row.PlayerID.String(),
		AddressHash:   row.AddressHash.String,
		ClientVersion: row.ClientVersion.Int32,
		OnlineMode:    row.OnlineMode,
		LoginTime:     row.LoginTime.Time,
	}
}

func (s *Service) createActiveSession(
	ctx context.Context,
	networkUUID pgtype.UUID,
	playerUUID pgtype.UUID,
	sessionID string,
	loginTime time.Time,
	addressHash string,
	clientVersion int32,
	onlineMode bool,
) (db.PlayerSession, error) {
	sessionUUID, err := parseSessionID(sessionID)
	if err != nil {
		return db.PlayerSession{}, err
	}
	loginTime = normalizeSessionLoginTime(loginTime)
	return s.database.SessionLifecycle.CreatePlayerSessionWithID(ctx, db.CreatePlayerSessionWithIDParams{
		ID:            pgtype.UUID{Bytes: sessionUUID, Valid: true},
		NetworkID:     networkUUID,
		PlayerID:      playerUUID,
		AddressHash:   pgtype.Text{String: addressHash, Valid: addressHash != ""},
		ClientVersion: pgtype.Int4{Int32: clientVersion, Valid: true},
		OnlineMode:    onlineMode,
		LoginTime:     pgtype.Timestamptz{Time: loginTime.UTC(), Valid: true},
	})
}

// parseSessionID parses a session ID that may come from an untrusted proxy.
func parseSessionID(sessionID string) (uuid.UUID, error) {
	sessionUUID, err := uuid.Parse(sessionID)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("%w: %w", ErrInvalidSessionID, err)
	}
	return sessionUUID, nil
}

func normalizeSessionLoginTime(loginTime time.Time) time.Time {
	if loginTime.IsZero() || loginTime.UnixMilli() <= 0 {
		return time.Now().UTC()
	}
	return loginTime.UTC()
}
