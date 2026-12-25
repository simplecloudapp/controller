//go:build integration

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// waitForLockWaiter waits until a session of pool's database waits for a
// lock, and fails the test if none does within a few seconds.
func waitForLockWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		require.NoError(t, pool.QueryRow(t.Context(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no session ever waited for a lock")
}

func requireNoDeadlock(t *testing.T, err error, operation string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		require.NotEqual(t, deadlockDetectedCode, pgErr.Code, "%s was aborted as a deadlock victim", operation)
	}
	require.NoError(t, err, operation)
}

// TestNetworkDeleteDoesNotDeadlockWithAGroupConversion reproduces a group to
// persistent server conversion racing a network delete on separate
// connections: the conversion locks the group, then inserts a persistent
// server, whose foreign key check locks the network row. The delete must not
// hold that network row while it waits for the group.
func TestNetworkDeleteDoesNotDeadlockWithAGroupConversion(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	fixture, err := seedPatchTimestampFixture(ctx, pool)
	require.NoError(t, err)
	// The fixture's server would make the group's servers block the delete
	// before it reaches the group; the conversion requires none anyway.
	_, err = pool.Exec(ctx, `DELETE FROM servers WHERE mc_network_id = $1`, fixture.networkID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, password_sha256, name)
		VALUES ($1, $2, '', $3, $4)`, networkAuditIntegrationKeyID, fixture.networkID, networkpassword.Hash(networkAuditIntegrationPassword), networkAuditIntegrationKeyName)
	require.NoError(t, err)

	queries := db.New(pool)
	server := &HTTPServer{
		txBeginner:           pool,
		scopeFactory:         networkscope.NewFactory(pool, nil),
		database:             HTTPServerDatabaseDependencies{NetworkReader: queries, PasswordReader: queries},
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		clock:                clock.NewFixed(time.Now()),
		idGenerator:          defaultIDGenerator(),
	}

	// Connection A: the conversion locks the source group.
	conversion, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conversion.Rollback(ctx) })
	_, err = conversion.Exec(ctx, `SELECT id FROM server_groups WHERE id = $1 FOR UPDATE`, fixture.serverGroupID)
	require.NoError(t, err)

	// Connection B: the network delete, which has to wait for the group.
	type deleteResult struct {
		response *httptest.ResponseRecorder
		wide     *wideevent.WideEvent
	}
	deleted := make(chan deleteResult, 1)
	go func() {
		wide := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks")
		request := httptest.NewRequestWithContext(wideevent.WithEvent(ctx, wide), http.MethodDelete, "/v0/networks", nil)
		request.Header.Set("X-Network-ID", fixture.networkID.String())
		request.Header.Set(networkCredentialHeaderName, networkAuditIntegrationPassword)
		recorder := httptest.NewRecorder()
		server.HandleDeleteNetwork(NewResponseCapture(recorder, wide), request)
		deleted <- deleteResult{response: recorder, wide: wide}
	}()
	waitForLockWaiter(t, pool)

	// Connection A goes on to insert the persistent server and commits.
	_, err = conversion.Exec(ctx, `
		INSERT INTO persistent_servers (
			id, mc_network_id, name, type, min_memory, max_memory, max_players,
			workflows_config, source_type, image
		) VALUES (
			'30000000-0000-0000-0000-000000000002', $1, 'converted', 'SERVER', 512, 1024, 20,
			'{"when":{"start":[],"stop":[]},"manual":[]}', 'image', 'example/converted'
		)`, fixture.networkID)
	requireNoDeadlock(t, err, "the conversion's persistent server insert")
	requireNoDeadlock(t, conversion.Commit(ctx), "the conversion's commit")

	select {
	case result := <-deleted:
		require.NotContains(t, result.wide.ErrorMessage, deadlockDetectedCode, "the network delete was aborted as a deadlock victim")
		require.Equal(t, http.StatusOK, result.response.Code, "%s (%s)", result.response.Body.String(), result.wide.ErrorMessage)
	case <-time.After(10 * time.Second):
		t.Fatal("the network delete did not finish after the conversion committed")
	}
}

// reconcilerDeadlock is a network delete racing a writer that holds a key
// share lock on the network, here from creating a plugin, and then inserts a
// server for a group the delete's first sweep has already removed. The
// delete's network lock closes the cycle.
type reconcilerDeadlock struct {
	t       *testing.T
	pool    *pgxpool.Pool
	fixture patchTimestampFixture
	writer  pgx.Tx
	deleted chan networkDeleteResult
}

type networkDeleteResult struct {
	response *httptest.ResponseRecorder
	wide     *wideevent.WideEvent
}

// startReconcilerDeadlock seeds a network, takes the writer's key share lock,
// and starts the delete, which sweeps the group and then waits for the
// network. The writer's deadlock_timeout outlasts the delete's, so Postgres
// always picks the delete as the victim.
func startReconcilerDeadlock(t *testing.T) *reconcilerDeadlock {
	t.Helper()
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	fixture, err := seedPatchTimestampFixture(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, password_sha256, name)
		VALUES ($1, $2, '', $3, $4)`, networkAuditIntegrationKeyID, fixture.networkID, networkpassword.Hash(networkAuditIntegrationPassword), networkAuditIntegrationKeyName)
	require.NoError(t, err)

	queries := db.New(pool)
	server := &HTTPServer{
		txBeginner:           pool,
		scopeFactory:         networkscope.NewFactory(pool, nil),
		database:             HTTPServerDatabaseDependencies{NetworkReader: queries, PasswordReader: queries},
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		clock:                clock.NewFixed(time.Now()),
		idGenerator:          defaultIDGenerator(),
	}

	// Connection A: a writer takes a key share lock on the network.
	writer, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Rollback(context.WithoutCancel(ctx)) })
	_, err = writer.Exec(ctx, `SET LOCAL deadlock_timeout = '30s'`)
	require.NoError(t, err)
	_, err = writer.Exec(ctx, `INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
		VALUES ('60000000-0000-0000-0000-000000000001', $1, 'LuckPerms', 'URL', 'https://example.com/lp.jar')`,
		fixture.networkID)
	require.NoError(t, err)

	// Connection B: the delete sweeps the group, then waits for the network.
	deleted := make(chan networkDeleteResult, 1)
	go func() {
		wide := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks")
		request := httptest.NewRequestWithContext(wideevent.WithEvent(ctx, wide), http.MethodDelete, "/v0/networks", nil)
		request.Header.Set("X-Network-ID", fixture.networkID.String())
		request.Header.Set(networkCredentialHeaderName, networkAuditIntegrationPassword)
		recorder := httptest.NewRecorder()
		server.HandleDeleteNetwork(NewResponseCapture(recorder, wide), request)
		deleted <- networkDeleteResult{response: recorder, wide: wide}
	}()
	waitForLockWaiter(t, pool)
	return &reconcilerDeadlock{t: t, pool: pool, fixture: fixture, writer: writer, deleted: deleted}
}

// insertServerForSweptGroup inserts a server for the swept group, as the
// reconciler does. It waits for the delete until Postgres aborts the delete
// as the deadlock victim.
func (d *reconcilerDeadlock) insertServerForSweptGroup() {
	d.t.Helper()
	_, err := d.writer.Exec(d.t.Context(), `
		INSERT INTO servers (
			id, mc_network_id, server_group_id, numerical_id,
			min_memory, max_memory, max_players, state
		) VALUES ('40000000-0000-0000-0000-000000000002', $1, $2, 2, 512, 1024, 20, 'QUEUED')`,
		d.fixture.networkID, d.fixture.serverGroupID)
	require.NoError(d.t, err, "the writer must not be the deadlock victim")
}

// requireDeleted waits for the delete and checks that it succeeded after at
// least minAttempts attempts, with one event and no orphans.
func (d *reconcilerDeadlock) requireDeleted(minAttempts int) {
	d.t.Helper()
	requireNetworkDeleted(d.t, d.pool, d.fixture.networkID, d.deleted, minAttempts)
}

// requireNetworkDeleted waits for the delete of networkID and checks that it
// succeeded after at least minAttempts attempts, with one event and no
// orphans.
func requireNetworkDeleted(t *testing.T, pool *pgxpool.Pool, networkID pgtype.UUID, deleted <-chan networkDeleteResult, minAttempts int) {
	t.Helper()
	select {
	case result := <-deleted:
		require.Equal(t, http.StatusOK, result.response.Code, "%s (%s)", result.response.Body.String(), result.wide.ErrorMessage)
		attempts, _ := wideEventFieldInt(result.wide, "transaction_attempts")
		require.GreaterOrEqual(t, attempts, minAttempts, "the delete reran its transaction")
	case <-time.After(15 * time.Second):
		t.Fatal("the network delete did not finish")
	}

	var deleteEvents int
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events
		WHERE network_id = $1 AND action = 'networks.delete'`, networkID).Scan(&deleteEvents))
	require.Equal(t, 1, deleteEvents, "only the committed attempt leaves an event")
	for _, table := range []string{"mc_networks", "servers", "server_groups", "persistent_servers", "plugins", "mc_network_passwords"} {
		column := "mc_network_id"
		if table == "mc_networks" {
			column = "id"
		}
		var rows int
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE `+column+` = $1`, networkID).Scan(&rows))
		require.Zero(t, rows, "%s still has rows of the deleted network", table)
	}
}

// wideEventFieldInt returns the integer field key of wide.
func wideEventFieldInt(wide *wideevent.WideEvent, key string) (int, bool) {
	for _, field := range wide.ToFields() {
		if field.Key == key {
			return int(field.Integer), true
		}
	}
	return 0, false
}

// TestNetworkDeleteRetriesWhenAReconcilerInsertDeadlocksIt checks that the
// delete, aborted as the deadlock victim, reruns its whole transaction and
// succeeds once the writer has committed.
func TestNetworkDeleteRetriesWhenAReconcilerInsertDeadlocksIt(t *testing.T) {
	race := startReconcilerDeadlock(t)

	race.insertServerForSweptGroup()
	require.NoError(t, race.writer.Commit(t.Context()), "the writer's commit")

	race.requireDeleted(2)
}

// TestNetworkDeleteRetriesWhenItsRetryMissesAnUncommittedServer checks a
// delete whose rerun starts before the writer commits: the rerun's sweep
// cannot see the writer's server, waits for the group, and then fails the
// group's foreign key once the writer commits. It must rerun again.
func TestNetworkDeleteRetriesWhenItsRetryMissesAnUncommittedServer(t *testing.T) {
	race := startReconcilerDeadlock(t)

	race.insertServerForSweptGroup()
	// The delete's rerun now waits for the writer's lock on the group.
	waitForLockWaiter(t, race.pool)
	require.NoError(t, race.writer.Commit(t.Context()), "the writer's commit")

	race.requireDeleted(3)
}

// TestNetworkDeleteRetriesWhenItsSweepMissesAConversionTarget reproduces a
// conversion racing a network delete: the conversion has locked its source
// and inserted its target, which references a blueprint or serverhost, when
// the delete starts. The delete's sweep waits for the conversion, cannot see
// the target, and then fails the target's foreign key when it deletes the
// referenced row. The delete must rerun, which sees and deletes the target.
func TestNetworkDeleteRetriesWhenItsSweepMissesAConversionTarget(t *testing.T) {
	for _, test := range []struct {
		constraint   string
		lockSource   string
		insertTarget string
		deleteSource string
	}{
		{
			constraint: "persistent_servers_blueprint_id_fkey",
			lockSource: `SELECT id FROM server_groups WHERE id = '20000000-0000-0000-0000-000000000001' FOR UPDATE`,
			insertTarget: `INSERT INTO persistent_servers (
					id, mc_network_id, name, type, min_memory, max_memory, max_players,
					workflows_config, source_type, blueprint_id
				) VALUES (
					'30000000-0000-0000-0000-000000000002', $1, 'converted', 'SERVER', 512, 1024, 20,
					'{"when":{"start":[],"stop":[]},"manual":[]}', 'blueprint', '70000000-0000-0000-0000-000000000001'
				)`,
			deleteSource: `DELETE FROM server_groups WHERE id = '20000000-0000-0000-0000-000000000001'`,
		},
		{
			constraint: "persistent_servers_serverhost_id_fkey",
			lockSource: `SELECT id FROM server_groups WHERE id = '20000000-0000-0000-0000-000000000001' FOR UPDATE`,
			insertTarget: `INSERT INTO persistent_servers (
					id, mc_network_id, name, type, min_memory, max_memory, max_players,
					workflows_config, source_type, image, serverhost_id
				) VALUES (
					'30000000-0000-0000-0000-000000000002', $1, 'converted', 'SERVER', 512, 1024, 20,
					'{"when":{"start":[],"stop":[]},"manual":[]}', 'image', 'example/converted',
					'50000000-0000-0000-0000-000000000001'
				)`,
			deleteSource: `DELETE FROM server_groups WHERE id = '20000000-0000-0000-0000-000000000001'`,
		},
		{
			constraint: "server_groups_blueprint_id_fkey",
			lockSource: `SELECT id FROM persistent_servers WHERE id = '30000000-0000-0000-0000-000000000001' FOR UPDATE`,
			insertTarget: `INSERT INTO server_groups (
					id, mc_network_id, name, type, min_memory, max_memory, max_players,
					deployment_strategy, deployment_config, scaling_config, workflows_config,
					source_type, blueprint_id
				) VALUES (
					'20000000-0000-0000-0000-000000000002', $1, 'converted', 'SERVER', 512, 1024, 20,
					'REPLACE', '{"strategy":"REPLACE","hosts":[]}',
					'{"min_servers":0,"max_servers":1,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}',
					'{"when":{"start":[],"stop":[]},"manual":[]}',
					'blueprint', '70000000-0000-0000-0000-000000000001'
				)`,
			deleteSource: `DELETE FROM persistent_servers WHERE id = '30000000-0000-0000-0000-000000000001'`,
		},
	} {
		t.Run(test.constraint, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			pool := database.Pool()
			ctx := t.Context()

			fixture, err := seedPatchTimestampFixture(ctx, pool)
			require.NoError(t, err)
			// A conversion requires its source to have no servers.
			_, err = pool.Exec(ctx, `DELETE FROM servers WHERE mc_network_id = $1`, fixture.networkID)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `INSERT INTO blueprints (
					id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version
				) VALUES ('70000000-0000-0000-0000-000000000001', $1, 'blueprint', 'paper', '1.21',
					'https://example.com/server.jar', 'paper', 'latest')`, fixture.networkID)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `INSERT INTO serverhosts (id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
				VALUES ('50000000-0000-0000-0000-000000000001', $1, 'host', 4096, 'host')`, fixture.networkID)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, password_sha256, name)
				VALUES ($1, $2, '', $3, $4)`, networkAuditIntegrationKeyID, fixture.networkID, networkpassword.Hash(networkAuditIntegrationPassword), networkAuditIntegrationKeyName)
			require.NoError(t, err)

			queries := db.New(pool)
			server := &HTTPServer{
				txBeginner:           pool,
				scopeFactory:         networkscope.NewFactory(pool, nil),
				database:             HTTPServerDatabaseDependencies{NetworkReader: queries, PasswordReader: queries},
				networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
				clock:                clock.NewFixed(time.Now()),
				idGenerator:          defaultIDGenerator(),
			}

			// Connection A: the conversion locks its source and inserts its
			// target.
			conversion, err := pool.Begin(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conversion.Rollback(context.WithoutCancel(ctx)) })
			_, err = conversion.Exec(ctx, test.lockSource)
			require.NoError(t, err)
			_, err = conversion.Exec(ctx, test.insertTarget, fixture.networkID)
			require.NoError(t, err)

			// Connection B: the delete's sweep waits for the conversion.
			deleted := make(chan networkDeleteResult, 1)
			go func() {
				wide := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks")
				request := httptest.NewRequestWithContext(wideevent.WithEvent(ctx, wide), http.MethodDelete, "/v0/networks", nil)
				request.Header.Set("X-Network-ID", fixture.networkID.String())
				request.Header.Set(networkCredentialHeaderName, networkAuditIntegrationPassword)
				recorder := httptest.NewRecorder()
				server.HandleDeleteNetwork(NewResponseCapture(recorder, wide), request)
				deleted <- networkDeleteResult{response: recorder, wide: wide}
			}()
			waitForLockWaiter(t, pool)

			_, err = conversion.Exec(ctx, test.deleteSource)
			require.NoError(t, err)
			require.NoError(t, conversion.Commit(ctx))

			requireNetworkDeleted(t, pool, fixture.networkID, deleted, 2)
		})
	}
}
