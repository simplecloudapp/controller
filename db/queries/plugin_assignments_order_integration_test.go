//go:build integration

package queries_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"
)

const sharedCreatedAt = "2026-01-02T03:04:05Z"

var integrationEnvironment *testsupport.Environment

type assignmentSeed struct {
	id         pgtype.UUID
	networkID  pgtype.UUID
	pluginID   pgtype.UUID
	targetID   pgtype.UUID
	targetKind string
}

type orderingFixture struct {
	networkIDs         []pgtype.UUID
	serverGroupID      pgtype.UUID
	persistentServerID pgtype.UUID
	networkOneIDs      []pgtype.UUID
	allIDs             []pgtype.UUID
	groupIDs           []pgtype.UUID
	persistentIDs      []pgtype.UUID
}

type pluginAssignmentListQueries interface {
	GetPluginAssignmentsForNetworks(context.Context, []pgtype.UUID) ([]db.PluginAssignment, error)
	GetPluginAssignmentsWithPluginDetailsForServerGroup(
		context.Context,
		pgtype.UUID,
	) ([]db.GetPluginAssignmentsWithPluginDetailsForServerGroupRow, error)
	GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork(
		context.Context,
		db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkParams,
	) ([]db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow, error)
	GetPluginAssignmentsWithPluginDetailsForPersistentServer(
		context.Context,
		pgtype.UUID,
	) ([]db.GetPluginAssignmentsWithPluginDetailsForPersistentServerRow, error)
	GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork(
		context.Context,
		db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkParams,
	) ([]db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow, error)
	ListPluginAssignmentsWithDetailsForNetwork(
		context.Context,
		pgtype.UUID,
	) ([]db.ListPluginAssignmentsWithDetailsForNetworkRow, error)
}

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var err error
	integrationEnvironment, err = testsupport.Start(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start integration environment: %v\n", err)
		os.Exit(1)
	}
	exitCode := m.Run()
	if err := integrationEnvironment.Close(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "close integration environment: %v\n", err)
		exitCode = 1
	}
	os.Exit(exitCode)
}

func TestPluginAssignmentListQueriesHaveDeterministicOrdering(t *testing.T) {
	ctx := context.Background()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		fixture, err := seedOrderingFixture(ctx, database)
		if err != nil {
			return err
		}
		return assertPluginAssignmentOrder(ctx, t, db.New(database), fixture)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertPluginAssignmentOrder(
	ctx context.Context,
	t *testing.T,
	queries pluginAssignmentListQueries,
	fixture orderingFixture,
) error {
	t.Helper()

	all, err := queries.GetPluginAssignmentsForNetworks(ctx, fixture.networkIDs)
	if err != nil {
		return fmt.Errorf("get assignments for networks: %w", err)
	}
	assertUUIDOrder(t, "GetPluginAssignmentsForNetworks", fixture.allIDs, assignmentIDs(all))

	group, err := queries.GetPluginAssignmentsWithPluginDetailsForServerGroup(ctx, fixture.serverGroupID)
	if err != nil {
		return fmt.Errorf("get assignments for server group: %w", err)
	}
	assertUUIDOrder(t, "GetPluginAssignmentsWithPluginDetailsForServerGroup", fixture.groupIDs, groupAssignmentIDs(group))

	groupByNetwork, err := queries.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork(
		ctx,
		db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkParams{
			ServerGroupID: fixture.serverGroupID,
			McNetworkID:   fixture.networkIDs[0],
		},
	)
	if err != nil {
		return fmt.Errorf("get assignments for server group by network: %w", err)
	}
	assertUUIDOrder(t, "GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork", fixture.groupIDs, groupByNetworkAssignmentIDs(groupByNetwork))

	return assertPersistentAndNetworkOrder(ctx, t, queries, fixture)
}

func assertPersistentAndNetworkOrder(
	ctx context.Context,
	t *testing.T,
	queries pluginAssignmentListQueries,
	fixture orderingFixture,
) error {
	t.Helper()

	persistent, err := queries.GetPluginAssignmentsWithPluginDetailsForPersistentServer(ctx, fixture.persistentServerID)
	if err != nil {
		return fmt.Errorf("get assignments for persistent server: %w", err)
	}
	assertUUIDOrder(t, "GetPluginAssignmentsWithPluginDetailsForPersistentServer", fixture.persistentIDs, persistentAssignmentIDs(persistent))

	persistentByNetwork, err := queries.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork(
		ctx,
		db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkParams{
			PersistentServerID: fixture.persistentServerID,
			McNetworkID:        fixture.networkIDs[0],
		},
	)
	if err != nil {
		return fmt.Errorf("get assignments for persistent server by network: %w", err)
	}
	assertUUIDOrder(t, "GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork", fixture.persistentIDs, persistentByNetworkAssignmentIDs(persistentByNetwork))

	network, err := queries.ListPluginAssignmentsWithDetailsForNetwork(ctx, fixture.networkIDs[0])
	if err != nil {
		return fmt.Errorf("list assignments with details for network: %w", err)
	}
	assertUUIDOrder(t, "ListPluginAssignmentsWithDetailsForNetwork", fixture.networkOneIDs, networkAssignmentIDs(network))
	return nil
}

func seedOrderingFixture(ctx context.Context, database testsupport.DBTX) (orderingFixture, error) {
	networkOne := mustUUID("10000000-0000-0000-0000-000000000001")
	networkTwo := mustUUID("10000000-0000-0000-0000-000000000002")
	groupOne := mustUUID("20000000-0000-0000-0000-000000000001")
	groupTwo := mustUUID("20000000-0000-0000-0000-000000000002")
	persistentOne := mustUUID("30000000-0000-0000-0000-000000000001")
	persistentTwo := mustUUID("30000000-0000-0000-0000-000000000002")

	if err := seedTargets(ctx, database, networkOne, networkTwo, groupOne, groupTwo, persistentOne, persistentTwo); err != nil {
		return orderingFixture{}, err
	}
	seeds := assignmentSeeds(networkOne, networkTwo, groupOne, groupTwo, persistentOne, persistentTwo)
	if err := seedPluginsAndAssignments(ctx, database, seeds); err != nil {
		return orderingFixture{}, err
	}

	return orderingFixture{
		networkIDs:         []pgtype.UUID{networkOne, networkTwo},
		serverGroupID:      groupOne,
		persistentServerID: persistentOne,
		networkOneIDs:      assignmentIDsBySequence(1, 2, 3, 4),
		allIDs:             assignmentIDsBySequence(1, 2, 3, 4, 5, 6, 7, 8),
		groupIDs:           assignmentIDsBySequence(1, 3),
		persistentIDs:      assignmentIDsBySequence(2, 4),
	}, nil
}

func seedTargets(
	ctx context.Context,
	database testsupport.DBTX,
	networkOne, networkTwo, groupOne, groupTwo, persistentOne, persistentTwo pgtype.UUID,
) error {
	for i, networkID := range []pgtype.UUID{networkTwo, networkOne} {
		if _, err := database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, $2)`, networkID, fmt.Sprintf("network-%d", i)); err != nil {
			return fmt.Errorf("insert network: %w", err)
		}
	}
	for i, target := range [][2]pgtype.UUID{{groupTwo, networkTwo}, {groupOne, networkOne}} {
		if _, err := database.Exec(ctx, `
			INSERT INTO server_groups
				(id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image)
			VALUES ($1, $2, $3, 'STATIC', 512, 1024, 20, 'REPLACE', 'image', 'example/image')
		`, target[0], target[1], fmt.Sprintf("group-%d", i)); err != nil {
			return fmt.Errorf("insert server group: %w", err)
		}
	}
	for i, target := range [][2]pgtype.UUID{{persistentTwo, networkTwo}, {persistentOne, networkOne}} {
		if _, err := database.Exec(ctx, `
			INSERT INTO persistent_servers
				(id, mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image)
			VALUES ($1, $2, $3, 'STATIC', 512, 1024, 20, 'image', 'example/image')
		`, target[0], target[1], fmt.Sprintf("persistent-%d", i)); err != nil {
			return fmt.Errorf("insert persistent server: %w", err)
		}
	}
	return nil
}

func assignmentSeeds(
	networkOne, networkTwo, groupOne, groupTwo, persistentOne, persistentTwo pgtype.UUID,
) []assignmentSeed {
	sorted := []assignmentSeed{
		newAssignmentSeed(1, networkOne, groupOne, "group"),
		newAssignmentSeed(2, networkOne, persistentOne, "persistent"),
		newAssignmentSeed(3, networkOne, groupOne, "group"),
		newAssignmentSeed(4, networkOne, persistentOne, "persistent"),
		newAssignmentSeed(5, networkTwo, groupTwo, "group"),
		newAssignmentSeed(6, networkTwo, persistentTwo, "persistent"),
		newAssignmentSeed(7, networkTwo, groupTwo, "group"),
		newAssignmentSeed(8, networkTwo, persistentTwo, "persistent"),
	}
	return []assignmentSeed{sorted[7], sorted[2], sorted[5], sorted[0], sorted[6], sorted[3], sorted[4], sorted[1]}
}

func newAssignmentSeed(sequence int, networkID, targetID pgtype.UUID, targetKind string) assignmentSeed {
	return assignmentSeed{
		id:         mustUUID(fmt.Sprintf("50000000-0000-0000-0000-%012d", sequence)),
		networkID:  networkID,
		pluginID:   mustUUID(fmt.Sprintf("40000000-0000-0000-0000-%012d", sequence)),
		targetID:   targetID,
		targetKind: targetKind,
	}
}

func seedPluginsAndAssignments(
	ctx context.Context,
	database testsupport.DBTX,
	seeds []assignmentSeed,
) error {
	for i, seed := range seeds {
		if _, err := database.Exec(ctx, `
			INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
			VALUES ($1, $2, $3, 'url', $4)
		`, seed.pluginID, seed.networkID, fmt.Sprintf("plugin-%d", i), fmt.Sprintf("https://example.test/%d.jar", i)); err != nil {
			return fmt.Errorf("insert plugin: %w", err)
		}

		serverGroupID, persistentServerID := nullableTargets(seed)
		if _, err := database.Exec(ctx, `
			INSERT INTO plugin_assignments
				(id, mc_network_id, plugin_id, server_group_id, persistent_server_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $6)
		`, seed.id, seed.networkID, seed.pluginID, serverGroupID, persistentServerID, sharedCreatedAt); err != nil {
			return fmt.Errorf("insert plugin assignment: %w", err)
		}
	}
	return nil
}

func nullableTargets(seed assignmentSeed) (pgtype.UUID, pgtype.UUID) {
	if seed.targetKind == "group" {
		return seed.targetID, pgtype.UUID{}
	}
	return pgtype.UUID{}, seed.targetID
}

func assignmentIDsBySequence(sequences ...int) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(sequences))
	for _, sequence := range sequences {
		ids = append(ids, mustUUID(fmt.Sprintf("50000000-0000-0000-0000-%012d", sequence)))
	}
	return ids
}

func mustUUID(value string) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		panic(err)
	}
	return id
}

func assertUUIDOrder(t *testing.T, query string, want, got []pgtype.UUID) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s returned IDs\n got: %v\nwant: %v", query, got, want)
	}
}

func assignmentIDs(rows []db.PluginAssignment) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func groupAssignmentIDs(rows []db.GetPluginAssignmentsWithPluginDetailsForServerGroupRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func groupByNetworkAssignmentIDs(rows []db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func persistentAssignmentIDs(rows []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func persistentByNetworkAssignmentIDs(rows []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func networkAssignmentIDs(rows []db.ListPluginAssignmentsWithDetailsForNetworkRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}
