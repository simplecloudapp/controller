package web

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// A merge or delete must start from the properties of the row it locks, not
// from an earlier unlocked read that a concurrent write has since replaced.
func TestPersistentServerPropertyMutationsStartFromTheLockedRow(t *testing.T) {
	for _, test := range []struct {
		name string
		call persistentServerHandlerCall
		want string
	}{
		{
			name: "merge",
			call: persistentServerHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties, method: http.MethodPatch, query: persistentTestQuery, body: `{"properties": {"mine": 1}}`},
			want: `{"stale": true, "concurrent": true, "mine": 1}`,
		},
		{
			name: "delete",
			call: persistentServerHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties, method: http.MethodDelete, query: persistentTestQuery, body: `{"keys": ["stale"]}`},
			want: `{"concurrent": true}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)
			d.server.Properties = []byte(`{"stale": true}`)
			d.locked.Properties = []byte(`{"stale": true, "concurrent": true}`)

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, []string{
				"GetPersistentServerByUniqueIdAndNetwork",
				"Begin", "GetPersistentServerByUniqueIdAndNetworkForUpdate", "UpdatePersistentServerPropertiesByNetwork", "Commit",
			}, d.log)
			require.Len(t, d.storedProperties, 1)
			require.JSONEq(t, test.want, string(d.storedProperties[0]), "the concurrent write must survive")
		})
	}
}

func TestPersistentServerPropertyMutationsRejectWithoutWriting(t *testing.T) {
	d := newPersistentServerHandlerDB(t)
	d.locked.Properties = []byte(`["not an object"]`)
	call := persistentServerHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties, method: http.MethodPatch, query: persistentTestQuery, body: `{"properties": {"mine": 1}}`}

	response := call.serve(t, d.request())

	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	require.Empty(t, d.storedProperties)
	require.Equal(t, "Rollback", d.log[len(d.log)-1])
}
