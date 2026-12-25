package player

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestListPlayersSelectsQueryAndPreservesPaginationAndOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		search        string
		sortBy        string
		sortOrder     string
		limit         int32
		wantSortBy    string
		wantSortOrder string
		wantLimit     int32
	}{
		{
			name:          "unfiltered",
			limit:         25,
			wantSortBy:    "last_seen",
			wantSortOrder: "desc",
			wantLimit:     25,
		},
		{
			name:          "searched and sorted",
			search:        "Wet_Test",
			sortBy:        "name",
			sortOrder:     "asc",
			limit:         10,
			wantSortBy:    "name",
			wantSortOrder: "asc",
			wantLimit:     10,
		},
		{
			name:          "compatibility aliases",
			sortBy:        "online_time",
			sortOrder:     "asc",
			wantSortBy:    "online_time_seconds",
			wantSortOrder: "asc",
			wantLimit:     50,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			networkID := uuid.NewString()
			firstPlayerID := uuid.NewString()
			secondPlayerID := uuid.NewString()
			now := time.Now().UTC().Truncate(time.Second)
			calls := make([]string, 0, 3)

			fakeDB := &fakeDBTX{
				queryRowFunc: func(_ context.Context, sql string, args ...interface{}) pgx.Row {
					calls = append(calls, "count")
					if !strings.Contains(sql, "CountNetworkPlayers") {
						t.Fatalf("unexpected count query: %s", sql)
					}
					if args[1] != tt.search || args[2] != playerPresenceAny {
						t.Fatalf("count filters = %v, want search %q and presence %q", args, tt.search, playerPresenceAny)
					}
					return newFakeRow([]interface{}{int64(2)})
				},
				queryFunc: func(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
					calls = append(calls, "list")
					if !strings.Contains(sql, "ListNetworkPlayers") {
						t.Fatalf("unexpected list query: %s", sql)
					}
					if args[1] != tt.search || args[2] != playerPresenceAny {
						t.Fatalf("list filters = %v, want search %q and presence %q", args, tt.search, playerPresenceAny)
					}
					if args[11] != tt.wantSortBy || args[12] != tt.wantSortOrder {
						t.Fatalf("list sorting = %v/%v, want %s/%s", args[11], args[12], tt.wantSortBy, tt.wantSortOrder)
					}
					if args[13] != int32(7) || args[14] != tt.wantLimit {
						t.Fatalf("list pagination = offset %v limit %v, want offset 7 limit %d", args[13], args[14], tt.wantLimit)
					}
					return newFakeRows(
						networkPlayerListRow(networkID, firstPlayerID, now, "First"),
						networkPlayerListRow(networkID, secondPlayerID, now.Add(-time.Minute), "Second"),
					), nil
				},
			}
			store := &recordingListPlayerStore{
				PlayerStore: cache.NewMemoryPlayerStore(),
				calls:       &calls,
			}

			players, total, err := newTestPlayerService(fakeDB, store, nil).ListPlayers(context.Background(), ListPlayersParams{
				NetworkID: networkID,
				Search:    tt.search,
				SortBy:    tt.sortBy,
				SortOrder: tt.sortOrder,
				Limit:     tt.limit,
				Offset:    7,
			})
			if err != nil {
				t.Fatalf("ListPlayers() error = %v", err)
			}
			if total != 2 {
				t.Fatalf("total = %d, want 2", total)
			}
			if len(players) != 2 || players[0].PlayerID != firstPlayerID || players[1].PlayerID != secondPlayerID {
				t.Fatalf("players = %+v, want database order [%s, %s]", players, firstPlayerID, secondPlayerID)
			}
			if players[0].Name != "First" || players[0].DisplayName != "First" ||
				players[0].OnlineTimeSeconds != 42 || players[0].Properties["rank"] != "admin" {
				t.Fatalf("first player fields = %+v", players[0])
			}
			if !reflect.DeepEqual(calls, []string{"online IDs", "count", "list"}) {
				t.Fatalf("calls = %v, want online IDs, count, list", calls)
			}
		})
	}
}

func TestListPlayersPassesPersistentFiltersToCountAndList(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	firstPlayerID := uuid.NewString()
	secondPlayerID := uuid.NewString()
	firstSeenFrom := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	firstSeenTo := firstSeenFrom.Add(24 * time.Hour)
	lastSeenFrom := firstSeenTo.Add(24 * time.Hour)
	lastSeenTo := lastSeenFrom.Add(24 * time.Hour)
	minimumOnlineTime := int64(60)
	maximumOnlineTime := int64(3600)
	assertArgs := func(args []interface{}) {
		t.Helper()
		playerIDs, ok := args[4].([]pgtype.UUID)
		if !ok || len(playerIDs) != 2 || playerIDs[0].String() != firstPlayerID || playerIDs[1].String() != secondPlayerID {
			t.Fatalf("player ID filter = %v, want [%s %s]", args[4], firstPlayerID, secondPlayerID)
		}
		assertTimestamptzArg(t, "first_seen_from", args[5], firstSeenFrom)
		assertTimestamptzArg(t, "first_seen_to", args[6], firstSeenTo)
		assertTimestamptzArg(t, "last_seen_from", args[7], lastSeenFrom)
		assertTimestamptzArg(t, "last_seen_to", args[8], lastSeenTo)
		if got, ok := args[9].(pgtype.Int8); !ok || !got.Valid || got.Int64 != minimumOnlineTime {
			t.Fatalf("online_time_seconds_min = %v, want %d", args[9], minimumOnlineTime)
		}
		if got, ok := args[10].(pgtype.Int8); !ok || !got.Valid || got.Int64 != maximumOnlineTime {
			t.Fatalf("online_time_seconds_max = %v, want %d", args[10], maximumOnlineTime)
		}
	}
	fakeDB := &fakeDBTX{
		queryRowFunc: func(_ context.Context, _ string, args ...interface{}) pgx.Row {
			assertArgs(args)
			return newFakeRow([]interface{}{int64(0)})
		},
		queryFunc: func(_ context.Context, _ string, args ...interface{}) (pgx.Rows, error) {
			assertArgs(args)
			return newFakeRows(), nil
		},
	}

	_, _, err := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil).ListPlayers(t.Context(), ListPlayersParams{
		NetworkID:            networkID,
		PlayerIDs:            []string{firstPlayerID, secondPlayerID},
		FirstSeenFrom:        &firstSeenFrom,
		FirstSeenTo:          &firstSeenTo,
		LastSeenFrom:         &lastSeenFrom,
		LastSeenTo:           &lastSeenTo,
		OnlineTimeSecondsMin: &minimumOnlineTime,
		OnlineTimeSecondsMax: &maximumOnlineTime,
		Limit:                10,
	})
	if err != nil {
		t.Fatalf("ListPlayers() error = %v", err)
	}
}

func assertTimestamptzArg(t *testing.T, name string, raw interface{}, want time.Time) {
	t.Helper()
	got, ok := raw.(pgtype.Timestamptz)
	if !ok || !got.Valid || !got.Time.Equal(want) {
		t.Fatalf("%s = %v, want %s", name, raw, want)
	}
}

func TestPrepareListPlayersQueryBuildsPresenceModes(t *testing.T) {
	t.Parallel()

	online := true
	offline := false
	onlinePlayerID := uuid.NewString()
	serverPlayerID := uuid.NewString()
	proxyPlayerID := uuid.NewString()
	tests := []struct {
		name        string
		online      *bool
		server      string
		proxy       string
		wantMode    string
		wantPlayers []string
		wantOnline  []string
		wantCalls   []string
		wantFailure string
	}{
		{name: "all players", wantMode: playerPresenceAny, wantOnline: []string{onlinePlayerID}, wantCalls: []string{"online IDs"}},
		{name: "online players", online: &online, wantMode: playerPresenceInclude, wantPlayers: []string{onlinePlayerID}, wantOnline: []string{onlinePlayerID}, wantCalls: []string{"online IDs"}},
		{name: "offline players", online: &offline, wantMode: playerPresenceExclude, wantPlayers: []string{onlinePlayerID}, wantOnline: []string{onlinePlayerID}, wantCalls: []string{"online IDs"}},
		{name: "players on server", server: "lobby-1", wantMode: playerPresenceInclude, wantPlayers: []string{serverPlayerID}, wantOnline: []string{serverPlayerID}, wantCalls: []string{"server IDs"}},
		{name: "players on proxy", proxy: "proxy-1", wantMode: playerPresenceInclude, wantPlayers: []string{proxyPlayerID, serverPlayerID}, wantOnline: []string{proxyPlayerID, serverPlayerID}, wantCalls: []string{"proxy IDs"}},
		{name: "players on server and proxy", server: "lobby-1", proxy: "proxy-1", wantMode: playerPresenceInclude, wantPlayers: []string{serverPlayerID}, wantOnline: []string{serverPlayerID}, wantCalls: []string{"server IDs", "proxy IDs"}},
		{name: "server rejects offline", online: &offline, server: "lobby-1", wantFailure: "server filter requires online=true"},
		{name: "proxy rejects offline", online: &offline, proxy: "proxy-1", wantFailure: "proxy filter requires online=true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := make([]string, 0, 1)
			store := &recordingListPlayerStore{
				PlayerStore: cache.NewMemoryPlayerStore(),
				onlineIDs:   []string{onlinePlayerID},
				serverIDs:   []string{serverPlayerID},
				proxyIDs:    []string{proxyPlayerID, serverPlayerID},
				calls:       &calls,
			}
			service := newTestPlayerService(&fakeDBTX{}, store, nil)

			listParams, onlineSet, err := service.prepareListPlayersQuery(context.Background(), ListPlayersParams{
				NetworkID: uuid.NewString(),
				Online:    tt.online,
				Server:    tt.server,
				Proxy:     tt.proxy,
				Limit:     10,
			})
			if tt.wantFailure != "" {
				if err == nil || err.Error() != tt.wantFailure {
					t.Fatalf("prepareListPlayersQuery() error = %v, want %q", err, tt.wantFailure)
				}
				return
			}
			if err != nil {
				t.Fatalf("prepareListPlayersQuery() error = %v", err)
			}
			if listParams.PresenceMode != tt.wantMode {
				t.Fatalf("presence mode = %q, want %q", listParams.PresenceMode, tt.wantMode)
			}
			if listParams.PresencePlayerIds == nil || len(listParams.PresencePlayerIds) != len(tt.wantPlayers) {
				t.Fatalf("presence player IDs = %v, want non-nil %v", listParams.PresencePlayerIds, tt.wantPlayers)
			}
			for index, wantPlayer := range tt.wantPlayers {
				if listParams.PresencePlayerIds[index].String() != wantPlayer {
					t.Fatalf("presence player IDs = %v, want %v", listParams.PresencePlayerIds, tt.wantPlayers)
				}
			}
			for _, wantPlayer := range tt.wantOnline {
				if !onlineSet[wantPlayer] {
					t.Fatalf("online set = %v, want %v", onlineSet, tt.wantOnline)
				}
			}
			if !reflect.DeepEqual(calls, tt.wantCalls) {
				t.Fatalf("cache calls = %v, want %v", calls, tt.wantCalls)
			}
		})
	}
}

func TestPrepareListPlayersQueryValidatesPersistentFilters(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	earlier := now.Add(-time.Hour)
	negative := int64(-1)
	low := int64(60)
	high := int64(3600)
	tests := []struct {
		name        string
		params      ListPlayersParams
		wantFailure string
	}{
		{name: "valid", params: ListPlayersParams{
			PlayerIDs: []string{uuid.NewString()}, FirstSeenFrom: &earlier, FirstSeenTo: &now,
			LastSeenFrom: &earlier, LastSeenTo: &now, OnlineTimeSecondsMin: &low, OnlineTimeSecondsMax: &high,
		}},
		{name: "invalid player ID", params: ListPlayersParams{PlayerIDs: []string{"not-a-uuid"}}, wantFailure: "parse player filter IDs"},
		{name: "first seen range", params: ListPlayersParams{FirstSeenFrom: &now, FirstSeenTo: &earlier}, wantFailure: "first_seen_from must be before or equal to first_seen_to"},
		{name: "last seen range", params: ListPlayersParams{LastSeenFrom: &now, LastSeenTo: &earlier}, wantFailure: "last_seen_from must be before or equal to last_seen_to"},
		{name: "negative online time", params: ListPlayersParams{OnlineTimeSecondsMin: &negative}, wantFailure: "online_time_seconds_min must be non-negative"},
		{name: "online time range", params: ListPlayersParams{OnlineTimeSecondsMin: &high, OnlineTimeSecondsMax: &low}, wantFailure: "online_time_seconds_min must be less than or equal to online_time_seconds_max"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.params.NetworkID = uuid.NewString()
			_, _, err := newTestPlayerService(&fakeDBTX{}, cache.NewMemoryPlayerStore(), nil).
				prepareListPlayersQuery(t.Context(), tt.params)
			if tt.wantFailure == "" {
				if err != nil {
					t.Fatalf("prepareListPlayersQuery() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantFailure) {
				t.Fatalf("prepareListPlayersQuery() error = %v, want containing %q", err, tt.wantFailure)
			}
		})
	}
}

func TestNormalizeListPlayersSortingIsCaseInsensitive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		sortBy        string
		sortOrder     string
		wantSortBy    string
		wantSortOrder string
	}{
		{sortBy: "Name", sortOrder: "ASC", wantSortBy: "name", wantSortOrder: "asc"},
		{sortBy: "LAST_LOGIN", sortOrder: "Desc", wantSortBy: "last_seen", wantSortOrder: "desc"},
		{sortBy: "First_Seen", sortOrder: "", wantSortBy: "first_seen", wantSortOrder: "desc"},
	}
	for _, tt := range tests {
		sortBy, sortOrder, err := NormalizeListPlayersSorting(tt.sortBy, tt.sortOrder)
		if err != nil {
			t.Fatalf("NormalizeListPlayersSorting(%q, %q) error = %v", tt.sortBy, tt.sortOrder, err)
		}
		if sortBy != tt.wantSortBy || sortOrder != tt.wantSortOrder {
			t.Fatalf("NormalizeListPlayersSorting(%q, %q) = %s/%s, want %s/%s",
				tt.sortBy, tt.sortOrder, sortBy, sortOrder, tt.wantSortBy, tt.wantSortOrder)
		}
	}
}

func TestNormalizeListPlayersSortingRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	if _, _, err := NormalizeListPlayersSorting("rank", "asc"); err == nil {
		t.Fatal("NormalizeListPlayersSorting() accepted invalid sort field")
	}
	if _, _, err := NormalizeListPlayersSorting("name", "sideways"); err == nil {
		t.Fatal("NormalizeListPlayersSorting() accepted invalid sort order")
	}
}

func TestListPlayersOnlineEnrichmentErrorBehavior(t *testing.T) {
	t.Parallel()

	cacheFailure := errors.New("cache unavailable")
	tests := []struct {
		name              string
		onlinePlayerErr   error
		onlineData        *cache.OnlinePlayerData
		wantOnline        bool
		wantDisplayName   string
		wantSessionValues bool
		wantLookupCalls   int
	}{
		{
			name: "online session is mapped",
			onlineData: &cache.OnlinePlayerData{
				DisplayName:         "Online First",
				ConnectedServerName: "lobby-1",
				ConnectedProxyName:  "proxy-1",
				SessionID:           "session-1",
			},
			wantOnline:        true,
			wantDisplayName:   "Online First",
			wantSessionValues: true,
			wantLookupCalls:   1,
		},
		{
			name:            "missing online record leaves partial online result",
			onlinePlayerErr: cache.ErrKeyNotFound,
			wantOnline:      true,
			wantDisplayName: "First",
			wantLookupCalls: 1,
		},
		{
			name:            "real cache error leaves partial online result",
			onlinePlayerErr: cacheFailure,
			wantOnline:      true,
			wantDisplayName: "First",
			wantLookupCalls: 1,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			networkID := uuid.NewString()
			onlinePlayerID := uuid.NewString()
			offlinePlayerID := uuid.NewString()
			now := time.Now().UTC().Truncate(time.Second)
			fakeDB := listPlayersDB(t, [][]interface{}{
				networkPlayerListRow(networkID, onlinePlayerID, now, "First"),
				networkPlayerListRow(networkID, offlinePlayerID, now.Add(-time.Minute), "Second"),
			}, nil, nil)
			onlineIDs := []string{onlinePlayerID}
			store := &recordingListPlayerStore{
				PlayerStore:     cache.NewMemoryPlayerStore(),
				onlineIDs:       onlineIDs,
				onlinePlayers:   map[string]*cache.OnlinePlayerData{onlinePlayerID: tt.onlineData},
				onlinePlayerErr: map[string]error{onlinePlayerID: tt.onlinePlayerErr},
			}

			players, total, err := newTestPlayerService(fakeDB, store, nil).ListPlayers(context.Background(), ListPlayersParams{
				NetworkID: networkID,
				Limit:     2,
			})
			if err != nil {
				t.Fatalf("ListPlayers() error = %v", err)
			}
			if total != 2 || len(players) != 2 {
				t.Fatalf("ListPlayers() = %d players, total %d; want 2, 2", len(players), total)
			}
			if players[0].Online != tt.wantOnline || players[0].DisplayName != tt.wantDisplayName {
				t.Fatalf("online player = %+v", players[0])
			}
			if players[1].Online || players[1].DisplayName != "Second" {
				t.Fatalf("offline player = %+v", players[1])
			}
			if len(store.onlinePlayerCalls) != tt.wantLookupCalls {
				t.Fatalf("online player lookups = %v, want %d", store.onlinePlayerCalls, tt.wantLookupCalls)
			}
			if tt.wantSessionValues {
				assertStringPointer(t, "ConnectedServerName", players[0].ConnectedServerName, "lobby-1")
				assertStringPointer(t, "ConnectedProxyName", players[0].ConnectedProxyName, "proxy-1")
				assertStringPointer(t, "SessionID", players[0].SessionID, "session-1")
			} else if players[0].ConnectedServerName != nil || players[0].ConnectedProxyName != nil || players[0].SessionID != nil {
				t.Fatalf("unexpected partial session values: %+v", players[0])
			}
		})
	}
}

func TestListPlayersWithoutPresenceFilterToleratesOnlineIndexError(t *testing.T) {
	t.Parallel()

	networkID := uuid.NewString()
	firstPlayerID := uuid.NewString()
	secondPlayerID := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Second)
	fakeDB := listPlayersDB(t, [][]interface{}{
		networkPlayerListRow(networkID, firstPlayerID, now, "First"),
		networkPlayerListRow(networkID, secondPlayerID, now.Add(-time.Minute), "Second"),
	}, nil, nil)
	store := &recordingListPlayerStore{
		PlayerStore:  cache.NewMemoryPlayerStore(),
		onlineIDsErr: errors.New("cache unavailable"),
	}

	players, total, err := newTestPlayerService(fakeDB, store, nil).ListPlayers(context.Background(), ListPlayersParams{
		NetworkID: networkID,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ListPlayers() error = %v, want degraded success on cache outage", err)
	}
	if total != 2 || len(players) != 2 {
		t.Fatalf("ListPlayers() = %d players, total %d; want 2, 2", len(players), total)
	}
	for _, p := range players {
		if p.Online {
			t.Fatalf("player %s reported online during cache outage, want offline", p.PlayerID)
		}
	}
	if len(store.onlinePlayerCalls) != 0 {
		t.Fatalf("online player lookups = %v, want none during cache outage", store.onlinePlayerCalls)
	}
}

func TestListPlayersReturnsPresenceIndexErrors(t *testing.T) {
	t.Parallel()

	online := true
	offline := false
	cacheFailure := errors.New("cache unavailable")
	tests := []struct {
		name   string
		params ListPlayersParams
		store  *recordingListPlayerStore
	}{
		{
			name:   "online filter index",
			params: ListPlayersParams{Online: &online},
			store: &recordingListPlayerStore{
				onlineIDsErr: cacheFailure,
			},
		},
		{
			name:   "offline filter index",
			params: ListPlayersParams{Online: &offline},
			store: &recordingListPlayerStore{
				onlineIDsErr: cacheFailure,
			},
		},
		{
			name:   "server index",
			params: ListPlayersParams{Server: "lobby-1"},
			store: &recordingListPlayerStore{
				serverIDsErr: cacheFailure,
			},
		},
		{
			name:   "proxy index",
			params: ListPlayersParams{Proxy: "proxy-1"},
			store: &recordingListPlayerStore{
				proxyIDsErr: cacheFailure,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.store.PlayerStore = cache.NewMemoryPlayerStore()
			tt.params.NetworkID = uuid.NewString()
			tt.params.Limit = 10
			players, total, err := newTestPlayerService(&fakeDBTX{}, tt.store, nil).ListPlayers(t.Context(), tt.params)
			if !errors.Is(err, cacheFailure) {
				t.Fatalf("ListPlayers() error = %v, want cache failure", err)
			}
			if players != nil || total != 0 {
				t.Fatalf("ListPlayers() = (%v, %d), want (nil, 0)", players, total)
			}
		})
	}
}

func TestListPlayersReturnsDatabaseErrorsInsteadOfAnEmptyPage(t *testing.T) {
	t.Parallel()

	countFailure := errors.New("count unavailable")
	listFailure := errors.New("list unavailable")
	for _, tt := range []struct {
		name     string
		countErr error
		listErr  error
		wantErr  error
	}{
		{name: "count", countErr: countFailure, wantErr: countFailure},
		{name: "list", listErr: listFailure, wantErr: listFailure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fakeDB := listPlayersDB(t, nil, tt.countErr, tt.listErr)
			service := newTestPlayerService(fakeDB, cache.NewMemoryPlayerStore(), nil)

			players, total, err := service.ListPlayers(context.Background(), ListPlayersParams{
				NetworkID: uuid.NewString(),
				Limit:     10,
			})

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ListPlayers() error = %v, want %v", err, tt.wantErr)
			}
			if players != nil || total != 0 {
				t.Fatalf("ListPlayers() = (%v, %d), want (nil, 0)", players, total)
			}
		})
	}
}

type recordingListPlayerStore struct {
	cache.PlayerStore
	onlineIDs         []string
	onlineIDsErr      error
	serverIDs         []string
	serverIDsErr      error
	proxyIDs          []string
	proxyIDsErr       error
	onlinePlayers     map[string]*cache.OnlinePlayerData
	onlinePlayerErr   map[string]error
	onlinePlayerCalls []string
	calls             *[]string
}

func (s *recordingListPlayerStore) GetOnlinePlayerIDs(context.Context, string) ([]string, error) {
	if s.calls != nil {
		*s.calls = append(*s.calls, "online IDs")
	}
	return s.onlineIDs, s.onlineIDsErr
}

func (s *recordingListPlayerStore) GetPlayersOnServer(context.Context, string, string) ([]string, error) {
	if s.calls != nil {
		*s.calls = append(*s.calls, "server IDs")
	}
	return s.serverIDs, s.serverIDsErr
}

func (s *recordingListPlayerStore) GetPlayerIDsOnProxy(context.Context, string, string) ([]string, error) {
	if s.calls != nil {
		*s.calls = append(*s.calls, "proxy IDs")
	}
	return s.proxyIDs, s.proxyIDsErr
}

func (s *recordingListPlayerStore) GetOnlinePlayer(_ context.Context, _, playerID string) (*cache.OnlinePlayerData, error) {
	s.onlinePlayerCalls = append(s.onlinePlayerCalls, playerID)
	if err := s.onlinePlayerErr[playerID]; err != nil {
		return nil, err
	}
	return s.onlinePlayers[playerID], nil
}

func listPlayersDB(t *testing.T, rows [][]interface{}, countErr, listErr error) *fakeDBTX {
	t.Helper()
	return &fakeDBTX{
		queryRowFunc: func(_ context.Context, sql string, _ ...interface{}) pgx.Row {
			if !strings.Contains(sql, "CountNetworkPlayers") {
				t.Fatalf("unexpected count query: %s", sql)
			}
			if countErr != nil {
				return newFakeRowError(countErr)
			}
			return newFakeRow([]interface{}{int64(len(rows))})
		},
		queryFunc: func(_ context.Context, sql string, _ ...interface{}) (pgx.Rows, error) {
			if !strings.Contains(sql, "ListNetworkPlayers") {
				t.Fatalf("unexpected list query: %s", sql)
			}
			if listErr != nil {
				return nil, listErr
			}
			return newFakeRows(rows...), nil
		},
	}
}

func assertStringPointer(t *testing.T, name string, got *string, want string) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %q", name, got, want)
	}
}
