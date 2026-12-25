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

type concurrentServerWrite struct {
	method, body string
	handler      func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
}

func (w concurrentServerWrite) serve(s *HTTPNetworkScopedRequest, id string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(w.method, "/v0/servers?server_id="+id, strings.NewReader(w.body))
	w.handler(s, response, request)
	return response
}

func TestServerConcurrentPatchesPreserveDisjointEdits(t *testing.T) {
	patch := func(body string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodPatch, body, (*HTTPNetworkScopedRequest).handlePatchServer}
	}
	merge := func(body string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodPatch, body, (*HTTPNetworkScopedRequest).handlePatchServerProperties}
	}
	remove := func(body string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodDelete, body, (*HTTPNetworkScopedRequest).handleDeleteServerProperties}
	}
	replace := func(body string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodPut, body, (*HTTPNetworkScopedRequest).handleUpdateServerProperties}
	}
	for _, test := range []struct {
		name              string
		first, second     concurrentServerWrite
		properties, state string
		maxPlayers        int64
	}{
		{"state then max players", patch(`{"state":"AVAILABLE"}`), patch(`{"max_players":42}`), `{"nested":{"keep":true}}`, "AVAILABLE", 42},
		{"max players then state", patch(`{"max_players":42}`), patch(`{"state":"AVAILABLE"}`), `{"nested":{"keep":true}}`, "AVAILABLE", 42},
		{"general property merges", patch(`{"state":"AVAILABLE","properties":{"a":1}}`), patch(`{"max_players":42,"properties":{"b":2}}`), `{"nested":{"keep":true},"a":1,"b":2}`, "AVAILABLE", 42},
		{"general then property merge", patch(`{"properties":{"a":1}}`), merge(`{"properties":{"b":2}}`), `{"nested":{"keep":true},"a":1,"b":2}`, "INGAME", 20},
		{"property merge then general", merge(`{"properties":{"a":1}}`), patch(`{"properties":{"b":2}}`), `{"nested":{"keep":true},"a":1,"b":2}`, "INGAME", 20},
		{"deep property merges", merge(`{"properties":{"nested":{"a":1}}}`), merge(`{"properties":{"nested":{"b":2}}}`), `{"nested":{"keep":true,"a":1,"b":2}}`, "INGAME", 20},
		{"general then delete", patch(`{"properties":{"a":1}}`), remove(`{"keys":["nested"]}`), `{"a":1}`, "INGAME", 20},
		{"merge then delete", merge(`{"properties":{"a":1}}`), remove(`{"keys":["nested"]}`), `{"a":1}`, "INGAME", 20},
		{"delete then merge", remove(`{"keys":["nested"]}`), merge(`{"properties":{"a":1}}`), `{"a":1}`, "INGAME", 20},
		{"replacement then merge", replace(`{"properties":{"a":1}}`), merge(`{"properties":{"b":2}}`), `{"a":1,"b":2}`, "INGAME", 20},
		{"replacement then delete", replace(`{"properties":{"a":1}}`), remove(`{"keys":["a"]}`), `{}`, "INGAME", 20},
		{"state then replacement", patch(`{"state":"AVAILABLE"}`), replace(`{"properties":{"a":1}}`), `{"a":1}`, "AVAILABLE", 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			fixture, err := seedPatchTimestampFixture(t.Context(), database.DB())
			require.NoError(t, err)
			_, err = database.DB().Exec(t.Context(), `UPDATE servers SET state = 'INGAME', properties = '{"nested":{"keep":true}}' WHERE id = $1`, fixture.serverID)
			require.NoError(t, err)
			// Pause the first write after it has read its input and locked the row.
			// Old code lets the second request read the stale row before its UPDATE
			// blocks; fixed code blocks before reading/merging the row instead.
			_, err = database.DB().Exec(t.Context(), `CREATE FUNCTION gate_server_write() RETURNS trigger AS $$ BEGIN PERFORM pg_advisory_xact_lock(7281202); RETURN NEW; END; $$ LANGUAGE plpgsql;
    CREATE TRIGGER gate_server_write BEFORE UPDATE ON servers FOR EACH ROW EXECUTE FUNCTION gate_server_write()`)
			require.NoError(t, err)
			gate, err := database.Pool().Acquire(t.Context())
			require.NoError(t, err)
			t.Cleanup(gate.Release)
			_, err = gate.Exec(t.Context(), `SELECT pg_advisory_lock(7281202)`)
			require.NoError(t, err)
			t.Cleanup(func() { _, _ = gate.Exec(context.Background(), `SELECT pg_advisory_unlock(7281202)`) })
			scoped := newPatchTimestampRequest(t, database.DB(), fixture.networkID, time.Now())
			first, second := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- test.first.serve(scoped, fixture.serverID.String()) }()
			waitForServerPatchWaiters(t, database.DB(), 1)
			go func() { second <- test.second.serve(scoped, fixture.serverID.String()) }()
			waitForServerPatchWaiters(t, database.DB(), 2)
			_, err = gate.Exec(t.Context(), `SELECT pg_advisory_unlock(7281202)`)
			require.NoError(t, err)
			for _, result := range []<-chan *httptest.ResponseRecorder{first, second} {
				select {
				case response := <-result:
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for server patch")
				}
			}
			persisted, err := db.New(database.DB()).GetServerByUniqueId(t.Context(), fixture.serverID)
			require.NoError(t, err)
			assert.Equal(t, test.state, persisted.State)
			assert.Equal(t, test.maxPlayers, persisted.MaxPlayers)
			assert.JSONEq(t, test.properties, string(persisted.Properties))
		})
	}
}

func waitForServerPatchWaiters(t *testing.T, database testsupport.DBTX, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var count int
		err := database.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND wait_event_type = 'Lock' AND query LIKE '%servers%'`).Scan(&count)
		require.NoError(t, err)
		return count >= want
	}, 5*time.Second, 10*time.Millisecond, "wait for %d blocked server patches", want)
}
