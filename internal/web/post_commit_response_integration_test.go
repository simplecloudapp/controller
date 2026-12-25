//go:build integration

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingQueryExecutor struct {
	pool              *pgxpool.Pool
	queryRowMarker    string
	matchingQueryRows int
}

func (e *countingQueryExecutor) Exec(
	ctx context.Context,
	query string,
	arguments ...interface{},
) (pgconn.CommandTag, error) {
	return e.pool.Exec(ctx, query, arguments...)
}

func (e *countingQueryExecutor) Query(
	ctx context.Context,
	query string,
	arguments ...interface{},
) (pgx.Rows, error) {
	return e.pool.Query(ctx, query, arguments...)
}

func (e *countingQueryExecutor) QueryRow(
	ctx context.Context,
	query string,
	arguments ...interface{},
) pgx.Row {
	if strings.Contains(query, e.queryRowMarker) {
		e.matchingQueryRows++
	}
	return e.pool.QueryRow(ctx, query, arguments...)
}

func TestPersistentServerPropertyWritesDoNotReadAgainAfterCommit(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		body    string
		handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	}{
		{
			name:    "replace",
			method:  http.MethodPut,
			body:    `{"properties":{"replaced":true}}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServerProperties,
		},
		{
			name:    "patch",
			method:  http.MethodPatch,
			body:    `{"properties":{"patched":true}}`,
			handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties,
		},
		{
			name:    "delete",
			method:  http.MethodDelete,
			body:    `{"keys":["missing"]}`,
			handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties,
		},
	}

	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			networkID := []string{
				"41000000-0000-0000-0000-000000000015",
				"41000000-0000-0000-0000-000000000016",
				"41000000-0000-0000-0000-000000000017",
			}[index]
			require.NoError(t, seedPersistentServerAtomicityFixture(
				t.Context(),
				database.DB(),
				networkID,
				"properties-"+test.name,
			))

			scoped := newPersistentServerAtomicityRequest(t, database, networkID)
			counter := &countingQueryExecutor{
				pool:           database.Pool(),
				queryRowMarker: "-- name: GetPersistentServerByUniqueIdAndNetwork :one",
			}
			countedScope, err := networkscope.NewFactory(counter, nil).ForNetwork(networkID)
			require.NoError(t, err)
			scoped.queries = countedScope.Queries()

			response := exercisePersistentServerAtomicityHandler(
				scoped,
				test.method,
				"/v0/persistent-servers/properties?persistent_server_id="+persistentServerAtomicityRecordID,
				test.body,
				test.handler,
			)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Equal(t, 1, counter.matchingQueryRows, "the response must not depend on a post-commit reload")
		})
	}
}

// deleteBeforeWriteTransaction deletes the fixture's persistent server after
// the handler has loaded it and just before its write transaction begins.
type deleteBeforeWriteTransaction struct {
	pool   *pgxpool.Pool
	begins int
}

func (b *deleteBeforeWriteTransaction) Begin(ctx context.Context) (pgx.Tx, error) {
	b.begins++
	if _, err := b.pool.Exec(ctx, `DELETE FROM persistent_servers WHERE id = $1`, persistentServerAtomicityRecordID); err != nil {
		return nil, err
	}
	return b.pool.Begin(ctx)
}

func TestPersistentServerPropertyWritesReturnNotFoundWhenServerDisappearsBeforeUpdate(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		body    string
		handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	}{
		{
			name:    "replace",
			method:  http.MethodPut,
			body:    `{"properties":{"replaced":true}}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServerProperties,
		},
		{
			name:    "patch",
			method:  http.MethodPatch,
			body:    `{"properties":{"patched":true}}`,
			handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties,
		},
		{
			name:    "delete",
			method:  http.MethodDelete,
			body:    `{"keys":["missing"]}`,
			handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties,
		},
	}

	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			networkID := []string{
				"41000000-0000-0000-0000-000000000018",
				"41000000-0000-0000-0000-000000000019",
				"41000000-0000-0000-0000-000000000020",
			}[index]
			require.NoError(t, seedPersistentServerAtomicityFixture(
				t.Context(),
				database.DB(),
				networkID,
				"properties-disappears-"+test.name,
			))

			scoped := newPersistentServerAtomicityRequest(t, database, networkID)
			beginner := &deleteBeforeWriteTransaction{pool: database.Pool()}
			scoped.txBeginner = beginner

			response := exercisePersistentServerAtomicityHandler(
				scoped,
				test.method,
				"/v0/persistent-servers/properties?persistent_server_id="+persistentServerAtomicityRecordID,
				test.body,
				test.handler,
			)

			assertNetworkHandlerJSON(t, response, http.StatusNotFound, map[string]any{"error": "Persistent server not found"})
			assert.Equal(t, 1, beginner.begins)
		})
	}
}

func TestStopServerDoesNotReadAgainAfterAcceptingStop(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	require.NoError(t, seedServerEventAtomicityFixture(t, database.DB()))
	_, err = database.DB().Exec(t.Context(), `
		UPDATE server_groups
		SET workflows_config = '{"when":{"start":[],"stop":[]},"manual":[]}'
		WHERE id = $1`,
		serverEventAtomicityGroupID,
	)
	require.NoError(t, err)

	scoped, _ := newServerEventAtomicityRequest(t, database)
	counter := &countingQueryExecutor{
		pool:           database.Pool(),
		queryRowMarker: "-- name: GetServerByUniqueIdAndNetwork :one",
	}
	countedScope, err := networkscope.NewFactory(counter, nil).ForNetwork(serverEventAtomicityNetworkID)
	require.NoError(t, err)
	scoped.queries = countedScope.Queries()
	scoped.stopService = server.NewStopService(noopStopDispatcher{}, scoped.metadataStore, scoped.publisher)

	response := exerciseServerEventAtomicityHandler(t, scoped, serverEventAtomicityCase{
		method:  http.MethodDelete,
		path:    "/v0/servers?server_id=" + serverEventAtomicityServerID,
		handler: (*HTTPNetworkScopedRequest).handleStopServer,
	})

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, 1, counter.matchingQueryRows, "the response must not depend on a post-acceptance reload")
}

type noopStopDispatcher struct{}

func (noopStopDispatcher) DispatchStopRequests(context.Context, string, []string) {}
