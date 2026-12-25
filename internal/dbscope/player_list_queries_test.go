package dbscope

import (
	"context"
	"errors"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestPlayerListPlanningIsScopedToFilteredList(t *testing.T) {
	networkID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	database := &recordingQueryDBTX{}
	queries := NewPlayerListQueries(database)
	_, err := queries.ListNetworkPlayers(t.Context(), db.ListNetworkPlayersParams{
		NetworkID: networkID, Search: "O'Brien_%", PresenceMode: "any",
		SortBy: "last_seen", SortOrder: "desc", PageLimit: 50,
	})
	require.ErrorIs(t, err, errRecordedQuery)
	require.Equal(t, pgx.QueryExecModeExec, database.args[0])
	require.Equal(t, networkID, database.args[1])
	require.Equal(t, "O'Brien_%", database.args[2])
	require.NotContains(t, database.sql, "O'Brien_%", "search stays a bound value")

	_, err = queries.CountNetworkPlayers(t.Context(), db.CountNetworkPlayersParams{
		NetworkID: networkID, PresenceMode: "any",
	})
	require.ErrorIs(t, err, errRecordedQuery)
	require.Equal(t, networkID, database.args[0], "count retains normal planning")
}

var errRecordedQuery = errors.New("recorded query")

type recordingQueryDBTX struct {
	sql  string
	args []any
}

func (r *recordingQueryDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (r *recordingQueryDBTX) Query(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	r.sql = sql
	r.args = args
	return nil, errRecordedQuery
}

func (r *recordingQueryDBTX) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	r.sql = sql
	r.args = args
	return errorRow{err: errRecordedQuery}
}

type errorRow struct {
	err error
}

func (r errorRow) Scan(...any) error {
	return r.err
}
