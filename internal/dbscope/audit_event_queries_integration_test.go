//go:build integration

package dbscope

import (
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestAuditEventQueriesNeverCrossNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		event := func(id int, network pgtype.UUID, occurredAt time.Time) db.InsertAuditEventParams {
			return db.InsertAuditEventParams{
				ID:           fixtureUUID(t, id),
				NetworkID:    network,
				OccurredAt:   pgtype.Timestamptz{Time: occurredAt, Valid: true},
				ActorType:    "user",
				ActorID:      "shared-actor",
				Action:       "server_groups.update",
				ResourceType: "server_groups",
				ResourceID:   "shared-resource",
			}
		}

		// The scope overrides a caller-supplied network on insert.
		require.NoError(t, f.owner.InsertAuditEvent(ctx, event(901, f.otherNetwork, fixedFixtureTime())))
		require.NoError(t, f.owner.InsertAuditEvent(ctx, event(902, f.ownerNetwork, fixedFixtureTime().Add(-time.Minute))))
		require.NoError(t, f.other.InsertAuditEvent(ctx, event(903, f.ownerNetwork, fixedFixtureTime())))

		// The scope overrides a caller-supplied network on list, even with matching filters.
		ownerEvents, err := f.owner.ListAuditEvents(ctx, db.ListAuditEventsParams{
			NetworkID: f.otherNetwork,
			ActorID:   pgtype.Text{String: "shared-actor", Valid: true},
			PageLimit: 100,
		})
		require.NoError(t, err)
		require.Len(t, ownerEvents, 2)
		require.Equal(t, fixtureUUID(t, 901), ownerEvents[0].ID)
		require.Equal(t, fixtureUUID(t, 902), ownerEvents[1].ID)
		for _, stored := range ownerEvents {
			require.Equal(t, f.ownerNetwork, stored.NetworkID)
		}

		otherEvents, err := f.other.ListAuditEvents(ctx, db.ListAuditEventsParams{NetworkID: f.ownerNetwork, PageLimit: 100})
		require.NoError(t, err)
		require.Len(t, otherEvents, 1)
		require.Equal(t, fixtureUUID(t, 903), otherEvents[0].ID)
		require.Equal(t, f.otherNetwork, otherEvents[0].NetworkID)

		// A cursor from one network's page does not reveal the other network's rows.
		paged, err := f.owner.ListAuditEvents(ctx, db.ListAuditEventsParams{
			CursorOccurredAt: ownerEvents[0].OccurredAt,
			CursorID:         ownerEvents[0].ID,
			PageLimit:        100,
		})
		require.NoError(t, err)
		require.Len(t, paged, 1)
		require.Equal(t, fixtureUUID(t, 902), paged[0].ID)

		_, err = f.owner.ListAuditEvents(ctx, db.ListAuditEventsParams{CursorID: ownerEvents[0].ID, PageLimit: 100})
		require.ErrorIs(t, err, ErrIncompleteAuditEventCursor)
	})
}

func TestNetworkPasswordNameNeverCrossesNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		named, unnamed, inactive := fixtureUUID(t, 911), fixtureUUID(t, 912), fixtureUUID(t, 913)
		f.exec(t, `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, name, active)
			VALUES ($1, $4, 'hash-named', 'CI deploy', TRUE),
			       ($2, $4, 'hash-unnamed', NULL, TRUE),
			       ($3, $4, 'hash-inactive', 'Retired', FALSE)`,
			named, unnamed, inactive, f.ownerNetwork)

		name, err := f.owner.GetNetworkPasswordName(ctx, named)
		require.NoError(t, err)
		require.Equal(t, pgtype.Text{String: "CI deploy", Valid: true}, name)

		name, err = f.owner.GetNetworkPasswordName(ctx, unnamed)
		require.NoError(t, err)
		require.False(t, name.Valid, "an unnamed key has a NULL name")

		name, err = f.owner.GetNetworkPasswordName(ctx, inactive)
		require.NoError(t, err)
		require.Equal(t, pgtype.Text{String: "Retired", Valid: true}, name, "a deactivated key keeps its name")

		_, err = f.other.GetNetworkPasswordName(ctx, named)
		require.ErrorIs(t, err, pgx.ErrNoRows, "another network cannot resolve the key")

		_, err = f.owner.GetNetworkPasswordName(ctx, fixtureUUID(t, 914))
		require.ErrorIs(t, err, pgx.ErrNoRows)
	})
}

func TestInsertAuditEventsStoresEveryEventInTheScopedNetwork(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		event := func(id int, name string, changes []byte) db.InsertAuditEventParams {
			return db.InsertAuditEventParams{
				ID:           fixtureUUID(t, id),
				NetworkID:    f.otherNetwork,
				OccurredAt:   pgtype.Timestamptz{Time: fixedFixtureTime(), Valid: true},
				ActorType:    "user",
				ActorID:      "batch-actor",
				Action:       "plugins.create",
				ResourceType: "plugins",
				ResourceID:   "resource",
				ResourceName: pgtype.Text{String: name, Valid: name != ""},
				Changes:      changes,
				RequestID:    "request-1",
			}
		}

		require.NoError(t, f.owner.InsertAuditEvents(ctx, []db.InsertAuditEventParams{
			event(911, "LuckPerms", []byte(`{"name": {"from": null, "to": "LuckPerms"}}`)),
			event(912, "", nil),
		}))

		stored, err := f.owner.ListAuditEvents(ctx, db.ListAuditEventsParams{
			ActorID:   pgtype.Text{String: "batch-actor", Valid: true},
			PageLimit: 100,
		})
		require.NoError(t, err)
		require.Len(t, stored, 2)
		require.Equal(t, fixtureUUID(t, 912), stored[0].ID, "IDs break the shared time's tie")
		require.False(t, stored[0].ResourceName.Valid)
		require.Nil(t, stored[0].Changes)
		require.Equal(t, pgtype.Text{String: "LuckPerms", Valid: true}, stored[1].ResourceName)
		require.JSONEq(t, `{"name": {"from": null, "to": "LuckPerms"}}`, string(stored[1].Changes))
		for _, event := range stored {
			require.Equal(t, f.ownerNetwork, event.NetworkID)
		}
		otherEvents, err := f.other.ListAuditEvents(ctx, db.ListAuditEventsParams{
			ActorID:   pgtype.Text{String: "batch-actor", Valid: true},
			PageLimit: 100,
		})
		require.NoError(t, err)
		require.Empty(t, otherEvents)
	})
}
