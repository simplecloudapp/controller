//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterNetworkRollsBackNetworkWhenPasswordInsertFails(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})

	const (
		authNetworkID = "74000000-0000-0000-0000-000000000001"
		authPassword  = "register-network-atomicity-password"
	)
	_, err = database.Pool().Exec(t.Context(), `
		INSERT INTO mc_networks (id, name)
		VALUES ($1, 'network-registration-auth')`,
		authNetworkID,
	)
	require.NoError(t, err)
	_, err = database.Pool().Exec(t.Context(), `
		INSERT INTO mc_network_passwords (mc_network_id, password_hash, password_sha256, name)
		VALUES ($1, '', $2, 'default')`,
		authNetworkID,
		networkpassword.Hash(authPassword),
	)
	require.NoError(t, err)
	_, err = database.Pool().Exec(t.Context(), `
		CREATE FUNCTION fail_network_password_insert() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'forced network password insert failure';
		END
		$$;
		CREATE TRIGGER fail_network_password_insert
			BEFORE INSERT ON mc_network_passwords
			FOR EACH ROW EXECUTE FUNCTION fail_network_password_insert()`)
	require.NoError(t, err)

	queries := db.New(database.Pool())
	server := NewHTTPServer(
		database.Pool(),
		HTTPServerDatabaseDependencies{
			NetworkReader:  queries,
			PasswordReader: queries,
		},
		networkscope.Factory{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	requestedName := "network-registration-atomicity-" + uuid.NewString()
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
	request := httptest.NewRequestWithContext(
		wideevent.WithEvent(t.Context(), event),
		http.MethodPost,
		"/v0/networks/register",
		strings.NewReader(`{"name":"`+requestedName+`"}`),
	)
	request.Header.Set("X-Network-ID", authNetworkID)
	request.Header.Set(networkCredentialHeaderName, authPassword)
	recorder := httptest.NewRecorder()

	server.RegisterNetwork(recorder, request)

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.JSONEq(t, `{"error":"Failed to add network password"}`, recorder.Body.String())
	assert.Equal(t, "network_password_store_failed", event.ErrorType)

	var networkCount int
	err = database.Pool().QueryRow(
		t.Context(),
		`SELECT count(*) FROM mc_networks WHERE name = $1`,
		requestedName,
	).Scan(&networkCount)
	require.NoError(t, err)
	assert.Zero(t, networkCount)
}
