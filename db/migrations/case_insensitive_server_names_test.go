package migrations_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const serverNameMigration = "20260726120000_enforce_case_insensitive_server_names.sql"

func TestServerNameMigration(t *testing.T) {
	ctx := context.Background()
	conn := connectTestDatabase(ctx, t)
	upSQL, downSQL := readMigrationSections(t, serverNameMigration)

	t.Run("enforces case insensitive uniqueness per resource type", func(t *testing.T) {
		tx := beginRolledBackTransaction(ctx, t, conn)
		setUpMigrationSchema(ctx, t, tx, newTestSchemaName())
		execSQL(ctx, t, tx, upSQL)

		execSQL(ctx, t, tx, `
			INSERT INTO server_groups (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000010',
			        '00000000-0000-0000-0000-000000000001',
			        'Lobby')
		`)
		expectSQLState(ctx, t, tx, "23505", `
			INSERT INTO server_groups (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000011',
			        '00000000-0000-0000-0000-000000000001',
			        'Lobby')
		`)
		expectSQLState(ctx, t, tx, "23505", `
			INSERT INTO server_groups (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000012',
			        '00000000-0000-0000-0000-000000000001',
			        'lObBy')
		`)

		// Groups and persistent servers intentionally have separate namespaces.
		execSQL(ctx, t, tx, `
			INSERT INTO persistent_servers (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000020',
			        '00000000-0000-0000-0000-000000000001',
			        'LOBBY')
		`)
		expectSQLState(ctx, t, tx, "23505", `
			INSERT INTO persistent_servers (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000021',
			        '00000000-0000-0000-0000-000000000001',
			        'lobby')
		`)

		execSQL(ctx, t, tx, `
			INSERT INTO server_groups (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000013',
			        '00000000-0000-0000-0000-000000000001',
			        'Survival');
			INSERT INTO persistent_servers (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000022',
			        '00000000-0000-0000-0000-000000000001',
			        'Factions')
		`)
		expectSQLState(ctx, t, tx, "23505", `
			UPDATE server_groups
			SET name = 'SURVIVAL'
			WHERE id = '00000000-0000-0000-0000-000000000010'
		`)
		expectSQLState(ctx, t, tx, "23505", `
			UPDATE persistent_servers
			SET name = 'factions'
			WHERE id = '00000000-0000-0000-0000-000000000020'
		`)
		execSQL(ctx, t, tx, `
			UPDATE server_groups
			SET name = 'LOBBY'
			WHERE id = '00000000-0000-0000-0000-000000000010';
			UPDATE persistent_servers
			SET name = 'Lobby'
			WHERE id = '00000000-0000-0000-0000-000000000020'
		`)

		execSQL(ctx, t, tx, downSQL)
		execSQL(ctx, t, tx, `
			INSERT INTO server_groups (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000014',
			        '00000000-0000-0000-0000-000000000001',
			        'lobby');
			INSERT INTO persistent_servers (id, mc_network_id, name)
			VALUES ('00000000-0000-0000-0000-000000000023',
			        '00000000-0000-0000-0000-000000000001',
			        'lobby')
		`)
	})

	for _, table := range []string{"server_groups", "persistent_servers"} {
		t.Run("fails loudly for existing "+table+" collisions", func(t *testing.T) {
			schema := newTestSchemaName()
			quotedSchema := pgx.Identifier{schema}.Sanitize()

			execSQL(ctx, t, conn, "CREATE SCHEMA "+quotedSchema)
			t.Cleanup(func() {
				_, _ = conn.Exec(ctx, "RESET search_path")
				_, _ = conn.Exec(ctx, "DROP SCHEMA "+quotedSchema+" CASCADE")
			})
			execSQL(ctx, t, conn, "SET search_path TO "+quotedSchema)
			createOwnerTables(ctx, t, conn)
			execSQL(ctx, t, conn, `
				INSERT INTO `+table+` (id, mc_network_id, name)
				VALUES ('00000000-0000-0000-0000-000000000010',
				        '00000000-0000-0000-0000-000000000001',
				        'Lobby'),
				       ('00000000-0000-0000-0000-000000000011',
				        '00000000-0000-0000-0000-000000000001',
				        'lobby')
			`)

			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatalf("begin migration transaction: %v", err)
			}
			_, migrationErr := tx.Exec(ctx, upSQL)
			if migrationErr == nil {
				_ = tx.Rollback(ctx)
				t.Fatal("migration succeeded despite a pre-existing collision")
			}
			var pgErr *pgconn.PgError
			if !errors.As(migrationErr, &pgErr) || pgErr.Code != "23505" {
				_ = tx.Rollback(ctx)
				t.Fatalf("migration error = %v, want SQLSTATE 23505", migrationErr)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatalf("roll back failed migration: %v", err)
			}

			var ownerCount int
			if err := conn.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&ownerCount); err != nil {
				t.Fatalf("count owners after failed migration: %v", err)
			}
			if ownerCount != 2 {
				t.Fatalf("owner count after failed migration = %d, want 2", ownerCount)
			}
		})
	}
}

// connectTestDatabase connects to TEST_DATABASE_URL and closes the
// connection when the test ends. Outside CI it skips the test if the variable
// is not set.
func connectTestDatabase(ctx context.Context, t *testing.T) *pgx.Conn {
	t.Helper()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("TEST_DATABASE_URL is not set in CI; infrastructure tests must not skip")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}

	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to PostgreSQL: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close PostgreSQL connection: %v", err)
		}
	})
	return conn
}

// beginRolledBackTransaction begins a transaction that is rolled back when
// the test ends, so nothing it creates outlives the test.
func beginRolledBackTransaction(ctx context.Context, t *testing.T, conn *pgx.Conn) pgx.Tx {
	t.Helper()

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Errorf("roll back transaction: %v", err)
		}
	})
	return tx
}

func readMigrationSections(t *testing.T, migration string) (string, string) {
	t.Helper()

	contents, err := os.ReadFile(migration)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	sections := strings.SplitN(string(contents), "-- migrate:down", 2)
	if len(sections) != 2 {
		t.Fatal("migration has no down section")
	}
	return strings.TrimPrefix(sections[0], "-- migrate:up"), sections[1]
}

func newTestSchemaName() string {
	return "migration_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
}

func setUpMigrationSchema(ctx context.Context, t *testing.T, tx pgx.Tx, schema string) {
	t.Helper()

	quotedSchema := pgx.Identifier{schema}.Sanitize()
	execSQL(ctx, t, tx, "CREATE SCHEMA "+quotedSchema)
	execSQL(ctx, t, tx, "SET LOCAL search_path TO "+quotedSchema)
	createOwnerTables(ctx, t, tx)
}

type sqlExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func createOwnerTables(ctx context.Context, t *testing.T, execer sqlExecer) {
	t.Helper()

	execSQL(ctx, t, execer, `
		CREATE TABLE server_groups (
			id UUID NOT NULL,
			mc_network_id UUID NOT NULL,
			name TEXT NOT NULL,
			CONSTRAINT server_groups_pkey PRIMARY KEY (id),
			CONSTRAINT server_groups_mc_network_id_name_key UNIQUE (mc_network_id, name)
		);
		CREATE TABLE persistent_servers (
			id UUID NOT NULL,
			mc_network_id UUID NOT NULL,
			name TEXT NOT NULL,
			CONSTRAINT persistent_servers_pkey PRIMARY KEY (id),
			CONSTRAINT persistent_servers_mc_network_id_name_key UNIQUE (mc_network_id, name)
		)
	`)
}

func execSQL(ctx context.Context, t *testing.T, execer sqlExecer, sql string) {
	t.Helper()
	if _, err := execer.Exec(ctx, sql); err != nil {
		t.Fatalf("execute SQL: %v", err)
	}
}

func expectSQLState(ctx context.Context, t *testing.T, tx pgx.Tx, code, sql string) {
	t.Helper()

	execSQL(ctx, t, tx, "SAVEPOINT expected_error")
	_, err := tx.Exec(ctx, sql)
	if _, rollbackErr := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT expected_error"); rollbackErr != nil {
		t.Fatalf("roll back to savepoint: %v", rollbackErr)
	}
	execSQL(ctx, t, tx, "RELEASE SAVEPOINT expected_error")

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("SQL error = %v, want SQLSTATE %s", err, code)
	}
}
