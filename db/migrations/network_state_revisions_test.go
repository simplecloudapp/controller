package migrations_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const networkStateRevisionsMigration = "20261117120000_add_network_state_revisions.sql"

const (
	revisionsNetworkID = "00000000-0000-0000-0000-000000000001"
	revisionsServerID  = "00000000-0000-0000-0000-000000000010"
)

func TestNetworkStateRevisionsMigrationDownRemovesItAndUpAppliesItAgain(t *testing.T) {
	ctx := context.Background()
	conn := connectNewTestDatabase(ctx, t)
	upSQL, downSQL := readMigrationSections(t, networkStateRevisionsMigration)
	execSQL(ctx, t, conn, `
		CREATE TABLE mc_networks (id UUID PRIMARY KEY, assigned_controller_id TEXT);
		CREATE TABLE serverhosts (mc_network_id UUID NOT NULL, last_keep_alive TIMESTAMPTZ NOT NULL);
		CREATE TABLE servers (
			id UUID PRIMARY KEY,
			mc_network_id UUID NOT NULL REFERENCES mc_networks (id),
			state TEXT NOT NULL
		);
		CREATE TABLE server_groups (id UUID PRIMARY KEY, mc_network_id UUID NOT NULL REFERENCES mc_networks (id));
		CREATE TABLE persistent_servers (id UUID PRIMARY KEY, mc_network_id UUID NOT NULL REFERENCES mc_networks (id));
		INSERT INTO mc_networks (id) VALUES ('`+revisionsNetworkID+`');
		INSERT INTO servers (id, mc_network_id, state) VALUES ('`+revisionsServerID+`', '`+revisionsNetworkID+`', 'QUEUED');
	`)

	execSQL(ctx, t, conn, upSQL)
	firstHistoryID := readHistoryID(ctx, t, conn)
	execSQL(ctx, t, conn, downSQL)

	expectNoneLeft(ctx, t, conn, "triggers", `SELECT tgname::text FROM pg_trigger WHERE tgname IN
		('servers_network_state_change', 'server_groups_network_state_change', 'persistent_servers_network_state_change')`)
	expectNoneLeft(ctx, t, conn, "functions", `SELECT proname::text FROM pg_proc WHERE proname IN
		('network_state_history_id', 'take_network_state_revision', 'record_network_state_change')`)
	expectNoneLeft(ctx, t, conn, "tables", `SELECT relname::text FROM pg_class WHERE relname IN
		('network_state_install', 'network_state_revisions', 'network_state_relayed_revisions', 'network_state_changes')`)
	execSQL(ctx, t, conn, `UPDATE servers SET state = 'PREPARING' WHERE id = '`+revisionsServerID+`'`)

	execSQL(ctx, t, conn, upSQL)
	execSQL(ctx, t, conn, `UPDATE servers SET state = 'STARTING' WHERE id = '`+revisionsServerID+`'`)

	var revision int64
	if err := conn.QueryRow(ctx, `SELECT revision FROM network_state_revisions WHERE mc_network_id = $1`,
		revisionsNetworkID).Scan(&revision); err != nil {
		t.Fatalf("read the revision of the write after the second up: %v", err)
	}
	if revision != 1 {
		t.Fatalf("revision = %d, want 1", revision)
	}
	if readHistoryID(ctx, t, conn) == firstHistoryID {
		t.Fatal("the second up kept the history id, so revisions counted again from 1 would look like the old ones")
	}
}

func readHistoryID(ctx context.Context, t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()
	var historyID int64
	if err := conn.QueryRow(ctx, `SELECT network_state_history_id()`).Scan(&historyID); err != nil {
		t.Fatalf("read the history id: %v", err)
	}
	return historyID
}

// connectNewTestDatabase creates an empty database and drops it when the test
// ends. The migration's functions name their tables with the public schema, so
// a schema of its own, as the other migration tests use, would not keep this
// test apart from other data.
func connectNewTestDatabase(ctx context.Context, t *testing.T) *pgx.Conn {
	t.Helper()

	serverConn := connectTestDatabase(ctx, t)
	name := "migration_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedName := pgx.Identifier{name}.Sanitize()
	execSQL(ctx, t, serverConn, "CREATE DATABASE "+quotedName)
	t.Cleanup(func() {
		if _, err := serverConn.Exec(ctx, "DROP DATABASE "+quotedName+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	config, err := pgx.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	config.Database = name
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close the test database connection: %v", err)
		}
	})
	return conn
}

func expectNoneLeft(ctx context.Context, t *testing.T, conn *pgx.Conn, kind, query string) {
	t.Helper()

	rows, err := conn.Query(ctx, query)
	if err != nil {
		t.Fatalf("list %s: %v", kind, err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("list %s: %v", kind, err)
	}
	if len(names) > 0 {
		t.Fatalf("the down migration left %s: %v", kind, names)
	}
}
