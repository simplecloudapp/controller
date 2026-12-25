//go:build integration

package dbscope

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var integrationEnvironment *testsupport.Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	integrationEnvironment = environment

	code := m.Run()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	closeCancel()
	os.Exit(code)
}

type queryFixture struct {
	database testsupport.DBTX
	owner    NetworkQueries
	other    NetworkQueries

	ownerNetwork, otherNetwork                           pgtype.UUID
	ownerBlueprint, otherBlueprint                       pgtype.UUID
	ownerHost, otherHost                                 pgtype.UUID
	ownerGroup, ownerInactiveGroup, otherGroup           pgtype.UUID
	ownerPersistent, otherPersistent                     pgtype.UUID
	ownerPlugin, ownerPluginTwo                          pgtype.UUID
	otherPlugin, otherPluginTwo                          pgtype.UUID
	ownerCollection, otherCollection                     pgtype.UUID
	ownerGroupAssignment, otherGroupAssignment           pgtype.UUID
	ownerPersistentAssignment, otherPersistentAssignment pgtype.UUID
	ownerCollectionPlugin, ownerCollectionPluginTwo      pgtype.UUID
	otherCollectionPlugin, otherCollectionPluginTwo      pgtype.UUID
	ownerCollectionGroup, ownerCollectionPersist         pgtype.UUID
	otherCollectionGroup, otherCollectionPersist         pgtype.UUID
	ownerGroupServer, ownerInactiveServer                pgtype.UUID
	ownerPersistentServer, otherGroupServer              pgtype.UUID
}

func withQueryFixture(t *testing.T, test func(*queryFixture)) {
	t.Helper()
	err := integrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture := newQueryFixture(t, database)
		test(fixture)
		return nil
	})
	require.NoError(t, err, "run integration test in rollback transaction")
}

func newQueryFixture(t *testing.T, database testsupport.DBTX) *queryFixture {
	t.Helper()
	fixture := &queryFixture{
		database:                  database,
		ownerNetwork:              fixtureUUID(t, 1),
		otherNetwork:              fixtureUUID(t, 2),
		ownerBlueprint:            fixtureUUID(t, 101),
		otherBlueprint:            fixtureUUID(t, 201),
		ownerHost:                 fixtureUUID(t, 102),
		otherHost:                 fixtureUUID(t, 202),
		ownerGroup:                fixtureUUID(t, 103),
		ownerInactiveGroup:        fixtureUUID(t, 104),
		otherGroup:                fixtureUUID(t, 203),
		ownerPersistent:           fixtureUUID(t, 105),
		otherPersistent:           fixtureUUID(t, 205),
		ownerPlugin:               fixtureUUID(t, 106),
		ownerPluginTwo:            fixtureUUID(t, 107),
		otherPlugin:               fixtureUUID(t, 206),
		otherPluginTwo:            fixtureUUID(t, 207),
		ownerCollection:           fixtureUUID(t, 108),
		otherCollection:           fixtureUUID(t, 208),
		ownerGroupAssignment:      fixtureUUID(t, 109),
		ownerPersistentAssignment: fixtureUUID(t, 110),
		otherGroupAssignment:      fixtureUUID(t, 209),
		otherPersistentAssignment: fixtureUUID(t, 210),
		ownerCollectionPlugin:     fixtureUUID(t, 111),
		ownerCollectionPluginTwo:  fixtureUUID(t, 117),
		otherCollectionPlugin:     fixtureUUID(t, 211),
		otherCollectionPluginTwo:  fixtureUUID(t, 217),
		ownerCollectionGroup:      fixtureUUID(t, 112),
		ownerCollectionPersist:    fixtureUUID(t, 113),
		otherCollectionGroup:      fixtureUUID(t, 212),
		otherCollectionPersist:    fixtureUUID(t, 213),
		ownerGroupServer:          fixtureUUID(t, 114),
		ownerInactiveServer:       fixtureUUID(t, 115),
		ownerPersistentServer:     fixtureUUID(t, 116),
		otherGroupServer:          fixtureUUID(t, 214),
	}
	fixture.owner = NewNetworkQueries(database, fixture.ownerNetwork)
	fixture.other = NewNetworkQueries(database, fixture.otherNetwork)
	fixture.seedNetworksAndCompute(t)
	fixture.seedPluginsAndRelationships(t)
	fixture.seedServers(t)
	return fixture
}

func (f *queryFixture) seedNetworksAndCompute(t *testing.T) {
	t.Helper()
	f.exec(t, `INSERT INTO mc_networks (id, name) VALUES ($1, 'owner'), ($2, 'other')`,
		f.ownerNetwork, f.otherNetwork)
	f.exec(t, `INSERT INTO blueprints
		(id, mc_network_id, name, configurator, minecraft_version, server_url,
		 server_software, software_version, runtime_config, workflow_steps, created_at)
		VALUES
		($1, $2, 'shared-blueprint', 'OWNER', '1.21', 'owner-url', 'PAPER', '1', '{"owner":true}', ARRAY['owner'], $3),
		($4, $5, 'shared-blueprint', 'OTHER', '1.21', 'other-url', 'PAPER', '1', '{"other":true}', ARRAY['other'], $3)`,
		f.ownerBlueprint, f.ownerNetwork, fixedFixtureTime(), f.otherBlueprint, f.otherNetwork)
	f.exec(t, `INSERT INTO serverhosts
		(id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug, created_at)
		VALUES ($1, $2, 'shared-host', 8192, 'owner-host', $3),
		       ($4, $5, 'shared-host', 16384, 'other-host', $3)`,
		f.ownerHost, f.ownerNetwork, fixedFixtureTime(), f.otherHost, f.otherNetwork)
	f.exec(t, `INSERT INTO server_groups
		(id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
		 tags, properties, deployment_strategy, deployment_config, scaling_config,
		 workflows_config, source_type, blueprint_id, image, active, created_at)
		VALUES
		($1, $2, 'shared-group', 'GAME', 512, 1024, 20, 5,
		 ARRAY['public','lobby'], '{"motd":"owner"}', 'RECREATE', '{}', '{}', '{}',
		 'image', NULL, 'owner:image', true, $3),
		($4, $2, 'inactive-group', 'PROXY', 256, 512, 100, 0,
		 ARRAY[]::text[], '{}', 'RECREATE', '{}', '{}', '{}',
		 'blueprint', $5, NULL, false, $3),
		($6, $7, 'shared-group', 'GAME', 512, 2048, 30, 9,
		 ARRAY['public','lobby'], '{"motd":"other"}', 'RECREATE', '{}', '{}', '{}',
		 'image', NULL, 'other:image', true, $3)`,
		f.ownerGroup, f.ownerNetwork, fixedFixtureTime(), f.ownerInactiveGroup,
		f.ownerBlueprint, f.otherGroup, f.otherNetwork)
	f.exec(t, `INSERT INTO persistent_servers
		(id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
		 tags, properties, serverhost_id, workflows_config, source_type, blueprint_id,
		 image, active, created_at)
		VALUES
		($1, $2, 'shared-persistent', 'GAME', 512, 1024, 20, 3,
		 ARRAY['private'], '{"mode":"owner"}', $3, '{}', 'blueprint', $4, NULL, true, $5),
		($6, $7, 'shared-persistent', 'GAME', 512, 2048, 30, 7,
		 ARRAY['private'], '{"mode":"other"}', $8, '{}', 'blueprint', $9, NULL, true, $5)`,
		f.ownerPersistent, f.ownerNetwork, f.ownerHost, f.ownerBlueprint, fixedFixtureTime(),
		f.otherPersistent, f.otherNetwork, f.otherHost, f.otherBlueprint)
}

func (f *queryFixture) seedPluginsAndRelationships(t *testing.T) {
	t.Helper()
	f.exec(t, `INSERT INTO plugins (id, mc_network_id, name, source_type, source_value, created_at)
		VALUES ($1, $2, 'shared-plugin', 'hangar', 'owner', $3),
		       ($4, $2, 'alpha-plugin', 'url', 'owner-two', $3),
		       ($5, $6, 'shared-plugin', 'hangar', 'other', $3),
		       ($7, $6, 'alpha-plugin', 'url', 'other-two', $3)`,
		f.ownerPlugin, f.ownerNetwork, fixedFixtureTime(), f.ownerPluginTwo,
		f.otherPlugin, f.otherNetwork, f.otherPluginTwo)
	f.exec(t, `INSERT INTO plugin_assignments
		(id, mc_network_id, plugin_id, server_group_id, persistent_server_id, version, required, created_at)
		VALUES ($1, $2, $3, $4, NULL, NULL, false, $5),
		       ($6, $2, $7, NULL, $8, '', true, $5),
		       ($9, $10, $11, $12, NULL, 'other', true, $5),
		       ($13, $10, $11, NULL, $14, 'other-persistent', false, $5)`,
		f.ownerGroupAssignment, f.ownerNetwork, f.ownerPlugin, f.ownerGroup, fixedFixtureTime(),
		f.ownerPersistentAssignment, f.ownerPluginTwo, f.ownerPersistent,
		f.otherGroupAssignment, f.otherNetwork, f.otherPlugin, f.otherGroup,
		f.otherPersistentAssignment, f.otherPersistent)
	f.exec(t, `INSERT INTO plugin_collections (id, mc_network_id, name, created_at)
		VALUES ($1, $2, 'shared-collection', $3), ($4, $5, 'shared-collection', $3)`,
		f.ownerCollection, f.ownerNetwork, fixedFixtureTime(), f.otherCollection, f.otherNetwork)
	f.exec(t, `INSERT INTO plugin_collection_plugins
		(id, mc_network_id, plugin_collection_id, plugin_id, version, required, created_at)
		VALUES ($1, $2, $3, $4, NULL, false, $5),
		       ($6, $2, $3, $10, '', true, $5),
		       ($7, $8, $9, $11, 'other', true, $5),
		       ($12, $8, $9, $13, NULL, false, $5)`,
		f.ownerCollectionPlugin, f.ownerNetwork, f.ownerCollection, f.ownerPlugin,
		fixedFixtureTime(), f.ownerCollectionPluginTwo, f.otherCollectionPlugin,
		f.otherNetwork, f.otherCollection, f.ownerPluginTwo, f.otherPlugin,
		f.otherCollectionPluginTwo, f.otherPluginTwo)
	f.exec(t, `INSERT INTO plugin_collection_assignments
		(id, mc_network_id, plugin_collection_id, server_group_id, persistent_server_id, created_at)
		VALUES ($1, $2, $3, $4, NULL, $5),
		       ($6, $2, $3, NULL, $7, $5),
		       ($8, $9, $10, $11, NULL, $5),
		       ($12, $9, $10, NULL, $13, $5)`,
		f.ownerCollectionGroup, f.ownerNetwork, f.ownerCollection, f.ownerGroup, fixedFixtureTime(),
		f.ownerCollectionPersist, f.ownerPersistent, f.otherCollectionGroup,
		f.otherNetwork, f.otherCollection, f.otherGroup, f.otherCollectionPersist, f.otherPersistent)
}

func (f *queryFixture) seedServers(t *testing.T) {
	t.Helper()
	f.exec(t, `INSERT INTO servers
		(id, mc_network_id, server_group_id, persistent_server_id, serverhost_id,
		 numerical_id, ip, port, min_memory, max_memory, max_players, properties, state, created_at, updated_at)
		VALUES
		($1, $2, NULL, $3, $4, 1, '127.0.0.1', 25565, 512, 1024, 20, '{}', 'AVAILABLE', $5, $5),
		($6, $2, $7, NULL, $4, 1, '', 0, 256, 512, 100, '{}', 'STOPPED', $5, $5),
		($8, $2, $9, NULL, $4, 2, NULL, NULL, 512, 1024, 20, '{"seed":2}', 'AVAILABLE', $5, $5),
		($10, $11, $12, NULL, $13, 2, '10.0.0.2', 25566, 512, 2048, 30, '{"other":true}', 'AVAILABLE', $5, $5)`,
		f.ownerPersistentServer, f.ownerNetwork, f.ownerPersistent, f.ownerHost, fixedFixtureTime(),
		f.ownerInactiveServer, f.ownerInactiveGroup, f.ownerGroupServer, f.ownerGroup,
		f.otherGroupServer, f.otherNetwork, f.otherGroup, f.otherHost)
}

func (f *queryFixture) exec(t *testing.T, sql string, arguments ...any) {
	t.Helper()
	_, err := f.database.Exec(t.Context(), sql, arguments...)
	require.NoError(t, err, "seed query fixture")
}

func (f *queryFixture) clonePersistent(t *testing.T, id pgtype.UUID, name string) {
	t.Helper()
	f.exec(t, `INSERT INTO persistent_servers
		(id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
		 tags, properties, serverhost_id, workflows_config, source_type, blueprint_id,
		 image, active, created_at, updated_at)
		SELECT $1, mc_network_id, $2, type, min_memory, max_memory, max_players, priority,
		       tags, properties, serverhost_id, workflows_config, source_type, blueprint_id,
		       image, active, created_at, updated_at
		FROM persistent_servers WHERE id = $3`,
		id, name, f.ownerPersistent)
}

func (f *queryFixture) insertPersistentRuntime(
	t *testing.T,
	serverID, persistentID pgtype.UUID,
) {
	t.Helper()
	f.exec(t, `INSERT INTO servers
		(id, mc_network_id, persistent_server_id, serverhost_id, numerical_id,
		 ip, port, min_memory, max_memory, max_players, properties, state, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 1, '127.0.0.1', 25565, 512, 1024, 20,
		        '{}', 'AVAILABLE', $5, $5)`,
		serverID, f.ownerNetwork, persistentID, f.ownerHost, fixedFixtureTime())
}

func fixtureUUID(t *testing.T, suffix int) pgtype.UUID {
	t.Helper()
	return uuidToPgUUID(t, fmt.Sprintf("00000000-0000-0000-0000-%012d", suffix))
}

func fixedFixtureTime() time.Time {
	return time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
}

func constraintCode(err error) string {
	var postgresError interface{ SQLState() string }
	if errors.As(err, &postgresError) {
		return postgresError.SQLState()
	}
	return ""
}

func assertConstraintCode(
	t *testing.T,
	database testsupport.DBTX,
	wantCode string,
	operation func() error,
) {
	t.Helper()
	_, err := database.Exec(t.Context(), "SAVEPOINT expected_constraint")
	require.NoError(t, err, "create constraint savepoint")
	operationErr := operation()
	assertionMessage := "operation must fail with PostgreSQL constraint %s"
	require.Error(t, operationErr, assertionMessage, wantCode)
	require.Equal(t, wantCode, constraintCode(operationErr), assertionMessage, wantCode)
	_, err = database.Exec(t.Context(), "ROLLBACK TO SAVEPOINT expected_constraint")
	require.NoError(t, err, "recover transaction after expected constraint error")
}
