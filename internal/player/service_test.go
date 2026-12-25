package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func newTestPlayerService(executor db.DBTX, playerCache cache.PlayerStore, publisher *events.EventPublisher) *Service {
	queries := db.New(executor)
	return NewService(DatabaseDependencies{
		ProfileHistory:   queries,
		Registration:     queries,
		Lookup:           queries,
		Counts:           queries,
		Lists:            queries,
		ClientSettings:   queries,
		SessionHistory:   queries,
		ActiveSessions:   queries,
		SessionLifecycle: queries,
		PropertyReader:   queries,
		PropertyWriter:   queries,
		Stats:            queries,
	}, playerCache, publisher)
}

func TestGetClientSettingsReturnsDefaultsWhenUnset(t *testing.T) {
	t.Parallel()

	sessionID := uuid.New()
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetActiveSessionForPlayer"):
				return newFakeRow(activeSessionRow(sessionID))
			case strings.Contains(sql, "GetPlayerClientSettings"):
				return newFakeRowError(pgx.ErrNoRows)
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	settings, err := service.GetClientSettings(context.Background(), uuid.NewString(), uuid.NewString())
	if err != nil {
		t.Fatalf("GetClientSettings() error = %v", err)
	}

	if settings.ChatMode != "ENABLED" {
		t.Fatalf("ChatMode = %q, want ENABLED", settings.ChatMode)
	}
	if settings.MainHand != "RIGHT" {
		t.Fatalf("MainHand = %q, want RIGHT", settings.MainHand)
	}
	if !settings.ChatColors || !settings.ClientListingAllowed {
		t.Fatal("default booleans not applied")
	}
	if len(settings.SkinParts) != 0 {
		t.Fatalf("SkinParts length = %d, want 0", len(settings.SkinParts))
	}
}

func TestGetCurrentSessionReadsSessionAndSettingsFromDB(t *testing.T) {
	t.Parallel()

	sessionID := uuid.New()
	loginTime := time.Now().UTC().Truncate(time.Second)
	skinParts, err := json.Marshal([]string{"CAPE", "JACKET"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetActiveSessionForPlayer"):
				return newFakeRow(activeSessionRowWithLogin(sessionID, loginTime))
			case strings.Contains(sql, "GetPlayerClientSettings"):
				return newFakeRow(playerClientSettingsRow(sessionID, skinParts))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	session, settings, err := service.GetCurrentSession(context.Background(), uuid.NewString(), uuid.NewString())
	if err != nil {
		t.Fatalf("GetCurrentSession() error = %v", err)
	}

	if session.ID != sessionID.String() {
		t.Fatalf("session.ID = %q, want %q", session.ID, sessionID.String())
	}
	if !session.LoginTime.Equal(loginTime) {
		t.Fatalf("session.LoginTime = %v, want %v", session.LoginTime, loginTime)
	}
	if settings == nil {
		t.Fatal("settings = nil, want non-nil")
	}
	if settings.Locale != "en_US" {
		t.Fatalf("settings.Locale = %q, want en_US", settings.Locale)
	}
	if len(settings.SkinParts) != 2 {
		t.Fatalf("settings.SkinParts length = %d, want 2", len(settings.SkinParts))
	}
}

func TestGetSessionBySessionIDRejectsInvalidSessionID(t *testing.T) {
	t.Parallel()

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
	}
	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)
	invalidSessionID := "x"

	_, err := service.GetSessionBySessionID(context.Background(), invalidSessionID)
	if !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("GetSessionBySessionID() error = %v, want ErrInvalidSessionID", err)
	}
}

func TestGetSessionBySessionIDRejectsLoggedOutSession(t *testing.T) {
	t.Parallel()

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			if !strings.Contains(sql, "GetActiveSessionByID") {
				t.Fatalf("unexpected query: %s", sql)
			}
			return newFakeRowError(pgx.ErrNoRows)
		},
	}

	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	_, err := service.GetSessionBySessionID(context.Background(), uuid.NewString())
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("GetSessionBySessionID() error = %v, want ErrSessionNotFound", err)
	}
}

func TestLoginRollsBackPresenceWhenSessionCreateFails(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Second)

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "UpsertGlobalPlayer"):
				return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
			case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
				return newFakeRowError(pgx.ErrNoRows)
			case strings.Contains(sql, "CreatePlayerProfile"):
				return newFakeRow(playerProfileCreateRow(args[0].(pgtype.UUID), now))
			case strings.Contains(sql, "UpsertNetworkPlayer"):
				return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
			case strings.Contains(sql, "EndPlayerSessionByPlayer"):
				return newFakeRowError(pgx.ErrNoRows)
			case strings.Contains(sql, "CreatePlayerSessionWithID"):
				return newFakeRowError(errors.New("db unavailable"))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	store := cache.NewMemoryPlayerStore()
	service := newTestPlayerService(fakeDB, store, nil)

	_, err := service.Login(context.Background(), LoginParams{
		NetworkID:          networkID,
		PlayerID:           playerID,
		Name:               "PlayerOne",
		DisplayName:        "PlayerOne",
		ConnectedProxyName: "proxy-1",
		ClientLanguage:     "en_US",
		ClientVersion:      765,
		OnlineMode:         true,
	})
	if err == nil {
		t.Fatal("Login() error = nil, want failure")
	}

	if store.IsPlayerOnline(context.Background(), networkID, playerID) {
		t.Fatal("player remained online in cache after session creation failure")
	}
}

func TestReconcileOnlinePlayerCreatesPresenceAndSessionWhenMissing(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	sessionID := uuid.NewString()
	loginTime := time.Unix(123, 0).UTC()
	now := time.Now().UTC().Truncate(time.Second)

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetActiveSessionForPlayer"):
				return newFakeRowError(pgx.ErrNoRows)
			case strings.Contains(sql, "UpsertGlobalPlayer"):
				return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
			case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
				return newFakeRowError(pgx.ErrNoRows)
			case strings.Contains(sql, "CreatePlayerProfile"):
				return newFakeRow(playerProfileCreateRow(args[0].(pgtype.UUID), now))
			case strings.Contains(sql, "UpsertNetworkPlayer"):
				return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
			case strings.Contains(sql, "CreatePlayerSessionWithID"):
				return newFakeRow(activeSessionRowWithLogin(uuid.MustParse(sessionID), loginTime))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	store := cache.NewMemoryPlayerStore()
	service := newTestPlayerService(fakeDB, store, nil)

	result, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
		PlayerID:            playerID,
		Name:                "PlayerOne",
		DisplayName:         "PlayerOne",
		ConnectedProxyName:  "proxy-1",
		ConnectedServerName: "lobby-1",
		LoginTimestamp:      loginTime,
		ClientLanguage:      "en_US",
		ClientVersion:       765,
		OnlineMode:          true,
		SessionID:           sessionID,
	})
	if err != nil {
		t.Fatalf("ReconcileOnlinePlayer() error = %v", err)
	}
	if !result.PublishLogin {
		t.Fatal("ReconcileOnlinePlayer() PublishLogin = false, want true")
	}

	playerData, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() error = %v", err)
	}
	if playerData.SessionID != sessionID {
		t.Fatalf("playerData.SessionID = %q, want %q", playerData.SessionID, sessionID)
	}
	if playerData.ConnectedServerName != "lobby-1" {
		t.Fatalf("playerData.ConnectedServerName = %q, want lobby-1", playerData.ConnectedServerName)
	}
}

func TestReconcileOnlinePlayerRejectsInvalidSessionIDBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	invalidSessionID := "x"
	// Fail on every row query except the active-session lookup: without the
	// early check, the full login would upsert the global player before
	// createActiveSession rejects the ID.
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			if strings.Contains(sql, "GetActiveSessionForPlayer") {
				return newFakeRowError(pgx.ErrNoRows)
			}
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
	}
	store := cache.NewMemoryPlayerStore()
	service := newTestPlayerService(fakeDB, store, nil)

	result, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
		PlayerID:  playerID,
		Name:      "PlayerOne",
		SessionID: invalidSessionID,
	})
	if result != nil {
		t.Fatalf("ReconcileOnlinePlayer() result = %+v, want nil", result)
	}
	if !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("ReconcileOnlinePlayer() error = %v, want ErrInvalidSessionID", err)
	}
	if store.IsPlayerOnline(context.Background(), networkID, playerID) {
		t.Fatal("ReconcileOnlinePlayer() created cache presence for an invalid session ID")
	}
}

func TestReconcileOnlinePlayerProfileFailureDoesNotCreatePresence(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	profileFailure := errors.New("profile lookup unavailable")
	now := time.Now().UTC().Truncate(time.Second)
	calls := make([]string, 0, 3)
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetActiveSessionForPlayer"):
				calls = append(calls, "get session")
				return newFakeRowError(pgx.ErrNoRows)
			case strings.Contains(sql, "UpsertGlobalPlayer"):
				calls = append(calls, "upsert global")
				return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
			case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
				calls = append(calls, "get profile")
				return newFakeRowError(profileFailure)
			case strings.Contains(sql, "CreatePlayerProfile"),
				strings.Contains(sql, "UpsertNetworkPlayer"),
				strings.Contains(sql, "CreatePlayerSessionWithID"):
				t.Fatalf("unexpected state change query after profile failure: %s", sql)
				return nil
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}
	store := cache.NewMemoryPlayerStore()
	service := newTestPlayerService(fakeDB, store, nil)

	result, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
		PlayerID:    playerID,
		Name:        "PlayerOne",
		DisplayName: "Player One",
	})
	if result != nil {
		t.Fatalf("ReconcileOnlinePlayer() result = %+v, want nil", result)
	}
	if !errors.Is(err, profileFailure) || err.Error() != "get latest player profile: profile lookup unavailable" {
		t.Fatalf("ReconcileOnlinePlayer() error = %v", err)
	}
	if store.IsPlayerOnline(context.Background(), networkID, playerID) {
		t.Fatal("ReconcileOnlinePlayer() created cache presence after profile failure")
	}
	if !reflect.DeepEqual(calls, []string{"get session", "upsert global", "get profile"}) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestOnlinePlayerReadsBackfillLegacyCacheEntriesFromDB(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	legacyPlayerID := uuid.NewString()
	modernPlayerID := uuid.NewString()
	firstSeen := time.Date(2025, 11, 1, 8, 0, 0, 0, time.UTC)
	lastSeen := time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC)
	modernSeen := time.Date(2026, 2, 2, 2, 2, 2, 0, time.UTC)

	store := cache.NewMemoryPlayerStore()
	// Entry written by a pre-projection controller version: no projection fields.
	if err := store.SetOnlinePlayer(context.Background(), networkID, legacyPlayerID, cache.OnlinePlayerData{
		PlayerID:            legacyPlayerID,
		Name:                "LegacyPlayer",
		ConnectedServerName: "lobby-1",
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}
	if err := store.SetOnlinePlayer(context.Background(), networkID, modernPlayerID, cache.OnlinePlayerData{
		PlayerID:            modernPlayerID,
		Name:                "ModernPlayer",
		FirstSeen:           modernSeen,
		LastSeen:            modernSeen,
		OnlineTimeSeconds:   450,
		Properties:          map[string]string{"rank": "vip"},
		ConnectedServerName: "lobby-1",
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}

	var legacyPlayerUUID pgtype.UUID
	if err := legacyPlayerUUID.Scan(legacyPlayerID); err != nil {
		t.Fatalf("Scan() error = %v", err)
	}

	var dbQueries int
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			t.Fatalf("unexpected row query: %s", sql)
			return nil
		},
		queryFunc: func(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
			if !strings.Contains(sql, "ANY") {
				t.Fatalf("unexpected query: %s", sql)
			}
			dbQueries++
			requestedPlayerUUIDs := args[1].([]pgtype.UUID)
			if len(requestedPlayerUUIDs) != 1 || requestedPlayerUUIDs[0] != legacyPlayerUUID {
				t.Fatalf("requested player UUIDs = %v, want only the legacy player", requestedPlayerUUIDs)
			}
			row := append(
				networkPlayerRowWithProperties(args[0].(pgtype.UUID), legacyPlayerUUID, firstSeen, lastSeen, 1200, []byte(`{"rank":"admin"}`)),
				"LegacyPlayer",
			)
			return newFakeRows(row), nil
		},
	}

	service := newTestPlayerService(fakeDB, store, nil)

	fetches := map[string]func() ([]WithOnlineStatus, error){
		"GetOnlinePlayers": func() ([]WithOnlineStatus, error) {
			return service.GetOnlinePlayers(context.Background(), networkID)
		},
		"GetOnlinePlayersOnServer": func() ([]WithOnlineStatus, error) {
			return service.GetOnlinePlayersOnServer(context.Background(), networkID, "lobby-1")
		},
	}
	for name, fetch := range fetches {
		players, err := fetch()
		if err != nil {
			t.Fatalf("%s() error = %v", name, err)
		}
		if len(players) != 2 {
			t.Fatalf("%s() length = %d, want 2", name, len(players))
		}
		byID := make(map[string]WithOnlineStatus, len(players))
		for _, p := range players {
			byID[p.PlayerID] = p
		}

		legacy := byID[legacyPlayerID]
		if !legacy.FirstSeen.Equal(firstSeen) || !legacy.LastSeen.Equal(lastSeen) {
			t.Fatalf("%s() legacy timestamps = %v/%v, want %v/%v", name, legacy.FirstSeen, legacy.LastSeen, firstSeen, lastSeen)
		}
		if legacy.OnlineTimeSeconds != 1200 {
			t.Fatalf("%s() legacy OnlineTimeSeconds = %d, want 1200", name, legacy.OnlineTimeSeconds)
		}
		if legacy.Properties["rank"] != "admin" {
			t.Fatalf("%s() legacy Properties = %+v, want rank=admin", name, legacy.Properties)
		}

		modern := byID[modernPlayerID]
		if !modern.FirstSeen.Equal(modernSeen) || modern.OnlineTimeSeconds != 450 || modern.Properties["rank"] != "vip" {
			t.Fatalf("%s() modern player changed = %+v", name, modern)
		}
	}

	// The fetched projection must be written back to the cache in the
	// background so legacy entries stop requiring DB reads.
	deadline := time.Now().Add(2 * time.Second)
	for {
		cached, err := store.GetOnlinePlayer(context.Background(), networkID, legacyPlayerID)
		if err != nil {
			t.Fatalf("GetOnlinePlayer() error = %v", err)
		}
		if !cached.FirstSeen.IsZero() {
			if !cached.FirstSeen.Equal(firstSeen) || !cached.LastSeen.Equal(lastSeen) {
				t.Fatalf("healed timestamps = %v/%v, want %v/%v", cached.FirstSeen, cached.LastSeen, firstSeen, lastSeen)
			}
			if cached.OnlineTimeSeconds != 1200 || cached.Properties["rank"] != "admin" {
				t.Fatalf("healed entry = %+v, want backfilled projection", cached)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("legacy cache entry was not healed in the background")
		}
		time.Sleep(10 * time.Millisecond)
	}

	queriesBeforeHealedReads := dbQueries
	for name, fetch := range fetches {
		if _, err := fetch(); err != nil {
			t.Fatalf("%s() after heal error = %v", name, err)
		}
	}
	if dbQueries != queriesBeforeHealedReads {
		t.Fatalf("DB queries after heal = %d, want %d (healed entries must be served from cache)", dbQueries, queriesBeforeHealedReads)
	}
}

func TestReconcileOnlinePlayerHealsLegacyPresenceFromDB(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	sessionID := uuid.New()
	firstSeen := time.Date(2025, 11, 1, 8, 0, 0, 0, time.UTC)
	lastSeen := time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC)

	store := cache.NewMemoryPlayerStore()
	// Entry written by a pre-projection controller version: no projection fields.
	if err := store.SetOnlinePlayer(context.Background(), networkID, playerID, cache.OnlinePlayerData{
		PlayerID:            playerID,
		Name:                "PlayerOne",
		ConnectedProxyName:  "proxy-1",
		ConnectedServerName: "lobby-1",
		SessionID:           sessionID.String(),
		LoginTimestamp:      time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetActiveSessionForPlayer"):
				return newFakeRow(activeSessionRow(sessionID))
			case strings.Contains(sql, "GetPlayerWithProfile"):
				return newFakeRow(playerWithProfileRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), firstSeen, lastSeen, 900, pgtype.Text{String: "PlayerOne", Valid: true}))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	service := newTestPlayerService(fakeDB, store, nil)

	result, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
		PlayerID:            playerID,
		Name:                "PlayerOne",
		ConnectedProxyName:  "proxy-1",
		ConnectedServerName: "lobby-1",
	})
	if err != nil {
		t.Fatalf("ReconcileOnlinePlayer() error = %v", err)
	}
	if result.PublishLogin {
		t.Fatal("PublishLogin = true, want false")
	}

	cached, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() error = %v", err)
	}
	if !cached.FirstSeen.Equal(firstSeen) || !cached.LastSeen.Equal(lastSeen) {
		t.Fatalf("cached timestamps = %v/%v, want %v/%v", cached.FirstSeen, cached.LastSeen, firstSeen, lastSeen)
	}
	if cached.OnlineTimeSeconds != 900 {
		t.Fatalf("cached.OnlineTimeSeconds = %d, want 900", cached.OnlineTimeSeconds)
	}
	if cached.Properties == nil {
		t.Fatal("cached.Properties = nil, want non-nil")
	}
}

func TestUpdatePlayerPropertiesRefreshesOnlineCache(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	firstSeen := time.Date(2026, 5, 31, 11, 50, 56, 0, time.UTC)
	lastSeen := time.Date(2026, 6, 19, 10, 10, 4, 0, time.UTC)

	store := cache.NewMemoryPlayerStore()
	if err := store.SetOnlinePlayer(context.Background(), networkID, playerID, cache.OnlinePlayerData{
		PlayerID:   playerID,
		Name:       "PlayerOne",
		Properties: map[string]string{"rank": "member"},
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			if strings.Contains(sql, "UpdateNetworkPlayerProperties") {
				return newFakeRow(propertyWriteRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), firstSeen, lastSeen, 5107, []byte(`{"rank":"admin","team":"blue"}`), []byte(`{"rank":"member"}`)))
			}
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
	}

	service := newTestPlayerService(fakeDB, store, nil)
	properties := map[string]string{"rank": "admin", "team": "blue"}
	if err := service.UpdatePlayerProperties(context.Background(), networkID, playerID, properties); err != nil {
		t.Fatalf("UpdatePlayerProperties() error = %v", err)
	}

	got, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() error = %v", err)
	}
	if got.Properties["rank"] != "admin" || got.Properties["team"] != "blue" {
		t.Fatalf("cached properties = %+v, want updated properties", got.Properties)
	}
	if !got.FirstSeen.Equal(firstSeen) || !got.LastSeen.Equal(lastSeen) {
		t.Fatalf("cached timestamps = %v/%v, want %v/%v", got.FirstSeen, got.LastSeen, firstSeen, lastSeen)
	}
	if got.OnlineTimeSeconds != 5107 {
		t.Fatalf("cached online time = %d, want 5107", got.OnlineTimeSeconds)
	}
}

func TestUpdatePlayerPropertiesSucceedsWhenCacheRefreshFails(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Second)

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			if strings.Contains(sql, "UpdateNetworkPlayerProperties") {
				return newFakeRow(propertyWriteRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now, now, 0, []byte(`{"rank":"admin"}`), []byte(`{}`)))
			}
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
	}

	store := failingProjectionStore{PlayerStore: cache.NewMemoryPlayerStore()}
	service := newTestPlayerService(fakeDB, store, nil)
	if err := service.UpdatePlayerProperties(context.Background(), networkID, playerID, map[string]string{"rank": "admin"}); err != nil {
		t.Fatalf("UpdatePlayerProperties() error = %v, want nil after committed DB update", err)
	}
}

func TestPatchAndDeletePlayerPropertiesRefreshOnlineCacheFromReturnedRow(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	firstSeen := time.Date(2026, 5, 31, 11, 50, 56, 0, time.UTC)
	patchedLastSeen := time.Date(2026, 6, 19, 10, 10, 4, 0, time.UTC)
	deletedLastSeen := time.Date(2026, 6, 19, 10, 20, 4, 0, time.UTC)

	store := cache.NewMemoryPlayerStore()
	if err := store.SetOnlinePlayer(context.Background(), networkID, playerID, cache.OnlinePlayerData{
		PlayerID:   playerID,
		Name:       "PlayerOne",
		Properties: map[string]string{"rank": "member", "team": "red"},
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetNetworkPlayerProperties"):
				return newFakeRow([]interface{}{[]byte(`{"rank":"member","team":"red"}`)})
			case strings.Contains(sql, "PatchNetworkPlayerProperties"):
				return newFakeRow(propertyWriteRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), firstSeen, patchedLastSeen, 5107, []byte(`{"rank":"admin","team":"red"}`), []byte(`{"rank":"member","team":"red"}`)))
			case strings.Contains(sql, "DeleteNetworkPlayerProperties"):
				return newFakeRow(propertyWriteRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), firstSeen, deletedLastSeen, 5108, []byte(`{"rank":"admin"}`), []byte(`{"rank":"admin","team":"red"}`)))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	service := newTestPlayerService(fakeDB, store, nil)
	if err := service.PatchPlayerProperties(context.Background(), networkID, playerID, map[string]string{"rank": "admin"}); err != nil {
		t.Fatalf("PatchPlayerProperties() error = %v", err)
	}
	got, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() after patch error = %v", err)
	}
	if got.Properties["rank"] != "admin" || got.Properties["team"] != "red" {
		t.Fatalf("cached properties after patch = %+v, want patched properties", got.Properties)
	}
	if !got.FirstSeen.Equal(firstSeen) || !got.LastSeen.Equal(patchedLastSeen) {
		t.Fatalf("cached timestamps after patch = %v/%v, want %v/%v", got.FirstSeen, got.LastSeen, firstSeen, patchedLastSeen)
	}
	if got.OnlineTimeSeconds != 5107 {
		t.Fatalf("cached online time after patch = %d, want 5107", got.OnlineTimeSeconds)
	}

	if err := service.DeletePlayerProperties(context.Background(), networkID, playerID, []string{"team"}); err != nil {
		t.Fatalf("DeletePlayerProperties() error = %v", err)
	}
	got, err = store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() after delete error = %v", err)
	}
	if got.Properties["rank"] != "admin" {
		t.Fatalf("cached rank after delete = %q, want admin", got.Properties["rank"])
	}
	if _, exists := got.Properties["team"]; exists {
		t.Fatalf("cached properties after delete = %+v, want team removed", got.Properties)
	}
	if !got.FirstSeen.Equal(firstSeen) || !got.LastSeen.Equal(deletedLastSeen) {
		t.Fatalf("cached timestamps after delete = %v/%v, want %v/%v", got.FirstSeen, got.LastSeen, firstSeen, deletedLastSeen)
	}
	if got.OnlineTimeSeconds != 5108 {
		t.Fatalf("cached online time after delete = %d, want 5108", got.OnlineTimeSeconds)
	}
}

func TestPatchPlayerUpdatesOnlineTimeAndSeenTimestamps(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	resetSeen := time.Date(2026, 4, 3, 10, 11, 12, 0, time.UTC)
	newOnlineTime := int64(7200)
	profileName := pgtype.Text{String: "PlayerOne", Valid: true}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "PatchNetworkPlayer"):
				if got := args[2].(bool); !got {
					t.Fatal("update online time arg = false, want true")
				}
				if got := args[3].(int64); got != newOnlineTime {
					t.Fatalf("online time arg = %d, want %d", got, newOnlineTime)
				}
				if got := args[4].(bool); !got {
					t.Fatal("reset first seen arg = false, want true")
				}
				if got := args[5].(bool); !got {
					t.Fatal("reset last seen arg = false, want true")
				}
				return newFakeRow(networkPlayerRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), resetSeen, resetSeen, newOnlineTime))
			case strings.Contains(sql, "GetPlayerWithProfile"):
				return newFakeRow(playerWithProfileRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), resetSeen, resetSeen, newOnlineTime, profileName))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	store := cache.NewMemoryPlayerStore()
	if err := store.SetOnlinePlayer(context.Background(), networkID, playerID, cache.OnlinePlayerData{
		PlayerID:          playerID,
		Name:              "PlayerOne",
		FirstSeen:         resetSeen.Add(-time.Hour),
		LastSeen:          resetSeen.Add(-time.Hour),
		OnlineTimeSeconds: 1,
	}); err != nil {
		t.Fatalf("SetOnlinePlayer() error = %v", err)
	}
	service := newTestPlayerService(fakeDB, store, nil)

	result, err := service.PatchPlayer(context.Background(), networkID, playerID, PatchPlayerParams{
		OnlineTimeSeconds: &newOnlineTime,
		ResetFirstSeen:    true,
		ResetLastSeen:     true,
	})
	if err != nil {
		t.Fatalf("PatchPlayer() error = %v", err)
	}
	if result.OnlineTimeSeconds != newOnlineTime {
		t.Fatalf("result.OnlineTimeSeconds = %d, want %d", result.OnlineTimeSeconds, newOnlineTime)
	}
	if !result.FirstSeen.Equal(resetSeen) {
		t.Fatalf("result.FirstSeen = %v, want %v", result.FirstSeen, resetSeen)
	}
	if !result.LastSeen.Equal(resetSeen) {
		t.Fatalf("result.LastSeen = %v, want %v", result.LastSeen, resetSeen)
	}
	cached, err := store.GetOnlinePlayer(context.Background(), networkID, playerID)
	if err != nil {
		t.Fatalf("GetOnlinePlayer() error = %v", err)
	}
	if cached.OnlineTimeSeconds != newOnlineTime {
		t.Fatalf("cached.OnlineTimeSeconds = %d, want %d", cached.OnlineTimeSeconds, newOnlineTime)
	}
	if !cached.FirstSeen.Equal(resetSeen) || !cached.LastSeen.Equal(resetSeen) {
		t.Fatalf("cached timestamps = %v/%v, want %v/%v", cached.FirstSeen, cached.LastSeen, resetSeen, resetSeen)
	}
}

func TestPatchPlayerLeavesOnlineTimeUntouchedWhenOmitted(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	resetSeen := time.Date(2026, 4, 3, 10, 11, 12, 0, time.UTC)
	currentOnlineTime := int64(3600)
	profileName := pgtype.Text{String: "PlayerOne", Valid: true}

	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "GetNetworkPlayer"):
				t.Fatalf("unexpected query: %s", sql)
				return nil
			case strings.Contains(sql, "PatchNetworkPlayer"):
				if got := args[2].(bool); got {
					t.Fatal("update online time arg = true, want false")
				}
				if got := args[4].(bool); !got {
					t.Fatal("reset first seen arg = false, want true")
				}
				if got := args[5].(bool); !got {
					t.Fatal("reset last seen arg = false, want true")
				}
				return newFakeRow(networkPlayerRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), resetSeen, resetSeen, currentOnlineTime))
			case strings.Contains(sql, "GetPlayerWithProfile"):
				return newFakeRow(playerWithProfileRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), resetSeen, resetSeen, currentOnlineTime, profileName))
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
	}

	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	result, err := service.PatchPlayer(context.Background(), networkID, playerID, PatchPlayerParams{
		ResetFirstSeen: true,
		ResetLastSeen:  true,
	})
	if err != nil {
		t.Fatalf("PatchPlayer() error = %v", err)
	}
	if result.OnlineTimeSeconds != currentOnlineTime {
		t.Fatalf("result.OnlineTimeSeconds = %d, want %d", result.OnlineTimeSeconds, currentOnlineTime)
	}
}

func TestPatchPlayerRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	service := newTestPlayerService(&fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			t.Fatalf("unexpected query: %s", sql)
			return nil
		},
	}, cache.NewMemoryPlayerStore(), nil)

	t.Run("requires at least one change", func(t *testing.T) {
		_, err := service.PatchPlayer(context.Background(), uuid.NewString(), uuid.NewString(), PatchPlayerParams{})
		if !errors.Is(err, ErrPlayerPatchNoChanges) {
			t.Fatalf("PatchPlayer() error = %v, want missing change error", err)
		}
	})

	t.Run("rejects negative online time", func(t *testing.T) {
		onlineTime := int64(-1)
		_, err := service.PatchPlayer(context.Background(), uuid.NewString(), uuid.NewString(), PatchPlayerParams{
			OnlineTimeSeconds: &onlineTime,
		})
		if !errors.Is(err, ErrPlayerOnlineTimeBounds) {
			t.Fatalf("PatchPlayer() error = %v, want validation error", err)
		}
	})
}

func TestPatchPlayerOnlyMapsNoRowsToNotFound(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()

	t.Run("no rows", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "PatchNetworkPlayer") {
					return newFakeRowError(pgx.ErrNoRows)
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		reset := int64(1)
		_, err := service.PatchPlayer(context.Background(), networkID, playerID, PatchPlayerParams{
			OnlineTimeSeconds: &reset,
		})
		if !errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("PatchPlayer() error = %v, want ErrPlayerNotFound", err)
		}
	})

	t.Run("database error", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "PatchNetworkPlayer") {
					return newFakeRowError(errors.New("db unavailable"))
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		reset := int64(1)
		_, err := service.PatchPlayer(context.Background(), networkID, playerID, PatchPlayerParams{
			OnlineTimeSeconds: &reset,
		})
		if err == nil {
			t.Fatal("PatchPlayer() error = nil, want failure")
		}
		if errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("PatchPlayer() error = %v, should not map to ErrPlayerNotFound", err)
		}
	})
}

func TestPlayerLookupMethodsDoNotMapDatabaseErrorsToNotFound(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	playerID := uuid.NewString()
	dbErr := errors.New("db unavailable")

	t.Run("get player", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "GetPlayerWithProfile") {
					return newFakeRowError(dbErr)
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		_, err := service.GetPlayer(context.Background(), networkID, playerID)
		if err == nil {
			t.Fatal("GetPlayer() error = nil, want failure")
		}
		if errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("GetPlayer() error = %v, should not map database errors to ErrPlayerNotFound", err)
		}
	})

	t.Run("latest profile", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "GetLatestNetworkPlayerProfile") {
					return newFakeRowError(dbErr)
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		_, err := service.GetLatestPlayerProfile(context.Background(), networkID, playerID)
		if err == nil {
			t.Fatal("GetLatestPlayerProfile() error = nil, want failure")
		}
		if errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("GetLatestPlayerProfile() error = %v, should not map database errors to ErrPlayerNotFound", err)
		}
	})

	t.Run("properties", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "GetNetworkPlayerProperties") {
					return newFakeRowError(dbErr)
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		_, err := service.GetPlayerProperties(context.Background(), networkID, playerID)
		if err == nil {
			t.Fatal("GetPlayerProperties() error = nil, want failure")
		}
		if errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("GetPlayerProperties() error = %v, should not map database errors to ErrPlayerNotFound", err)
		}
	})

	t.Run("online projection", func(t *testing.T) {
		service := newTestPlayerService(&fakeDBTX{
			queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
				if strings.Contains(sql, "GetPlayerWithProfile") {
					return newFakeRowError(dbErr)
				}
				t.Fatalf("unexpected query: %s", sql)
				return nil
			},
		}, cache.NewMemoryPlayerStore(), nil)

		err := service.loadOnlineProjection(context.Background(), networkID, &cache.OnlinePlayerData{PlayerID: playerID})
		if err == nil {
			t.Fatal("loadOnlineProjection() error = nil, want failure")
		}
		if errors.Is(err, ErrPlayerNotFound) {
			t.Fatalf("loadOnlineProjection() error = %v, should not map database errors to ErrPlayerNotFound", err)
		}
	})
}

func TestClassifyProfileUpdate(t *testing.T) {
	t.Parallel()

	lookupFailure := errors.New("profile lookup unavailable")
	tests := []struct {
		name              string
		latestProfile     db.PlayerProfile
		lookupErr         error
		playerName        string
		texture           string
		wantNameChanged   bool
		wantCreateProfile bool
		wantError         error
	}{
		{
			name:              "missing profile",
			lookupErr:         fmt.Errorf("lookup: %w", pgx.ErrNoRows),
			playerName:        "PlayerOne",
			wantCreateProfile: true,
		},
		{
			name:       "lookup failure",
			lookupErr:  lookupFailure,
			playerName: "PlayerOne",
			wantError:  lookupFailure,
		},
		{
			name:          "unchanged profile",
			latestProfile: db.PlayerProfile{Name: "PlayerOne", Texture: pgtype.Text{String: "skin", Valid: true}},
			playerName:    "PlayerOne",
			texture:       "skin",
		},
		{
			name:              "name changed",
			latestProfile:     db.PlayerProfile{Name: "OldName", Texture: pgtype.Text{String: "skin", Valid: true}},
			playerName:        "PlayerOne",
			texture:           "skin",
			wantNameChanged:   true,
			wantCreateProfile: true,
		},
		{
			name:              "texture changed",
			latestProfile:     db.PlayerProfile{Name: "PlayerOne", Texture: pgtype.Text{String: "old-skin", Valid: true}},
			playerName:        "PlayerOne",
			texture:           "new-skin",
			wantCreateProfile: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			nameChanged, createProfile, err := classifyProfileUpdate(tt.latestProfile, tt.lookupErr, tt.playerName, tt.texture)
			if tt.wantError != nil {
				if !errors.Is(err, tt.wantError) {
					t.Fatalf("classifyProfileUpdate() error = %v, want wrapping %v", err, tt.wantError)
				}
				if err.Error() != "get latest player profile: "+tt.wantError.Error() {
					t.Fatalf("classifyProfileUpdate() error = %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("classifyProfileUpdate() error = %v", err)
			}
			if nameChanged != tt.wantNameChanged || createProfile != tt.wantCreateProfile {
				t.Fatalf(
					"classifyProfileUpdate() = (%v, %v), want (%v, %v)",
					nameChanged,
					createProfile,
					tt.wantNameChanged,
					tt.wantCreateProfile,
				)
			}
		})
	}
}

func TestPrepareLoginProfileErrorsStopBeforeNetworkStateChange(t *testing.T) {
	t.Parallel()

	lookupFailure := errors.New("profile lookup unavailable")
	createFailure := errors.New("profile create unavailable")
	tests := []struct {
		name       string
		profileRow pgx.Row
		playerName string
		wantError  error
		wantCalls  []string
	}{
		{
			name:       "lookup failure",
			profileRow: newFakeRowError(lookupFailure),
			playerName: "PlayerOne",
			wantError:  lookupFailure,
			wantCalls:  []string{"upsert global", "get profile"},
		},
		{
			name:       "missing profile create failure",
			profileRow: newFakeRowError(pgx.ErrNoRows),
			playerName: "PlayerOne",
			wantError:  createFailure,
			wantCalls:  []string{"upsert global", "get profile", "create profile"},
		},
		{
			name:       "changed profile create failure",
			profileRow: newFakeRow(playerProfileCreateRow(pgtype.UUID{Bytes: uuid.New(), Valid: true}, time.Now().UTC())),
			playerName: "DifferentName",
			wantError:  createFailure,
			wantCalls:  []string{"upsert global", "get profile", "create profile"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			now := time.Now().UTC().Truncate(time.Second)
			calls := make([]string, 0, 3)
			fakeDB := &fakeDBTX{
				queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
					switch {
					case strings.Contains(sql, "UpsertGlobalPlayer"):
						calls = append(calls, "upsert global")
						return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
					case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
						calls = append(calls, "get profile")
						return tt.profileRow
					case strings.Contains(sql, "CreatePlayerProfile"):
						calls = append(calls, "create profile")
						return newFakeRowError(createFailure)
					case strings.Contains(sql, "UpsertNetworkPlayer"):
						t.Fatal("network player state changed after profile failure")
						return nil
					default:
						t.Fatalf("unexpected query: %s", sql)
						return nil
					}
				},
			}

			_, err := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil).prepareLogin(
				context.Background(),
				uuid.NewString(),
				uuid.NewString(),
				tt.playerName,
				nil,
				0,
			)
			if !errors.Is(err, tt.wantError) {
				t.Fatalf("prepareLogin() error = %v, want wrapping %v", err, tt.wantError)
			}
			wantPrefix := "get latest player profile: "
			if errors.Is(tt.wantError, createFailure) {
				wantPrefix = "create player profile: "
			}
			if err.Error() != wantPrefix+tt.wantError.Error() {
				t.Fatalf("prepareLogin() error = %q, want %q", err, wantPrefix+tt.wantError.Error())
			}
			if !reflect.DeepEqual(calls, tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, tt.wantCalls)
			}
		})
	}
}

func TestPrepareLoginTracksProfileChangeOnlyForExistingProfiles(t *testing.T) {
	t.Parallel()

	const latestName = "PlayerOne"
	changedTexture := "changed-skin"

	tests := []struct {
		name              string
		latestProfile     bool
		playerName        string
		reportedTexture   *string
		wantProfileChange bool
	}{
		{
			name:       "missing profile",
			playerName: latestName,
		},
		{
			name:          "unchanged profile",
			latestProfile: true,
			playerName:    latestName,
		},
		{
			name:              "name changed",
			latestProfile:     true,
			playerName:        "DifferentName",
			wantProfileChange: true,
		},
		{
			name:              "skin changed",
			latestProfile:     true,
			playerName:        latestName,
			reportedTexture:   &changedTexture,
			wantProfileChange: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			now := time.Now().UTC().Truncate(time.Second)
			latestProfileID := uuid.New()
			createdProfileID := uuid.New()
			fakeDB := &fakeDBTX{
				queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
					switch {
					case strings.Contains(sql, "UpsertGlobalPlayer"):
						return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
					case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
						if !tt.latestProfile {
							return newFakeRowError(pgx.ErrNoRows)
						}
						playerID := args[0].(pgtype.UUID)
						return newFakeRow(playerProfileRow(latestProfileID, playerID, latestName, now))
					case strings.Contains(sql, "CreatePlayerProfile"):
						// CreatePlayerProfile's arguments: player ID, network ID, name, texture.
						playerID := args[0].(pgtype.UUID)
						createdName := args[2].(string)
						return newFakeRow(playerProfileRow(createdProfileID, playerID, createdName, now))
					case strings.Contains(sql, "UpsertNetworkPlayer"):
						return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
					default:
						t.Fatalf("unexpected query: %s", sql)
						return nil
					}
				},
			}

			prepared, err := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil).prepareLogin(
				context.Background(),
				uuid.NewString(),
				uuid.NewString(),
				tt.playerName,
				tt.reportedTexture,
				0,
			)
			if err != nil {
				t.Fatalf("prepareLogin() error = %v", err)
			}
			change := prepared.profileChange
			if !tt.wantProfileChange {
				if change != nil {
					t.Fatalf("profile change = %+v, want none", change)
				}
				return
			}
			if change == nil {
				t.Fatal("profile change = nil, want previous and current profile")
			}
			if change.previous.ID.Bytes != latestProfileID || change.previous.Name != latestName {
				t.Fatalf("previous profile = %+v, want latest profile", change.previous)
			}
			if change.current.ID.Bytes != createdProfileID || change.current.Name != tt.playerName {
				t.Fatalf("current profile = %+v, want created profile", change.current)
			}
		})
	}
}

func TestNormalizeSessionLoginTimeRejectsZeroAndEpoch(t *testing.T) {
	t.Parallel()

	for _, loginTime := range []time.Time{
		time.Time{},
		time.Unix(0, 0).UTC(),
		time.Unix(0, -int64(time.Millisecond)).UTC(),
	} {
		normalized := normalizeSessionLoginTime(loginTime)
		if normalized.UnixMilli() <= 0 {
			t.Fatalf("normalizeSessionLoginTime(%v) = %v, want current timestamp", loginTime, normalized)
		}
	}
}

func TestNormalizeSessionLoginTimePreservesValidTimestamp(t *testing.T) {
	t.Parallel()

	loginTime := time.Date(2026, 5, 7, 10, 12, 13, 0, time.FixedZone("test", 2*60*60))
	normalized := normalizeSessionLoginTime(loginTime)
	want := loginTime.UTC()
	if !normalized.Equal(want) {
		t.Fatalf("normalizeSessionLoginTime() = %v, want %v", normalized, want)
	}
	if normalized.Location() != time.UTC {
		t.Fatalf("normalizeSessionLoginTime() location = %v, want UTC", normalized.Location())
	}
}

type fakeDBTX struct {
	queryRowFunc func(ctx context.Context, sql string, args ...interface{}) pgx.Row
	queryFunc    func(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
	execFunc     func(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error)
}

type failingProjectionStore struct {
	cache.PlayerStore
}

func (f failingProjectionStore) UpdateOnlinePlayerProjection(context.Context, string, string, cache.OnlinePlayerProjection) error {
	return errors.New("cache unavailable")
}

func (f failingProjectionStore) UpdateOnlinePlayerProperties(context.Context, string, string, map[string]string) error {
	return errors.New("cache unavailable")
}

func (f *fakeDBTX) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	if f.execFunc == nil {
		return pgconn.CommandTag{}, nil
	}
	return f.execFunc(ctx, sql, args...)
}

func (f *fakeDBTX) Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	if f.queryFunc == nil {
		return nil, errors.New("not implemented")
	}
	return f.queryFunc(ctx, sql, args...)
}

func (f *fakeDBTX) QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row {
	return f.queryRowFunc(ctx, sql, args...)
}

type fakeRow struct {
	values []interface{}
	err    error
}

func newFakeRow(values []interface{}) *fakeRow {
	return &fakeRow{values: values}
}

func newFakeRowError(err error) *fakeRow {
	return &fakeRow{err: err}
}

func (r *fakeRow) Scan(dest ...interface{}) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("scan destination count mismatch")
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *pgtype.UUID:
			*d = r.values[i].(pgtype.UUID)
		case *pgtype.Text:
			*d = r.values[i].(pgtype.Text)
		case *pgtype.Int4:
			*d = r.values[i].(pgtype.Int4)
		case *pgtype.Timestamptz:
			*d = r.values[i].(pgtype.Timestamptz)
		case *bool:
			*d = r.values[i].(bool)
		case *int64:
			*d = r.values[i].(int64)
		case *[]byte:
			*d = r.values[i].([]byte)
		case *string:
			*d = r.values[i].(string)
		default:
			return errors.New("unsupported scan destination")
		}
	}
	return nil
}

type fakeRows struct {
	rows [][]interface{}
	idx  int
}

func newFakeRows(rows ...[]interface{}) *fakeRows {
	return &fakeRows{rows: rows}
}

func (r *fakeRows) Close()                                       {}
func (r *fakeRows) Err() error                                   { return nil }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]interface{}, error)               { return nil, errors.New("not implemented") }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...interface{}) error {
	return newFakeRow(r.rows[r.idx-1]).Scan(dest...)
}

func activeSessionRow(sessionID uuid.UUID) []interface{} {
	return activeSessionRowWithLogin(sessionID, time.Now().UTC().Truncate(time.Second))
}

func activeSessionRowWithLogin(sessionID uuid.UUID, loginTime time.Time) []interface{} {
	networkID := uuid.New()
	playerID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	return []interface{}{
		pgtype.UUID{Bytes: sessionID, Valid: true},
		pgtype.UUID{Bytes: networkID, Valid: true},
		pgtype.UUID{Bytes: playerID, Valid: true},
		pgtype.Text{String: "hash", Valid: true},
		pgtype.Int4{Int32: 765, Valid: true},
		true,
		pgtype.Timestamptz{Time: loginTime, Valid: true},
		pgtype.Timestamptz{},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
	}
}

func playerClientSettingsRow(sessionID uuid.UUID, skinParts []byte) []interface{} {
	now := time.Now().UTC().Truncate(time.Second)
	return []interface{}{
		pgtype.UUID{Bytes: uuid.New(), Valid: true},
		pgtype.UUID{Bytes: sessionID, Valid: true},
		"ENABLED",
		pgtype.Text{String: "en_US", Valid: true},
		"RIGHT",
		pgtype.Int4{Int32: 12, Valid: true},
		true,
		true,
		skinParts,
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
	}
}

func globalPlayerRow(playerID pgtype.UUID, now time.Time) []interface{} {
	return []interface{}{
		playerID,
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
	}
}

func playerProfileCreateRow(playerID pgtype.UUID, now time.Time) []interface{} {
	return playerProfileRow(uuid.New(), playerID, "PlayerOne", now)
}

// playerProfileRow is a player_profiles row without a texture, in the column
// order the profile queries scan.
func playerProfileRow(profileID uuid.UUID, playerID pgtype.UUID, name string, now time.Time) []interface{} {
	return []interface{}{
		pgtype.UUID{Bytes: profileID, Valid: true},
		playerID,
		name,
		pgtype.Text{},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.UUID{},
	}
}

func networkPlayerUpsertRow(networkID pgtype.UUID, playerID pgtype.UUID, now time.Time) []interface{} {
	return []interface{}{
		pgtype.UUID{Bytes: uuid.New(), Valid: true},
		networkID,
		playerID,
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		int64(0),
		[]byte(`{}`),
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Int4{},
		true,
	}
}

func networkPlayerRow(networkID pgtype.UUID, playerID pgtype.UUID, firstSeen, lastSeen time.Time, onlineTimeSeconds int64) []interface{} {
	return networkPlayerRowWithProperties(networkID, playerID, firstSeen, lastSeen, onlineTimeSeconds, []byte(`{}`))
}

func networkPlayerRowWithProperties(networkID pgtype.UUID, playerID pgtype.UUID, firstSeen, lastSeen time.Time, onlineTimeSeconds int64, properties []byte) []interface{} {
	now := time.Now().UTC().Truncate(time.Second)
	return []interface{}{
		pgtype.UUID{Bytes: uuid.New(), Valid: true},
		networkID,
		playerID,
		pgtype.Timestamptz{Time: firstSeen, Valid: true},
		pgtype.Timestamptz{Time: lastSeen, Valid: true},
		onlineTimeSeconds,
		properties,
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Int4{},
	}
}

// propertyWriteRow is the row a property write returns: the updated player and
// the properties that the write replaced.
func propertyWriteRow(networkID pgtype.UUID, playerID pgtype.UUID, firstSeen, lastSeen time.Time, onlineTimeSeconds int64, properties, oldProperties []byte) []interface{} {
	return append(networkPlayerRowWithProperties(networkID, playerID, firstSeen, lastSeen, onlineTimeSeconds, properties), oldProperties)
}

func playerWithProfileRow(networkID pgtype.UUID, playerID pgtype.UUID, firstSeen, lastSeen time.Time, onlineTimeSeconds int64, currentName pgtype.Text) []interface{} {
	now := time.Now().UTC().Truncate(time.Second)
	return []interface{}{
		pgtype.UUID{Bytes: uuid.New(), Valid: true},
		networkID,
		playerID,
		pgtype.Timestamptz{Time: firstSeen, Valid: true},
		pgtype.Timestamptz{Time: lastSeen, Valid: true},
		onlineTimeSeconds,
		[]byte(`{}`),
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Int4{},
		pgtype.Timestamptz{Time: now, Valid: true},
		currentName.String,
		pgtype.Text{},
	}
}

func networkPlayerListRow(networkID, playerID string, now time.Time, currentName string) []interface{} {
	var networkUUID pgtype.UUID
	_ = networkUUID.Scan(networkID)
	var playerUUID pgtype.UUID
	_ = playerUUID.Scan(playerID)
	return []interface{}{
		pgtype.UUID{Bytes: uuid.New(), Valid: true},
		networkUUID,
		playerUUID,
		pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		int64(42),
		[]byte(`{"rank":"admin"}`),
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Timestamptz{Time: now, Valid: true},
		pgtype.Int4{},
		currentName,
	}
}

func TestValidateClientSettingsAcceptsOnlyWhatTheTableStores(t *testing.T) {
	valid := cache.ClientSettings{ChatMode: "ENABLED", MainHand: "RIGHT", ViewDistance: 12, Locale: "en_US"}
	for _, tc := range []struct {
		name    string
		change  func(*cache.ClientSettings)
		wantErr bool
	}{
		{"valid", func(*cache.ClientSettings) {}, false},
		{"unknown view distance", func(s *cache.ClientSettings) { s.ViewDistance = 0 }, false},
		{"locale of 10 characters", func(s *cache.ClientSettings) { s.Locale = "abcdefghij" }, false},
		{"unknown chat mode", func(s *cache.ClientSettings) { s.ChatMode = "LOUD" }, true},
		{"unknown main hand", func(s *cache.ClientSettings) { s.MainHand = "BOTH" }, true},
		{"view distance above the maximum", func(s *cache.ClientSettings) { s.ViewDistance = 33 }, true},
		{"view distance below the minimum", func(s *cache.ClientSettings) { s.ViewDistance = 1 }, true},
		{"locale of 11 characters", func(s *cache.ClientSettings) { s.Locale = "abcdefghijk" }, true},
		{"locale with a NUL character", func(s *cache.ClientSettings) { s.Locale = "en\x00us" }, true},
		{"skin part with a NUL character", func(s *cache.ClientSettings) { s.SkinParts = []string{"CAPE", "HA\x00T"} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := valid
			tc.change(&settings)

			err := validateClientSettings(settings)

			if tc.wantErr && !errors.Is(err, ErrInvalidClientSettings) {
				t.Fatalf("validateClientSettings() = %v, want ErrInvalidClientSettings", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateClientSettings() = %v, want nil", err)
			}
		})
	}
}
