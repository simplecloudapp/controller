package web

import (
	"context"
	"errors"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// countingAuditRecorderDBTX counts the API key name lookups and inserts.
type countingAuditRecorderDBTX struct {
	*auditRecorderDBTX
	lookups int
	inserts int
}

func (d *countingAuditRecorderDBTX) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	d.lookups++
	return d.auditRecorderDBTX.QueryRow(ctx, query, args...)
}

func (d *countingAuditRecorderDBTX) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	d.inserts++
	return d.auditRecorderDBTX.Exec(ctx, query, args...)
}

func newCountingAuditRecorderRequest(t *testing.T, inner *auditRecorderDBTX) (*countingAuditRecorderDBTX, *HTTPNetworkScopedRequest) {
	t.Helper()
	dbtx := &countingAuditRecorderDBTX{auditRecorderDBTX: inner}
	scope, err := networkscope.NewFactory(dbtx, nil).ForNetwork(auditTestNetworkID)
	require.NoError(t, err)
	scoped, _ := newAuditRecorderRequest(t, inner, AuthResult{IsFullAccess: true, AuthMethod: "password", APIKeyID: auditTestAPIKeyID})
	scoped.scope = scope
	scoped.queries = scope.Queries()
	return dbtx, scoped
}

func TestRecordAuditEventLooksUpTheAPIKeyOncePerRequest(t *testing.T) {
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{keyName: pgtype.Text{String: "CI deploy", Valid: true}})

	for range 3 {
		require.NoError(t, scoped.recordAuditEvent(t.Context(), scoped.queries, auditTestDraft()))
	}

	require.Equal(t, 1, dbtx.lookups, "the key name is looked up for the first event only")
	require.Equal(t, 3, dbtx.inserts)
	require.Equal(t, &audit.Actor{Type: audit.ActorAPIKey, ID: auditTestAPIKeyID, Name: "CI deploy"}, scoped.auditActor)
}

func TestRecordAuditEventRetriesAFailedActorLookup(t *testing.T) {
	lookupErr := errors.New("database unavailable")
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{lookupErr: lookupErr})

	for range 2 {
		err := scoped.recordAuditEvent(t.Context(), scoped.queries, auditTestDraft())
		require.ErrorIs(t, err, errAuditRecordFailed, "every event fails the same way")
		require.ErrorContains(t, err, lookupErr.Error())
	}

	require.Equal(t, 2, dbtx.lookups, "a failed lookup is not kept")
	require.Zero(t, dbtx.inserts)
	require.Nil(t, scoped.auditActor)
}

func TestRecordAuditEventsInsertsAllDraftsInOneStatement(t *testing.T) {
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{keyName: pgtype.Text{String: "CI deploy", Valid: true}})
	second := auditTestDraft()
	second.Resource.ID = "group-2"

	require.NoError(t, scoped.recordAuditEvents(t.Context(), scoped.queries, []audit.Draft{auditTestDraft(), second}))

	require.Equal(t, 1, dbtx.lookups)
	require.Equal(t, 1, dbtx.inserts, "one statement for both events")
	var batch db.InsertAuditEventsParams
	setFieldsFromArgs(t, &batch, dbtx.insertArgs)
	require.Equal(t, mustScanUUID(t, auditTestNetworkID), batch.NetworkID)
	require.Equal(t, pgtype.Timestamptz{Time: auditTestTime, Valid: true}, batch.OccurredAt)
	require.Equal(t, auditTestAPIKeyID, batch.ActorID)
	require.Equal(t, pgtype.Text{String: "CI deploy", Valid: true}, batch.ActorName)
	require.Equal(t, []string{"group-1", "group-2"}, batch.ResourceIds)
	require.Equal(t, []string{"server_groups.update", "server_groups.update"}, batch.Actions)
	require.Len(t, batch.Changes, 2)
	require.JSONEq(t, `{"max_servers": {"from": 2, "to": 4}}`, batch.Changes[0])
}

func TestRecordAuditEventsFailsWithoutPartialInserts(t *testing.T) {
	for _, test := range []struct {
		name        string
		dbtx        *auditRecorderDBTX
		drafts      []audit.Draft
		wantInserts int
	}{
		{name: "failed insert", dbtx: &auditRecorderDBTX{insertErr: errors.New("insert failed")}, drafts: []audit.Draft{auditTestDraft()}, wantInserts: 1},
		{name: "failed actor lookup", dbtx: &auditRecorderDBTX{lookupErr: errors.New("lookup failed")}, drafts: []audit.Draft{auditTestDraft()}},
		{name: "invalid draft", dbtx: &auditRecorderDBTX{}, drafts: []audit.Draft{auditTestDraft(), {Action: "plugins.create"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbtx, scoped := newCountingAuditRecorderRequest(t, test.dbtx)

			err := scoped.recordAuditEvents(t.Context(), scoped.queries, test.drafts)

			require.ErrorContains(t, err, "record audit events")
			require.Equal(t, test.wantInserts, dbtx.inserts)
		})
	}
}

func TestRecordAuditEventSkipsAnUpdateThatChangesNothing(t *testing.T) {
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{})
	unchanged := auditTestDraft()
	unchanged.After = unchanged.Before

	require.NoError(t, scoped.recordAuditEvent(t.Context(), scoped.queries, unchanged))

	require.Zero(t, dbtx.inserts)
}

func TestRecordAuditEventsLeavesOutUpdatesThatChangeNothing(t *testing.T) {
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{})
	unchanged := auditTestDraft()
	unchanged.Resource.ID = "group-2"
	unchanged.After = unchanged.Before

	require.NoError(t, scoped.recordAuditEvents(t.Context(), scoped.queries, []audit.Draft{unchanged, auditTestDraft()}))

	require.Equal(t, 1, dbtx.inserts)
	var batch db.InsertAuditEventsParams
	setFieldsFromArgs(t, &batch, dbtx.insertArgs)
	require.Equal(t, []string{"group-1"}, batch.ResourceIds)

	require.NoError(t, scoped.recordAuditEvents(t.Context(), scoped.queries, []audit.Draft{unchanged}))
	require.Equal(t, 1, dbtx.inserts, "a batch of only no-ops inserts nothing")
}

func TestRecordAuditEventsWithoutDraftsDoesNothing(t *testing.T) {
	dbtx, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{})

	require.NoError(t, scoped.recordAuditEvents(t.Context(), scoped.queries, nil))

	require.Zero(t, dbtx.lookups)
	require.Zero(t, dbtx.inserts)
}

func TestAuditRecordErrorsNeverUnwrapToTheDatabaseError(t *testing.T) {
	duplicate := &pgconn.PgError{Code: uniqueViolationCode, Message: "duplicate key value violates unique constraint \"audit_events_pkey\""}
	for _, test := range []struct {
		name   string
		record func(*HTTPNetworkScopedRequest) error
	}{
		{name: "single", record: func(s *HTTPNetworkScopedRequest) error {
			return s.recordAuditEvent(t.Context(), s.queries, auditTestDraft())
		}},
		{name: "batch", record: func(s *HTTPNetworkScopedRequest) error {
			return s.recordAuditEvents(t.Context(), s.queries, []audit.Draft{auditTestDraft()})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, scoped := newCountingAuditRecorderRequest(t, &auditRecorderDBTX{insertErr: duplicate})

			err := test.record(scoped)

			require.ErrorIs(t, err, errAuditRecordFailed)
			var pgErr *pgconn.PgError
			require.NotErrorAs(t, err, &pgErr, "the insert's unique violation must stay hidden")
			require.False(t, isUniqueViolation(err))
			require.NoError(t, errors.Unwrap(err), "nothing unwraps from the error")
			require.Contains(t, err.Error(), "audit_events_pkey", "the cause stays in the message for logs")
		})
	}
}
