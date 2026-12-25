package player

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func encodedTexture(payload string) string {
	return base64.StdEncoding.EncodeToString([]byte(payload))
}

func TestClassifyProfileUpdateTextureContents(t *testing.T) {
	t.Parallel()

	original := encodedTexture(`{"timestamp":1,"profileId":"id","profileName":"PlayerOne","signatureRequired":true,"textures":{"SKIN":{"url":"https://textures.minecraft.net/texture/skin","metadata":{"model":"slim"}},"CAPE":{"url":"https://textures.minecraft.net/texture/cape"}}} `)
	tests := []struct {
		name    string
		texture string
		changed bool
	}{
		{
			name:    "timestamp and envelope metadata do not change appearance",
			texture: encodedTexture(`{"timestamp":2,"profileId":"other-id","profileName":"OtherName","signatureRequired":false,"textures":{"SKIN":{"url":"https://textures.minecraft.net/texture/skin","metadata":{"model":"slim"}},"CAPE":{"url":"https://textures.minecraft.net/texture/cape"}}}`),
		},
		{
			name:    "JSON formatting and key order do not change appearance",
			texture: encodedTexture(`{ "textures": { "CAPE": {"url": "https://textures.minecraft.net/texture/cape"}, "SKIN": {"metadata": {"model": "slim"}, "url": "https://textures.minecraft.net/texture/skin"} } }`),
		},
		{name: "unpadded Base64", texture: strings.TrimRight(original, "=")},
		{name: "skin URL changed", texture: encodedTexture(`{"textures":{"SKIN":{"url":"https://textures.minecraft.net/texture/new-skin","metadata":{"model":"slim"}},"CAPE":{"url":"https://textures.minecraft.net/texture/cape"}}}`), changed: true},
		{name: "skin model changed", texture: encodedTexture(`{"textures":{"SKIN":{"url":"https://textures.minecraft.net/texture/skin"},"CAPE":{"url":"https://textures.minecraft.net/texture/cape"}}}`), changed: true},
		{name: "cape changed", texture: encodedTexture(`{"textures":{"SKIN":{"url":"https://textures.minecraft.net/texture/skin","metadata":{"model":"slim"}},"CAPE":{"url":"https://textures.minecraft.net/texture/new-cape"}}}`), changed: true},
		{name: "default skin", texture: encodedTexture(`{"textures":{}}`), changed: true},
		{name: "empty texture", changed: true},
		{name: "invalid Base64", texture: "invalid!", changed: true},
		{name: "invalid JSON", texture: encodedTexture(`{`), changed: true},
		{name: "missing textures", texture: encodedTexture(`{"timestamp":2}`), changed: true},
		{name: "null textures", texture: encodedTexture(`{"textures":null}`), changed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nameChanged, createProfile, err := classifyProfileUpdate(db.PlayerProfile{
				Name: "PlayerOne", Texture: pgtype.Text{String: original, Valid: true},
			}, nil, "PlayerOne", tt.texture)
			if err != nil || nameChanged || createProfile != tt.changed {
				t.Fatalf("classifyProfileUpdate() = (%v, %v, %v), want (false, %v, nil)", nameChanged, createProfile, err, tt.changed)
			}
		})
	}

	t.Run("default skin timestamp changed", func(t *testing.T) {
		_, createProfile, err := classifyProfileUpdate(db.PlayerProfile{
			Name: "PlayerOne", Texture: pgtype.Text{String: encodedTexture(`{"timestamp":1,"textures":{}}`), Valid: true},
		}, nil, "PlayerOne", encodedTexture(`{"timestamp":2,"textures":{}}`))
		if err != nil || createProfile {
			t.Fatalf("classifyProfileUpdate() createProfile = %v, error = %v", createProfile, err)
		}
	})
}

// The fake database answers only for the player's network, so this checks
// that the profile reads pass the caller's network down to the queries. The
// integration tests in db/queries check that the SQL hides the player.
func TestProfileReadsPassTheCallersNetwork(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	networkA, networkB := uuid.NewString(), uuid.NewString()
	playerOfB := uuid.NewString()
	var memberNetwork pgtype.UUID
	if err := memberNetwork.Scan(networkB); err != nil {
		t.Fatal(err)
	}
	visible := func(args []interface{}) bool {
		for _, arg := range args {
			if arg == memberNetwork {
				return true
			}
		}
		return false
	}
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
			switch {
			case strings.Contains(sql, "CountNetworkPlayerProfiles"):
				if visible(args) {
					return newFakeRow([]interface{}{int64(1)})
				}
				return newFakeRow([]interface{}{int64(0)})
			case strings.Contains(sql, "GetLatestNetworkPlayerProfile"):
				if visible(args) {
					return newFakeRow(playerProfileCreateRow(args[0].(pgtype.UUID), now))
				}
				return newFakeRowError(pgx.ErrNoRows)
			default:
				t.Fatalf("unexpected query: %s", sql)
				return nil
			}
		},
		queryFunc: func(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
			if !strings.Contains(sql, "ListNetworkPlayerProfiles") {
				t.Fatalf("unexpected query: %s", sql)
			}
			if visible(args) {
				return newFakeRows(playerProfileCreateRow(args[0].(pgtype.UUID), now)), nil
			}
			return newFakeRows(), nil
		},
	}
	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	profiles, total, err := service.GetPlayerProfiles(context.Background(), networkA, playerOfB, 50, 0)
	if err != nil || len(profiles) != 0 || total != 0 {
		t.Fatalf("network A GetPlayerProfiles() = (%d profiles, total %d, %v), want an empty page", len(profiles), total, err)
	}
	if _, err := service.GetLatestPlayerProfile(context.Background(), networkA, playerOfB); !errors.Is(err, ErrPlayerNotFound) {
		t.Fatalf("network A GetLatestPlayerProfile() error = %v, want ErrPlayerNotFound", err)
	}

	profiles, total, err = service.GetPlayerProfiles(context.Background(), networkB, playerOfB, 50, 0)
	if err != nil || len(profiles) != 1 || total != 1 {
		t.Fatalf("network B GetPlayerProfiles() = (%d profiles, total %d, %v), want one profile", len(profiles), total, err)
	}
	if _, err := service.GetLatestPlayerProfile(context.Background(), networkB, playerOfB); err != nil {
		t.Fatalf("network B GetLatestPlayerProfile() error = %v", err)
	}
}

func TestPrepareLoginRecordsOnlyProfileChanges(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	networkID, playerID := uuid.NewString(), uuid.NewString()
	var latestRow []interface{}
	var storedTextures []string
	fakeDB := &fakeDBTX{queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
		switch {
		case strings.Contains(sql, "UpsertGlobalPlayer"):
			return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
		case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
			if latestRow == nil {
				return newFakeRowError(pgx.ErrNoRows)
			}
			return newFakeRow(latestRow)
		case strings.Contains(sql, "CreatePlayerProfile"):
			latestRow = playerProfileCreateRow(args[0].(pgtype.UUID), now)
			latestRow[2], latestRow[3] = args[2], args[3]
			storedTextures = append(storedTextures, args[3].(pgtype.Text).String)
			return newFakeRow(latestRow)
		case strings.Contains(sql, "UpsertNetworkPlayer"):
			return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
		default:
			t.Fatalf("unexpected query: %s", sql)
			return nil
		}
	}}
	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)
	first := encodedTexture(`{"timestamp":1,"textures":{"SKIN":{"url":"skin-one"}}}`)
	refreshed := encodedTexture(`{"timestamp":2,"textures":{"SKIN":{"url":"skin-one"}}}`)
	changed := encodedTexture(`{"timestamp":3,"textures":{"SKIN":{"url":"skin-two"}}}`)
	steps := []struct {
		name        string
		texture     string
		wantCount   int
		nameChanged bool
	}{
		{"PlayerOne", first, 1, false},
		{"PlayerOne", refreshed, 1, false},
		{"PlayerTwo", refreshed, 2, true},
		{"PlayerTwo", changed, 3, false},
		{"PlayerTwo", changed, 3, false},
		{"PlayerTwo", first, 4, false}, // Returning to an older skin is still a change.
		{"PlayerTwo", "", 5, false},    // An explicit empty login texture removes the skin.
		{"PlayerTwo", "", 5, false},
	}
	for i, step := range steps {
		result, err := service.prepareLogin(context.Background(), networkID, playerID, step.name, &step.texture, 0)
		if err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
		if len(storedTextures) != step.wantCount || result.nameChanged != step.nameChanged {
			t.Fatalf("login %d: profiles = %d, nameChanged = %v; want %d, %v", i, len(storedTextures), result.nameChanged, step.wantCount, step.nameChanged)
		}
		if i == 0 || len(storedTextures) > steps[i-1].wantCount {
			if storedTextures[len(storedTextures)-1] != step.texture {
				t.Fatalf("login %d: original texture payload was not preserved", i)
			}
		}
	}
}

// storedProfile is a profile row recorded by the fake from
// newNetworkScopedProfileDB. network is invalid for a row without a network.
type storedProfile struct {
	network pgtype.UUID
	row     []interface{}
}

// newNetworkScopedProfileDB fakes the queries login runs. Its latest-profile
// lookup mirrors the SQL visibility rule: the reading network's rows plus rows
// without a network. stored holds the rows in the order they were recorded and
// may be seeded before the first login.
func newNetworkScopedProfileDB(t *testing.T, now time.Time, stored *[]storedProfile) *fakeDBTX {
	return &fakeDBTX{queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
		switch {
		case strings.Contains(sql, "UpsertGlobalPlayer"):
			return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
		case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
			for i := len(*stored) - 1; i >= 0; i-- {
				profile := (*stored)[i]
				if !profile.network.Valid || profile.network == args[1].(pgtype.UUID) {
					return newFakeRow(profile.row)
				}
			}
			return newFakeRowError(pgx.ErrNoRows)
		case strings.Contains(sql, "CreatePlayerProfile"):
			row := playerProfileCreateRow(args[0].(pgtype.UUID), now)
			row[2], row[3], row[6] = args[2], args[3], args[1]
			*stored = append(*stored, storedProfile{network: args[1].(pgtype.UUID), row: row})
			return newFakeRow(row)
		case strings.Contains(sql, "UpsertNetworkPlayer"):
			return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
		default:
			t.Fatalf("unexpected query: %s", sql)
			return nil
		}
	}}
}

// A proxy on network A reports a login with a fake name and skin for a
// player UUID that network B knows. B's next login must neither see A's
// report as a profile change nor record a new profile because of it.
func TestPrepareLoginKeepsProfileReportsWithinTheirNetwork(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	networkA, networkB, playerID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var stored []storedProfile
	fakeDB := newNetworkScopedProfileDB(t, now, &stored)
	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)
	realSkin := encodedTexture(`{"textures":{"SKIN":{"url":"real-skin"}}}`)
	fakeSkin := encodedTexture(`{"textures":{"SKIN":{"url":"fake-skin"}}}`)

	steps := []struct {
		network, name, texture string
		wantNameChanged        bool
		wantProfiles           int
	}{
		{network: networkB, name: "RealName", texture: realSkin, wantNameChanged: false, wantProfiles: 1},
		// A's first sight of the player.
		{network: networkA, name: "FakeName", texture: fakeSkin, wantNameChanged: false, wantProfiles: 2},
		{network: networkB, name: "RealName", texture: realSkin, wantNameChanged: false, wantProfiles: 2},
		{network: networkA, name: "FakeName", texture: fakeSkin, wantNameChanged: false, wantProfiles: 2},
	}
	for i, step := range steps {
		result, err := service.prepareLogin(context.Background(), step.network, playerID, step.name, &step.texture, 0)
		if err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
		if result.nameChanged != step.wantNameChanged || len(stored) != step.wantProfiles {
			t.Fatalf("login %d: nameChanged = %v, profiles = %d; want %v, %d", i, result.nameChanged, len(stored), step.wantNameChanged, step.wantProfiles)
		}
	}
	wantNetworks := []string{networkB, networkA}
	for i, profile := range stored {
		want := wantNetworks[i]
		if profile.network.String() != want {
			t.Fatalf("profile %d recorded for network %s, want %s", i, profile.network.String(), want)
		}
	}
}

// Each network compares a login against its own view of the player. After a
// rename, the first login on every network whose view still shows the old
// name reports a name change, and later logins there do not.
func TestPrepareLoginReportsARenameOnEachNetwork(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	networkA, networkB, playerID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		t.Fatal(err)
	}
	sharedRow := playerProfileCreateRow(playerUUID, now)
	sharedRow[2] = "OldName"
	stored := []storedProfile{{row: sharedRow}}
	fakeDB := newNetworkScopedProfileDB(t, now, &stored)
	service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

	steps := []struct {
		network         string
		wantNameChanged bool
	}{
		{network: networkA, wantNameChanged: true},
		{network: networkB, wantNameChanged: true},
		{network: networkA, wantNameChanged: false},
	}
	for i, step := range steps {
		texture := ""
		result, err := service.prepareLogin(context.Background(), step.network, playerID, "NewName", &texture, 0)
		if err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
		if result.nameChanged != step.wantNameChanged {
			t.Fatalf("login %d: nameChanged = %v, want %v", i, result.nameChanged, step.wantNameChanged)
		}
	}
}

func TestReconcileOnlinePlayerPreservesProfileTexture(t *testing.T) {
	t.Parallel()

	for _, playerName := range []string{"PlayerOne", "RenamedPlayer"} {
		t.Run(playerName, func(t *testing.T) {
			now := time.Now().UTC()
			networkID, playerID, sessionID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			texture := encodedTexture(`{"timestamp":1,"textures":{"SKIN":{"url":"skin-one"}}}`)
			createdProfiles := 0
			fakeDB := &fakeDBTX{queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
				switch {
				case strings.Contains(sql, "GetActiveSessionForPlayer"):
					return newFakeRowError(pgx.ErrNoRows)
				case strings.Contains(sql, "UpsertGlobalPlayer"):
					return newFakeRow(globalPlayerRow(args[0].(pgtype.UUID), now))
				case strings.Contains(sql, "GetLatestPlayerProfileForLogin"):
					row := playerProfileCreateRow(args[0].(pgtype.UUID), now)
					row[3] = pgtype.Text{String: texture, Valid: true}
					return newFakeRow(row)
				case strings.Contains(sql, "CreatePlayerProfile"):
					createdProfiles++
					if args[2].(string) != playerName || args[3].(pgtype.Text) != (pgtype.Text{String: texture, Valid: true}) {
						t.Fatalf("reconciliation created profile with name %v and texture %v; want %s and existing texture", args[2], args[3], playerName)
					}
					return newFakeRow(playerProfileCreateRow(args[0].(pgtype.UUID), now))
				case strings.Contains(sql, "UpsertNetworkPlayer"):
					return newFakeRow(networkPlayerUpsertRow(args[0].(pgtype.UUID), args[1].(pgtype.UUID), now))
				case strings.Contains(sql, "CreatePlayerSessionWithID"):
					return newFakeRow(activeSessionRowWithLogin(uuid.MustParse(sessionID), now))
				default:
					t.Fatalf("unexpected query: %s", sql)
					return nil
				}
			}}
			service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)
			_, err := service.ReconcileOnlinePlayer(context.Background(), networkID, cache.OnlinePlayerData{
				PlayerID: playerID, Name: playerName, SessionID: sessionID, LoginTimestamp: now,
				ConnectedProxyName: "proxy-1", ConnectedServerName: "lobby-1",
			})
			if err != nil {
				t.Fatal(err)
			}
			wantProfiles := 0
			if playerName != "PlayerOne" {
				wantProfiles = 1
			}
			if createdProfiles != wantProfiles {
				t.Fatalf("created profiles = %d, want %d", createdProfiles, wantProfiles)
			}
		})
	}
}
