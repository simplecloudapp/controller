package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

const networkDisplayNameMigration = "20261105120000_add_network_display_name.sql"

const (
	plainNetworkID    = "00000000-0000-0000-0000-000000000001"
	spacedNetworkID   = "00000000-0000-0000-0000-000000000002"
	orphanedNetworkID = "00000000-0000-0000-0000-000000000003"
)

func TestNetworkDisplayNameMigration(t *testing.T) {
	ctx := context.Background()
	conn := connectTestDatabase(ctx, t)
	upSQL, downSQL := readMigrationSections(t, networkDisplayNameMigration)

	t.Run("copies the name of the organization that points at each network", func(t *testing.T) {
		tx := beginRolledBackTransaction(ctx, t, conn)
		setUpNetworkSchema(ctx, t, tx)
		// The auth service's table, reduced to the columns the migration reads.
		// The transaction's rollback removes it again.
		execSQL(ctx, t, tx, `
			CREATE TABLE public.organization (id TEXT PRIMARY KEY, name TEXT NOT NULL, metadata TEXT);
			INSERT INTO public.organization (id, name, metadata)
			VALUES ('plain', 'Plain Network', '{"networkId":"`+plainNetworkID+`"}'),
			       ('spaced', 'Spaced Network', '{"networkCredentials":"x", "networkId" : "`+spacedNetworkID+`"}'),
			       ('no-metadata', 'No Metadata', NULL),
			       ('not-json', 'Not JSON', 'not json')
		`)

		execSQL(ctx, t, tx, upSQL)

		displayNames := readDisplayNames(ctx, t, tx)
		expectDisplayName(t, displayNames, plainNetworkID, "Plain Network")
		expectDisplayName(t, displayNames, spacedNetworkID, "Spaced Network")
		expectNoDisplayName(t, displayNames, orphanedNetworkID)
		execSQL(ctx, t, tx, downSQL)
	})

	t.Run("leaves display names empty without an organization table", func(t *testing.T) {
		tx := beginRolledBackTransaction(ctx, t, conn)
		setUpNetworkSchema(ctx, t, tx)

		execSQL(ctx, t, tx, upSQL)

		displayNames := readDisplayNames(ctx, t, tx)
		expectNoDisplayName(t, displayNames, plainNetworkID)
		execSQL(ctx, t, tx, downSQL)
	})
}

// setUpNetworkSchema creates mc_networks, reduced to the columns the
// migration needs, in a new schema that only this transaction sees.
func setUpNetworkSchema(ctx context.Context, t *testing.T, tx pgx.Tx) {
	t.Helper()

	quotedSchema := pgx.Identifier{newTestSchemaName()}.Sanitize()
	execSQL(ctx, t, tx, "CREATE SCHEMA "+quotedSchema)
	execSQL(ctx, t, tx, "SET LOCAL search_path TO "+quotedSchema)
	execSQL(ctx, t, tx, `
		CREATE TABLE mc_networks (id UUID PRIMARY KEY, name TEXT NOT NULL);
		INSERT INTO mc_networks (id, name)
		VALUES ('`+plainNetworkID+`', 'plain'),
		       ('`+spacedNetworkID+`', 'spaced'),
		       ('`+orphanedNetworkID+`', 'orphaned')
	`)
}

// readDisplayNames returns each network's display name by network ID. A
// network without one maps to nil.
func readDisplayNames(ctx context.Context, t *testing.T, tx pgx.Tx) map[string]*string {
	t.Helper()

	rows, err := tx.Query(ctx, "SELECT id::text, display_name FROM mc_networks")
	if err != nil {
		t.Fatalf("read display names: %v", err)
	}
	defer rows.Close()

	displayNames := map[string]*string{}
	for rows.Next() {
		var networkID string
		var displayName *string
		if err := rows.Scan(&networkID, &displayName); err != nil {
			t.Fatalf("scan display name: %v", err)
		}
		displayNames[networkID] = displayName
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read display names: %v", err)
	}
	return displayNames
}

func expectDisplayName(t *testing.T, displayNames map[string]*string, networkID, want string) {
	t.Helper()

	got, found := displayNames[networkID]
	if !found {
		t.Fatalf("network %s is missing", networkID)
	}
	if got == nil {
		t.Fatalf("network %s has no display name, want %q", networkID, want)
	}
	if *got != want {
		t.Fatalf("display name of %s = %q, want %q", networkID, *got, want)
	}
}

func expectNoDisplayName(t *testing.T, displayNames map[string]*string, networkID string) {
	t.Helper()

	got, found := displayNames[networkID]
	if !found {
		t.Fatalf("network %s is missing", networkID)
	}
	if got != nil {
		t.Fatalf("display name of %s = %q, want none", networkID, *got)
	}
}
