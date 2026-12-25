package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

const (
	addClientVersionMigration  = "20261225120000_add_network_player_client_version.sql"
	fillClientVersionMigration = "20261225120100_fill_network_player_client_version.sql"
)

func TestFillNetworkPlayerClientVersionMigration(t *testing.T) {
	ctx := context.Background()
	// The fill commits, so it needs a database of its own.
	conn := connectNewTestDatabase(ctx, t)
	addSQL, dropSQL := readMigrationSections(t, addClientVersionMigration)
	fillSQL, _ := readMigrationSections(t, fillClientVersionMigration)
	// The rest of the "-- migrate:up" line is dbmate's option, not SQL.
	fillSQL = "--" + fillSQL
	execSQL(ctx, t, conn, `
		CREATE TABLE network_players (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			name TEXT NOT NULL,
			network_id INT NOT NULL,
			player_id INT NOT NULL,
			last_seen TIMESTAMPTZ NOT NULL
		);
		CREATE TABLE player_sessions (
			network_id INT NOT NULL,
			player_id INT NOT NULL,
			client_version INT,
			login_time TIMESTAMPTZ NOT NULL
		);
	`)
	execSQL(ctx, t, conn, addSQL)
	execSQL(ctx, t, conn, `
		INSERT INTO network_players (name, network_id, player_id, last_seen, client_version) VALUES
			('updated', 1, 1, NOW(), NULL),
			('other network', 2, 1, NOW(), NULL),
			('without sessions', 1, 2, NOW(), NULL),
			('logged in after the column was added', 1, 3, NOW(), 776),
			('not seen lately', 1, 4, NOW() - INTERVAL '31 days', NULL);
		INSERT INTO player_sessions (network_id, player_id, client_version, login_time) VALUES
			(1, 1, 765, NOW() - INTERVAL '2 days'),
			(1, 1, 776, NOW() - INTERVAL '1 day'),
			(2, 1, 47, NOW()),
			(1, 3, 765, NOW() - INTERVAL '1 day'),
			(1, 4, 765, NOW() - INTERVAL '31 days');
		-- Enough players for several batches.
		INSERT INTO network_players (name, network_id, player_id, last_seen)
		SELECT 'player ' || i, 3, i, NOW() FROM generate_series(1, 450) i;
		INSERT INTO player_sessions (network_id, player_id, client_version, login_time)
		SELECT 3, i, 770, NOW() FROM generate_series(1, 450) i;
	`)

	execSQL(ctx, t, conn, fillSQL)
	execSQL(ctx, t, conn, fillSQL)

	for name, want := range map[string]int{
		"updated":                              776,
		"other network":                        47,
		"without sessions":                     0,
		"logged in after the column was added": 776,
		"not seen lately":                      0,
	} {
		got := queryInt(ctx, t, conn, `SELECT COALESCE(client_version, 0) FROM network_players WHERE name = $1`, name)
		if got != want {
			t.Errorf("client version of %q = %d, want %d", name, got, want)
		}
	}
	if filled := queryInt(ctx, t, conn, `SELECT count(*) FROM network_players WHERE network_id = 3 AND client_version = $1`, 770); filled != 450 {
		t.Errorf("filled players = %d, want 450", filled)
	}
	execSQL(ctx, t, conn, dropSQL)
}

func queryInt(ctx context.Context, t *testing.T, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()
	var value int
	if err := conn.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}
