//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	olderProtocol = 765
	newerProtocol = 776
)

// Each player seen in the last 30 days counts once, on their own network, and
// a version stored as NULL or 0 is the same unknown version.
func TestCountPlayersByClientVersionCountsPlayersSeenInTheLastThirtyDays(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		networkID := seedClientVersionNetwork(t, database)
		otherNetworkID := seedClientVersionNetwork(t, database)
		now := time.Now()

		seedClientVersionPlayer(t, database, networkID, newerProtocol, now)
		seedClientVersionPlayer(t, database, networkID, newerProtocol, now.AddDate(0, 0, -29))
		seedClientVersionPlayer(t, database, networkID, olderProtocol, now)
		seedClientVersionPlayer(t, database, networkID, nil, now)
		seedClientVersionPlayer(t, database, networkID, nil, now)
		seedClientVersionPlayer(t, database, networkID, 0, now)
		seedClientVersionPlayer(t, database, networkID, olderProtocol, now.AddDate(0, 0, -31))
		seedClientVersionPlayer(t, database, otherNetworkID, olderProtocol, now)

		response := countClientVersions(t, clientVersionsRequest(database, networkID, nil), "MISS")

		require.Equal(t, []models.PlayerClientVersionCount{
			{ClientVersion: 0, PlayerCount: 3},
			{ClientVersion: newerProtocol, PlayerCount: 2},
			{ClientVersion: olderProtocol, PlayerCount: 1},
		}, response.ClientVersions)
		return nil
	}))
}

func TestCountPlayersByClientVersionAnswersAnEmptyListWithoutPlayers(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		networkID := seedClientVersionNetwork(t, database)

		response := countClientVersions(t, clientVersionsRequest(database, networkID, nil), "MISS")

		require.NotNil(t, response.ClientVersions, "the list must be [], not null")
		require.Empty(t, response.ClientVersions)
		return nil
	}))
}

func TestCountPlayersByClientVersionSharesACachedResultWithinOneNetwork(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		networkID := seedClientVersionNetwork(t, database)
		otherNetworkID := seedClientVersionNetwork(t, database)
		store := cache.NewMemoryStore(clientVersionsCacheTTL, 0)
		seedClientVersionPlayer(t, database, networkID, newerProtocol, time.Now())

		first := countClientVersions(t, clientVersionsRequest(database, networkID, store), "MISS")
		seedClientVersionPlayer(t, database, networkID, olderProtocol, time.Now())
		second := countClientVersions(t, clientVersionsRequest(database, networkID, store), "HIT")
		other := countClientVersions(t, clientVersionsRequest(database, otherNetworkID, store), "MISS")

		require.Equal(t, first, second)
		require.Empty(t, other.ClientVersions)
		return nil
	}))
}

func clientVersionsRequest(database testsupport.DBTX, networkID string, responseCache cache.Store) *HTTPNetworkScopedRequest {
	service := player.NewService(player.DatabaseDependencies{SessionHistory: db.New(database)}, cache.NewMemoryPlayerStore(), nil)
	return &HTTPNetworkScopedRequest{networkID: networkID, playerService: service, responseCache: responseCache}
}

func countClientVersions(t *testing.T, scoped *HTTPNetworkScopedRequest, wantCache string) models.PlayerClientVersionsResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players/client-versions", nil)
	scoped.handleCountPlayersByClientVersion(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, wantCache, recorder.Header().Get("X-Cache"))
	var response models.PlayerClientVersionsResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

func seedClientVersionNetwork(t *testing.T, database testsupport.DBTX) string {
	t.Helper()
	networkID := uuid.NewString()
	_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, $2)`, networkID, "client-versions-"+networkID)
	require.NoError(t, err)
	return networkID
}

// seedClientVersionPlayer stores one player of a network. A nil clientVersion
// is stored as NULL.
func seedClientVersionPlayer(t *testing.T, database testsupport.DBTX, networkID string, clientVersion any, lastSeen time.Time) {
	t.Helper()
	playerID := uuid.NewString()
	_, err := database.Exec(t.Context(), `INSERT INTO global_players (id) VALUES ($1)`, playerID)
	require.NoError(t, err)
	_, err = database.Exec(t.Context(),
		`INSERT INTO network_players (network_id, player_id, client_version, last_seen) VALUES ($1, $2, $3, $4)`,
		networkID, playerID, clientVersion, lastSeen)
	require.NoError(t, err)
}
