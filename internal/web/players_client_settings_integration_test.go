//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/player"
	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// The HTTP settings update answers 400 with the reason for settings the
// player_client_settings table can't store, instead of a 500 from the
// database.
func TestUpdateClientSettingsRejectsSettingsTheTableCannotStore(t *testing.T) {
	for _, tc := range []struct {
		name       string
		body       string
		wantReason string
	}{
		{"unknown chat mode", `{"chat_mode":"LOUD"}`, "chat_mode"},
		{"unknown main hand", `{"main_hand":"BOTH"}`, "main_hand"},
		{"view distance above the maximum", `{"view_distance":48}`, "view_distance"},
		{"locale longer than 10 characters", `{"locale":"en_US_POSIX_X"}`, "locale"},
		{"locale with a NUL character", `{"locale":"en\u0000us"}`, "locale"},
		{"skin part with a NUL character", `{"skin_parts":["CA\u0000PE"]}`, "skin part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				networkID := uuid.NewString()
				playerID := uuid.NewString()
				seedOnlinePlayerSession(t, database, networkID, playerID)
				scoped := newClientSettingsRequest(database, networkID)

				recorder := serveUpdateClientSettings(t, scoped, playerID, tc.body)

				require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
				require.Contains(t, recorder.Body.String(), tc.wantReason)
				return nil
			}))
		})
	}
}

// A valid HTTP settings update is stored and reads back with the new values,
// also for a session without stored settings, whose view distance is unknown.
func TestUpdateClientSettingsStoresValidSettings(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		networkID := uuid.NewString()
		playerID := uuid.NewString()
		seedOnlinePlayerSession(t, database, networkID, playerID)
		scoped := newClientSettingsRequest(database, networkID)

		recorder := serveUpdateClientSettings(t, scoped, playerID, `{"chat_mode":"HIDDEN"}`)

		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		stored, err := scoped.playerService.GetClientSettings(t.Context(), networkID, playerID)
		require.NoError(t, err)
		require.Equal(t, "HIDDEN", stored.ChatMode)
		require.Equal(t, int32(0), stored.ViewDistance, "view distance must stay unknown")
		return nil
	}))
}

func newClientSettingsRequest(database testsupport.DBTX, networkID string) *HTTPNetworkScopedRequest {
	queries := db.New(database)
	dependencies := player.DatabaseDependencies{ClientSettings: queries, ActiveSessions: queries}
	service := player.NewService(dependencies, cache.NewMemoryPlayerStore(), nil)
	return &HTTPNetworkScopedRequest{networkID: networkID, playerService: service}
}

func serveUpdateClientSettings(t *testing.T, scoped *HTTPNetworkScopedRequest, playerID, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	target := "/v0/players/sessions/settings?player_id=" + playerID
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPut, target, strings.NewReader(body))
	scoped.handleUpdateClientSettings(recorder, request)
	return recorder
}

func seedOnlinePlayerSession(t *testing.T, database testsupport.DBTX, networkID, playerID string) {
	t.Helper()
	_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'client-settings')`, networkID)
	require.NoError(t, err)
	_, err = database.Exec(t.Context(), `INSERT INTO global_players (id) VALUES ($1)`, playerID)
	require.NoError(t, err)
	_, err = database.Exec(t.Context(), `INSERT INTO player_sessions (network_id, player_id) VALUES ($1, $2)`, networkID, playerID)
	require.NoError(t, err)
}
