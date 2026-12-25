package dbscope

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var errRecordedAuditQuery = errors.New("recorded audit query")

type recordingAuditDBTX struct {
	calls     int
	arguments []interface{}
}

func (r *recordingAuditDBTX) Exec(_ context.Context, _ string, arguments ...interface{}) (pgconn.CommandTag, error) {
	r.calls++
	r.arguments = arguments
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (r *recordingAuditDBTX) Query(_ context.Context, _ string, arguments ...interface{}) (pgx.Rows, error) {
	r.calls++
	r.arguments = arguments
	return nil, errRecordedAuditQuery
}

func (r *recordingAuditDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	panic("audit event queries must not use QueryRow")
}

func TestListAuditEventsRejectsIncompleteCursorWithoutQuerying(t *testing.T) {
	t.Parallel()

	cursorTime := pgtype.Timestamptz{Time: time.Date(2026, time.October, 9, 0, 0, 0, 0, time.UTC), Valid: true}
	cursorID := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000003")
	for _, test := range []struct {
		name   string
		params db.ListAuditEventsParams
	}{
		{name: "time without id", params: db.ListAuditEventsParams{CursorOccurredAt: cursorTime}},
		{name: "id without time", params: db.ListAuditEventsParams{CursorID: cursorID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dbtx := &recordingAuditDBTX{}
			_, err := NewNetworkQueries(dbtx, uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")).
				ListAuditEvents(t.Context(), test.params)

			require.ErrorIs(t, err, ErrIncompleteAuditEventCursor)
			require.Zero(t, dbtx.calls)
		})
	}

	dbtx := &recordingAuditDBTX{}
	_, err := NewNetworkQueries(dbtx, uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")).
		ListAuditEvents(t.Context(), db.ListAuditEventsParams{CursorOccurredAt: cursorTime, CursorID: cursorID})
	require.ErrorIs(t, err, errRecordedAuditQuery, "a complete cursor reaches the database")
}

func TestInsertAuditEventsRejectsMixedOriginsWithoutQuerying(t *testing.T) {
	t.Parallel()

	network := uuidToPgUUID(t, "00000000-0000-0000-0000-000000000001")
	base := db.InsertAuditEventParams{ActorType: "user", ActorID: "user-1", RequestID: "request-1"}
	otherActor := base
	otherActor.ActorID = "user-2"
	dbtx := &recordingAuditDBTX{}

	err := NewNetworkQueries(dbtx, network).InsertAuditEvents(t.Context(), []db.InsertAuditEventParams{base, otherActor})

	require.ErrorIs(t, err, ErrMixedAuditEventBatch)
	require.Zero(t, dbtx.calls)
	require.NoError(t, NewNetworkQueries(dbtx, network).InsertAuditEvents(t.Context(), nil))
	require.Zero(t, dbtx.calls, "no events run no statement")
}
