//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type groupPartialWrite struct {
	method  string
	body    string
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
}

func (w groupPartialWrite) serve(s *HTTPNetworkScopedRequest, id string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(w.method, "/v0/server-groups?server_group_id="+id, strings.NewReader(w.body))
	w.handler(s, response, request)
	return response
}

func TestServerGroupPropertyWritesPreserveOtherFields(t *testing.T) {
	for _, write := range []groupPartialWrite{
		{http.MethodPut, `{"properties":{"replacement":true}}`, (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties},
		{http.MethodPatch, `{"properties":{"nested":{"added":true}}}`, (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties},
		{http.MethodDelete, `{"keys":["remove"]}`, (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties},
	} {
		t.Run(write.method, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				_, err = database.Exec(t.Context(), `UPDATE server_groups SET priority = 37, properties = '{"remove":true,"nested":{"keep":true}}' WHERE id = $1`, fixture.serverGroupID)
				require.NoError(t, err)
				before, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				response := write.serve(scoped, fixture.serverGroupID.String())
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				after, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err)
				assert.Equal(t, int32(37), after.Priority)
				after.Properties, after.UpdatedAt = before.Properties, before.UpdatedAt
				assert.Equal(t, before, after, "properties writes must preserve every unrelated field")
				return nil
			}))
		})
	}
}

func TestServerGroupConcurrentPartialWritesPreserveDisjointEdits(t *testing.T) {
	patch := (*HTTPNetworkScopedRequest).handlePatchServerGroup
	merge := (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties
	replace := (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties
	remove := (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties
	for _, test := range []struct {
		name          string
		first, second groupPartialWrite
		properties    string
		priority      int32
		maxPlayers    int32
	}{
		{"general patches", groupPartialWrite{http.MethodPatch, `{"priority":71}`, patch}, groupPartialWrite{http.MethodPatch, `{"max_players":42}`, patch}, `{"remove":true,"nested":{"keep":true}}`, 71, 42},
		{"deep property merges", groupPartialWrite{http.MethodPatch, `{"properties":{"nested":{"a":1}}}`, merge}, groupPartialWrite{http.MethodPatch, `{"properties":{"nested":{"b":2}}}`, merge}, `{"remove":true,"nested":{"keep":true,"a":1,"b":2}}`, 37, 20},
		{"merge then delete", groupPartialWrite{http.MethodPatch, `{"properties":{"nested":{"a":1}}}`, merge}, groupPartialWrite{http.MethodDelete, `{"keys":["remove"]}`, remove}, `{"nested":{"keep":true,"a":1}}`, 37, 20},
		{"delete then merge", groupPartialWrite{http.MethodDelete, `{"keys":["remove"]}`, remove}, groupPartialWrite{http.MethodPatch, `{"properties":{"nested":{"a":1}}}`, merge}, `{"nested":{"keep":true,"a":1}}`, 37, 20},
		{"general then replacement", groupPartialWrite{http.MethodPatch, `{"priority":71}`, patch}, groupPartialWrite{http.MethodPut, `{"properties":{"replacement":true}}`, replace}, `{"replacement":true}`, 71, 20},
		{"replacement then general", groupPartialWrite{http.MethodPut, `{"properties":{"replacement":true}}`, replace}, groupPartialWrite{http.MethodPatch, `{"priority":71}`, patch}, `{"replacement":true}`, 71, 20},
		{"property merge then general merge", groupPartialWrite{http.MethodPatch, `{"properties":{"nested":{"a":1}}}`, merge}, groupPartialWrite{http.MethodPatch, `{"properties":{"other":2}}`, patch}, `{"remove":true,"nested":{"keep":true,"a":1},"other":2}`, 37, 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			fixture, err := seedPatchTimestampFixture(t.Context(), database.DB())
			require.NoError(t, err)
			_, err = database.DB().Exec(t.Context(), `UPDATE server_groups SET priority = 37, properties = '{"remove":true,"nested":{"keep":true}}' WHERE id = $1`, fixture.serverGroupID)
			require.NoError(t, err)
			// Pause the first write after it has read its input and locked the row.
			// Old code lets the second request read the stale row before its UPDATE
			// blocks; fixed code blocks before reading/merging the row instead.
			_, err = database.DB().Exec(t.Context(), `CREATE FUNCTION gate_group_write() RETURNS trigger AS $$ BEGIN PERFORM pg_advisory_xact_lock(7281201); RETURN NEW; END; $$ LANGUAGE plpgsql;
    CREATE TRIGGER gate_group_write BEFORE UPDATE ON server_groups FOR EACH ROW EXECUTE FUNCTION gate_group_write()`)
			require.NoError(t, err)
			gate, err := database.Pool().Acquire(t.Context())
			require.NoError(t, err)
			t.Cleanup(gate.Release)
			_, err = gate.Exec(t.Context(), `SELECT pg_advisory_lock(7281201)`)
			require.NoError(t, err)
			t.Cleanup(func() { _, _ = gate.Exec(context.Background(), `SELECT pg_advisory_unlock(7281201)`) })
			scoped := newPatchTimestampRequest(t, database.DB(), fixture.networkID, time.Now())
			first, second := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- test.first.serve(scoped, fixture.serverGroupID.String()) }()
			waitForGroupPartialWriteWaiters(t, database.DB(), 1)
			go func() { second <- test.second.serve(scoped, fixture.serverGroupID.String()) }()
			waitForGroupPartialWriteWaiters(t, database.DB(), 2)
			_, err = gate.Exec(t.Context(), `SELECT pg_advisory_unlock(7281201)`)
			require.NoError(t, err)
			for _, result := range []<-chan *httptest.ResponseRecorder{first, second} {
				select {
				case response := <-result:
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for group write")
				}
			}
			persisted, err := db.New(database.DB()).GetServerGroup(t.Context(), fixture.serverGroupID)
			require.NoError(t, err)
			assert.Equal(t, test.priority, persisted.Priority)
			assert.Equal(t, test.maxPlayers, persisted.MaxPlayers)
			assert.JSONEq(t, test.properties, string(persisted.Properties))
		})
	}
}

func waitForGroupPartialWriteWaiters(t *testing.T, database testsupport.DBTX, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var count int
		err := database.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND wait_event_type = 'Lock' AND query LIKE '%server_groups%'`).Scan(&count)
		require.NoError(t, err)
		return count >= want
	}, 5*time.Second, 10*time.Millisecond, "wait for %d blocked group writers", want)
}
