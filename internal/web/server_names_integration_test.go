//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServerGroupReservesPersistentForNewNames(t *testing.T) {
	body := strings.Replace(serverGroupAuditIntegrationBody, "timestamp-group", "Persistent", 1)
	for _, test := range []serverGroupAuditIntegrationCase{
		{name: "create", method: http.MethodPost, body: body, withoutGroupID: true, handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup},
		{name: "update", method: http.MethodPut, body: body, handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup},
		{name: "patch", method: http.MethodPatch, body: `{"name":"persistent"}`, handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newConversionFixture(t, true)
			groupID := testServerNameUUID(t, conversionSourceID)
			response := test.serve(t, f.scoped, groupID)
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.JSONEq(t, `{"error":"The server group name 'persistent' is reserved"}`, response.Body.String())
		})
	}
}

func TestServerGroupAllowsUnchangedLegacyName(t *testing.T) {
	f := newConversionFixture(t, true)
	f.exec(t, `UPDATE server_groups SET name = 'Persistent'`)
	groupID := testServerNameUUID(t, conversionSourceID)
	body := strings.Replace(serverGroupAuditIntegrationBody, "timestamp-group", "Persistent", 1)
	for _, test := range []serverGroupAuditIntegrationCase{
		{method: http.MethodPut, body: body, handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup},
		{method: http.MethodPatch, body: `{"name":"Persistent","max_players":30}`, handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup},
	} {
		response := test.serve(t, f.scoped, groupID)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
}

func TestPersistentToGroupRejectsReservedName(t *testing.T) {
	f := newConversionFixture(t, false)
	f.exec(t, `UPDATE persistent_servers SET name = 'PERSISTENT'`)

	response := f.convert(f.body())

	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	require.JSONEq(t, `{"error":"The server group name 'persistent' is reserved"}`, response.Body.String())
	assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM persistent_servers", 1)
	assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM server_groups", 0)
}
