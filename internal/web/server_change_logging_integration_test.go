//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"controller-v2/internal/wideevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestServerMutationRequestLogsChanges(t *testing.T) {
	tests := []serverEventAtomicityCase{
		{name: "replace properties", method: http.MethodPut, path: "/v0/servers/properties?server_id=" + serverEventAtomicityServerID, body: `{"properties":{"alpha":"new"}}`, handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties},
		{name: "patch properties", method: http.MethodPatch, path: "/v0/servers/properties?server_id=" + serverEventAtomicityServerID, body: `{"properties":{"alpha":"new"}}`, handler: (*HTTPNetworkScopedRequest).handlePatchServerProperties},
		{name: "delete properties", method: http.MethodDelete, path: "/v0/servers/properties?server_id=" + serverEventAtomicityServerID, body: `{"keys":["alpha"]}`, handler: (*HTTPNetworkScopedRequest).handleDeleteServerProperties},
		{name: "patch server", method: http.MethodPatch, path: "/v0/servers?server_id=" + serverEventAtomicityServerID, body: `{"max_players":40}`, handler: (*HTTPNetworkScopedRequest).handlePatchServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			require.NoError(t, seedServerEventAtomicityFixture(t, database.DB()))
			_, err = database.DB().Exec(t.Context(), "UPDATE server_groups SET workflows_config = '{}' WHERE id = $1", serverEventAtomicityGroupID)
			require.NoError(t, err)
			scoped, _ := newServerEventAtomicityRequest(t, database)

			for _, changed := range []bool{true, false} {
				event := wideevent.NewHTTPEvent(tt.method, tt.path)
				recorder := exerciseServerEventAtomicityHandlerWithContext(t, scoped, tt, wideevent.WithEvent(t.Context(), event))
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				fields := zapcore.NewMapObjectEncoder()
				for _, field := range event.ToFields() {
					field.AddTo(fields)
				}
				assert.Equal(t, changed, fields.Fields["changed"])
				raw, err := json.Marshal(fields.Fields["changes"])
				require.NoError(t, err)
				propertyKeys, err := json.Marshal(fields.Fields["changed_property_keys"])
				require.NoError(t, err)
				wantChanges, wantPropertyKeys := "{}", "[]"
				if changed {
					switch tt.name {
					case "patch server":
						wantChanges = `{"max_players":{"before":20,"after":40}}`
					case "replace properties":
						wantPropertyKeys = `["alpha","remove"]`
					default:
						wantPropertyKeys = `["alpha"]`
					}
				}
				assert.JSONEq(t, wantChanges, string(raw))
				assert.JSONEq(t, wantPropertyKeys, string(propertyKeys))
			}
		})
	}
}
