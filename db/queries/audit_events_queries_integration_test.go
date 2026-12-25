//go:build integration

package queries_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var auditBaseTime = time.Date(2026, time.October, 9, 12, 0, 0, 0, time.UTC)

type auditEventQueries interface {
	InsertAuditEvent(context.Context, db.InsertAuditEventParams) error
	ListAuditEvents(context.Context, db.ListAuditEventsParams) ([]db.AuditEvent, error)
	DeleteAuditEventsOlderThan(context.Context, db.DeleteAuditEventsOlderThanParams) (int64, error)
}

type auditFixture struct {
	database     testsupport.DBTX
	queries      auditEventQueries
	network      pgtype.UUID
	otherNetwork pgtype.UUID
}

func withAuditFixture(t *testing.T, test func(context.Context, auditFixture)) {
	t.Helper()
	ctx := t.Context()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		fixture := auditFixture{
			database:     database,
			queries:      db.New(database),
			network:      mustUUID("10000000-0000-0000-0000-0000000000b1"),
			otherNetwork: mustUUID("10000000-0000-0000-0000-0000000000b2"),
		}
		_, err := database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'audit-a'), ($2, 'audit-b')`,
			fixture.network, fixture.otherNetwork)
		require.NoError(t, err)
		test(ctx, fixture)
		return nil
	})
	require.NoError(t, err)
}

func auditEvent(network pgtype.UUID, id string, occurredAt time.Time) db.InsertAuditEventParams {
	return db.InsertAuditEventParams{
		ID:           mustUUID(id),
		NetworkID:    network,
		OccurredAt:   pgtype.Timestamptz{Time: occurredAt, Valid: true},
		ActorType:    "user",
		ActorID:      "user-1",
		Action:       "server_groups.update",
		ResourceType: "server_groups",
		ResourceID:   "group-1",
	}
}

func insertAuditEvents(ctx context.Context, t *testing.T, queries auditEventQueries, events ...db.InsertAuditEventParams) {
	t.Helper()
	for _, event := range events {
		require.NoError(t, queries.InsertAuditEvent(ctx, event))
	}
}

func auditEventIDs(events []db.AuditEvent) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	return ids
}

func auditText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: true}
}

func auditTime(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value, Valid: true}
}

func TestInsertAuditEventStoresEveryColumn(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		clientIP := netip.MustParseAddr("203.0.113.7")
		event := db.InsertAuditEventParams{
			ID:           mustUUID("a0000000-0000-0000-0000-000000000001"),
			NetworkID:    f.network,
			OccurredAt:   auditTime(auditBaseTime.Add(123456 * time.Microsecond)),
			ActorType:    "api_key",
			ActorID:      "key-1",
			ActorName:    auditText("deploy bot"),
			Action:       "server_groups.update",
			ResourceType: "server_groups",
			ResourceID:   "group-1",
			ResourceName: auditText("lobby"),
			Changes:      []byte(`{"maxServers":{"from":2,"to":4}}`),
			RequestID:    "request-1",
			ClientIp:     &clientIP,
		}
		insertAuditEvents(ctx, t, f.queries, event)

		events, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: f.network, PageLimit: 10})
		require.NoError(t, err)
		require.Len(t, events, 1)
		stored := events[0]
		require.Equal(t, event.ID, stored.ID)
		require.Equal(t, event.NetworkID, stored.NetworkID)
		require.True(t, event.OccurredAt.Time.Equal(stored.OccurredAt.Time), "microsecond precision is preserved")
		require.Equal(t, event.ActorType, stored.ActorType)
		require.Equal(t, event.ActorID, stored.ActorID)
		require.Equal(t, event.ActorName, stored.ActorName)
		require.Equal(t, event.Action, stored.Action)
		require.Equal(t, event.ResourceType, stored.ResourceType)
		require.Equal(t, event.ResourceID, stored.ResourceID)
		require.Equal(t, event.ResourceName, stored.ResourceName)
		require.JSONEq(t, string(event.Changes), string(stored.Changes))
		require.Equal(t, event.RequestID, stored.RequestID)
		require.NotNil(t, stored.ClientIp)
		require.Equal(t, clientIP, *stored.ClientIp)

		// Nullable snapshot columns stay NULL when omitted.
		minimal := auditEvent(f.network, "a0000000-0000-0000-0000-000000000002", auditBaseTime.Add(-time.Hour))
		insertAuditEvents(ctx, t, f.queries, minimal)
		events, err = f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: f.network, PageLimit: 10})
		require.NoError(t, err)
		require.Len(t, events, 2)
		require.Equal(t, minimal.ID, events[1].ID)
		require.False(t, events[1].ActorName.Valid)
		require.False(t, events[1].ResourceName.Valid)
		require.Nil(t, events[1].Changes)
		require.Nil(t, events[1].ClientIp)
		require.Empty(t, events[1].RequestID)

		duplicate := auditEvent(f.network, "a0000000-0000-0000-0000-000000000001", auditBaseTime)
		requireAuditOperationSQLState(t, f.database, "23505", func() error {
			return f.queries.InsertAuditEvent(ctx, duplicate)
		})
	})
}

func TestListAuditEventsOrdersNewestFirstAndPagesAcrossTimestampTies(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		tie := auditBaseTime
		// Insert out of order; three events share the same instant.
		insertAuditEvents(ctx, t, f.queries,
			auditEvent(f.network, "b0000000-0000-0000-0000-000000000002", tie),
			auditEvent(f.network, "b0000000-0000-0000-0000-000000000005", tie.Add(-time.Minute)),
			auditEvent(f.network, "b0000000-0000-0000-0000-000000000003", tie),
			auditEvent(f.network, "b0000000-0000-0000-0000-000000000004", tie.Add(time.Minute)),
			auditEvent(f.network, "b0000000-0000-0000-0000-000000000001", tie),
		)
		want := []pgtype.UUID{
			mustUUID("b0000000-0000-0000-0000-000000000004"),
			mustUUID("b0000000-0000-0000-0000-000000000003"),
			mustUUID("b0000000-0000-0000-0000-000000000002"),
			mustUUID("b0000000-0000-0000-0000-000000000001"),
			mustUUID("b0000000-0000-0000-0000-000000000005"),
		}

		all, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: f.network, PageLimit: 100})
		require.NoError(t, err)
		require.Equal(t, want, auditEventIDs(all), "newest first, id descending within a tie")

		// A page boundary inside the tie must neither skip nor repeat rows.
		var paged []pgtype.UUID
		params := db.ListAuditEventsParams{NetworkID: f.network, PageLimit: 2}
		for pages := 0; ; pages++ {
			require.Less(t, pages, 10, "paging must terminate")
			page, err := f.queries.ListAuditEvents(ctx, params)
			require.NoError(t, err)
			require.LessOrEqual(t, len(page), 2)
			paged = append(paged, auditEventIDs(page)...)
			if len(page) < 2 {
				break
			}
			last := page[len(page)-1]
			params.CursorOccurredAt = last.OccurredAt
			params.CursorID = last.ID
		}
		require.Equal(t, want, paged)

		// The cursor is exclusive: starting at the middle tie row returns only rows after it.
		after, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{
			NetworkID:        f.network,
			CursorOccurredAt: auditTime(tie),
			CursorID:         mustUUID("b0000000-0000-0000-0000-000000000002"),
			PageLimit:        100,
		})
		require.NoError(t, err)
		require.Equal(t, want[3:], auditEventIDs(after))
	})
}

func TestListAuditEventsAppliesEachFilter(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		base := auditEvent(f.network, "c0000000-0000-0000-0000-000000000001", auditBaseTime)

		earlier := auditEvent(f.network, "c0000000-0000-0000-0000-000000000002", auditBaseTime.Add(-time.Hour))

		otherAction := auditEvent(f.network, "c0000000-0000-0000-0000-000000000003", auditBaseTime.Add(-2*time.Hour))
		otherAction.Action = "servers.execute"

		otherResourceType := auditEvent(f.network, "c0000000-0000-0000-0000-000000000004", auditBaseTime.Add(-3*time.Hour))
		otherResourceType.ResourceType = "persistent_servers"

		otherResourceID := auditEvent(f.network, "c0000000-0000-0000-0000-000000000005", auditBaseTime.Add(-4*time.Hour))
		otherResourceID.ResourceID = "group-2"

		otherActor := auditEvent(f.network, "c0000000-0000-0000-0000-000000000006", auditBaseTime.Add(-5*time.Hour))
		otherActor.ActorType = "api_key"
		otherActor.ActorID = "key-1"

		insertAuditEvents(ctx, t, f.queries, base, earlier, otherAction, otherResourceType, otherResourceID, otherActor)

		testCases := []struct {
			name   string
			params db.ListAuditEventsParams
			want   []db.InsertAuditEventParams
		}{
			{
				name:   "no filters",
				params: db.ListAuditEventsParams{},
				want:   []db.InsertAuditEventParams{base, earlier, otherAction, otherResourceType, otherResourceID, otherActor},
			},
			{
				name:   "from is inclusive",
				params: db.ListAuditEventsParams{OccurredFrom: earlier.OccurredAt},
				want:   []db.InsertAuditEventParams{base, earlier},
			},
			{
				name:   "to is exclusive",
				params: db.ListAuditEventsParams{OccurredTo: earlier.OccurredAt},
				want:   []db.InsertAuditEventParams{otherAction, otherResourceType, otherResourceID, otherActor},
			},
			{
				name: "from and to together",
				params: db.ListAuditEventsParams{
					OccurredFrom: otherResourceID.OccurredAt,
					OccurredTo:   otherAction.OccurredAt,
				},
				want: []db.InsertAuditEventParams{otherResourceType, otherResourceID},
			},
			{
				name:   "action",
				params: db.ListAuditEventsParams{Action: auditText("servers.execute")},
				want:   []db.InsertAuditEventParams{otherAction},
			},
			{
				name:   "resource type",
				params: db.ListAuditEventsParams{ResourceType: auditText("persistent_servers")},
				want:   []db.InsertAuditEventParams{otherResourceType},
			},
			{
				name:   "resource id",
				params: db.ListAuditEventsParams{ResourceID: auditText("group-2")},
				want:   []db.InsertAuditEventParams{otherResourceID},
			},
			{
				name:   "actor id",
				params: db.ListAuditEventsParams{ActorID: auditText("key-1")},
				want:   []db.InsertAuditEventParams{otherActor},
			},
			{
				name: "filters combine with AND",
				params: db.ListAuditEventsParams{
					Action:     auditText("server_groups.update"),
					ResourceID: auditText("group-1"),
					ActorID:    auditText("user-1"),
				},
				want: []db.InsertAuditEventParams{base, earlier, otherResourceType},
			},
			{
				name:   "filter values match exactly",
				params: db.ListAuditEventsParams{Action: auditText("server_groups")},
				want:   nil,
			},
			{
				name:   "limit",
				params: db.ListAuditEventsParams{PageLimit: 2},
				want:   []db.InsertAuditEventParams{base, earlier},
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				params := testCase.params
				params.NetworkID = f.network
				if params.PageLimit == 0 {
					params.PageLimit = 100
				}
				events, err := f.queries.ListAuditEvents(ctx, params)
				require.NoError(t, err)
				want := make([]pgtype.UUID, 0, len(testCase.want))
				for _, event := range testCase.want {
					want = append(want, event.ID)
				}
				require.Equal(t, want, auditEventIDs(events))
			})
		}
	})
}

func TestListAuditEventsNeverReturnsAnotherNetworksEvents(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		own := auditEvent(f.network, "d0000000-0000-0000-0000-000000000001", auditBaseTime)
		foreign := auditEvent(f.otherNetwork, "d0000000-0000-0000-0000-000000000002", auditBaseTime)
		insertAuditEvents(ctx, t, f.queries, own, foreign)

		for _, testCase := range []struct {
			network pgtype.UUID
			want    pgtype.UUID
		}{
			{f.network, own.ID},
			{f.otherNetwork, foreign.ID},
		} {
			// Identical filters, including resource and actor, must not leak across networks.
			events, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{
				NetworkID:  testCase.network,
				ResourceID: auditText("group-1"),
				ActorID:    auditText("user-1"),
				PageLimit:  100,
			})
			require.NoError(t, err)
			require.Equal(t, []pgtype.UUID{testCase.want}, auditEventIDs(events))
		}

		events, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{
			NetworkID: mustUUID("10000000-0000-0000-0000-0000000000ff"),
			PageLimit: 100,
		})
		require.NoError(t, err)
		require.Empty(t, events)
	})
}

func TestDeleteAuditEventsOlderThanDeletesInBoundedBatchesAcrossNetworks(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		cutoff := auditBaseTime
		insertAuditEvents(ctx, t, f.queries,
			auditEvent(f.network, "e0000000-0000-0000-0000-000000000001", cutoff.Add(-72*time.Hour)),
			auditEvent(f.otherNetwork, "e0000000-0000-0000-0000-000000000002", cutoff.Add(-48*time.Hour)),
			auditEvent(f.network, "e0000000-0000-0000-0000-000000000003", cutoff.Add(-24*time.Hour)),
			auditEvent(f.otherNetwork, "e0000000-0000-0000-0000-000000000004", cutoff.Add(-2*time.Hour)),
			auditEvent(f.network, "e0000000-0000-0000-0000-000000000005", cutoff.Add(-time.Microsecond)),
			auditEvent(f.network, "e0000000-0000-0000-0000-000000000006", cutoff),
			auditEvent(f.otherNetwork, "e0000000-0000-0000-0000-000000000007", cutoff.Add(time.Hour)),
		)
		params := db.DeleteAuditEventsOlderThanParams{Cutoff: auditTime(cutoff), BatchSize: 2}

		var deleted []int64
		for range 4 {
			count, err := f.queries.DeleteAuditEventsOlderThan(ctx, params)
			require.NoError(t, err)
			deleted = append(deleted, count)
		}
		require.Equal(t, []int64{2, 2, 1, 0}, deleted, "each batch is bounded and the last one comes back short")

		var remaining []pgtype.UUID
		for _, network := range []pgtype.UUID{f.network, f.otherNetwork} {
			events, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: network, PageLimit: 100})
			require.NoError(t, err)
			remaining = append(remaining, auditEventIDs(events)...)
		}
		require.Equal(t, []pgtype.UUID{
			mustUUID("e0000000-0000-0000-0000-000000000006"),
			mustUUID("e0000000-0000-0000-0000-000000000007"),
		}, remaining, "events at or after the cutoff survive")
	})
}

func TestDeleteAuditEventsOlderThanRemovesOldestFirst(t *testing.T) {
	withAuditFixture(t, func(ctx context.Context, f auditFixture) {
		cutoff := auditBaseTime
		insertAuditEvents(ctx, t, f.queries,
			auditEvent(f.network, "f0000000-0000-0000-0000-000000000001", cutoff.Add(-time.Hour)),
			auditEvent(f.network, "f0000000-0000-0000-0000-000000000002", cutoff.Add(-3*time.Hour)),
			auditEvent(f.network, "f0000000-0000-0000-0000-000000000003", cutoff.Add(-2*time.Hour)),
		)
		count, err := f.queries.DeleteAuditEventsOlderThan(ctx, db.DeleteAuditEventsOlderThanParams{
			Cutoff:    auditTime(cutoff),
			BatchSize: 1,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), count)
		events, err := f.queries.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: f.network, PageLimit: 100})
		require.NoError(t, err)
		require.Equal(t, []pgtype.UUID{
			mustUUID("f0000000-0000-0000-0000-000000000001"),
			mustUUID("f0000000-0000-0000-0000-000000000003"),
		}, auditEventIDs(events))
	})
}

func requireAuditOperationSQLState(t *testing.T, database testsupport.DBTX, code string, operation func() error) {
	t.Helper()
	ctx := t.Context()
	_, err := database.Exec(ctx, "SAVEPOINT audit_expected_operation_error")
	require.NoError(t, err)
	err = operation()
	var postgresError *pgconn.PgError
	require.ErrorAs(t, err, &postgresError)
	require.Equal(t, code, postgresError.Code)
	_, err = database.Exec(ctx, "ROLLBACK TO SAVEPOINT audit_expected_operation_error")
	require.NoError(t, err)
}
