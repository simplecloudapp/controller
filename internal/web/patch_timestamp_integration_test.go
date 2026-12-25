//go:build integration

package web

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
)

var webIntegrationEnvironment *testsupport.Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var err error
	webIntegrationEnvironment, err = testsupport.Start(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start integration environment: %v\n", err)
		os.Exit(1)
	}

	exitCode := m.Run()
	if err := webIntegrationEnvironment.Close(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "close integration environment: %v\n", err)
		exitCode = 1
	}
	os.Exit(exitCode)
}

const patchTimestampAPIKeyID = "50000000-0000-0000-0000-000000000001"

type patchTimestampFixture struct {
	networkID          pgtype.UUID
	serverGroupID      pgtype.UUID
	persistentServerID pgtype.UUID
	serverID           pgtype.UUID
}

func seedPatchTimestampFixture(ctx context.Context, database testsupport.DBTX) (patchTimestampFixture, error) {
	fixture := patchTimestampFixture{
		networkID:          mustPatchUUID("10000000-0000-0000-0000-000000000001"),
		serverGroupID:      mustPatchUUID("20000000-0000-0000-0000-000000000001"),
		persistentServerID: mustPatchUUID("30000000-0000-0000-0000-000000000001"),
		serverID:           mustPatchUUID("40000000-0000-0000-0000-000000000001"),
	}
	statements := []struct {
		name string
		sql  string
		args []any
	}{
		{
			name: "network",
			sql: `
		INSERT INTO mc_networks (id, name)
		VALUES ($1, 'timestamp-network')`,
			args: []any{fixture.networkID},
		},
		{
			name: "server group",
			sql: `
		INSERT INTO server_groups (
			id, mc_network_id, name, type, min_memory, max_memory, max_players,
			deployment_strategy, deployment_config, scaling_config, workflows_config,
			source_type, image
		) VALUES (
			$1, $2, 'timestamp-group', 'SERVER', 512, 1024, 20,
			'REPLACE', '{"strategy":"REPLACE","hosts":[]}',
			'{"min_servers":0,"max_servers":1,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}',
			'{"when":{"start":[],"stop":[]},"manual":[]}',
			'image', 'example/group'
		)`,
			args: []any{fixture.serverGroupID, fixture.networkID},
		},
		{
			name: "persistent server",
			sql: `
		INSERT INTO persistent_servers (
			id, mc_network_id, name, type, min_memory, max_memory, max_players,
			workflows_config, source_type, image
		) VALUES (
			$1, $2, 'timestamp-persistent', 'SERVER', 512, 1024, 20,
			'{"when":{"start":[],"stop":[]},"manual":[]}',
			'image', 'example/persistent'
		)`,
			args: []any{fixture.persistentServerID, fixture.networkID},
		},
		{
			name: "server",
			sql: `
		INSERT INTO servers (
			id, mc_network_id, server_group_id, numerical_id,
			min_memory, max_memory, max_players, state
		) VALUES ($1, $2, $3, 1, 512, 1024, 20, 'AVAILABLE')`,
			args: []any{fixture.serverID, fixture.networkID, fixture.serverGroupID},
		},
	}
	for _, statement := range statements {
		if _, err := database.Exec(ctx, statement.sql, statement.args...); err != nil {
			return patchTimestampFixture{}, fmt.Errorf("seed PATCH timestamp %s: %w", statement.name, err)
		}
	}
	return fixture, nil
}

func newPatchTimestampRequest(
	t *testing.T,
	database testsupport.DBTX,
	networkID pgtype.UUID,
	fixedTime time.Time,
) *HTTPNetworkScopedRequest {
	t.Helper()

	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close memory store: %v", err)
		}
	})
	scope, err := networkscope.NewFactory(database, nil).ForNetworkUUID(networkID)
	if err != nil {
		t.Fatalf("create network scope: %v", err)
	}
	txBeginner, ok := database.(networkTransactionBeginner)
	if !ok {
		t.Fatal("integration database does not support nested transactions")
	}
	return &HTTPNetworkScopedRequest{
		networkID:    networkID.String(),
		scope:        scope,
		queries:      scope.Queries(),
		txBeginner:   txBeginner,
		publisher:    events.NewEventPublisher(nil, nil, nil),
		metricsStore: cache.NewMetricsStore(store, time.Minute),
		metadataStore: cache.NewMetadataStore(
			store,
			time.Minute,
		),
		clock: clock.NewFixed(fixedTime),
		// Audited writes need an identifiable caller. The key needn't exist.
		authResult: AuthResult{IsFullAccess: true, AuthMethod: "password", APIKeyID: patchTimestampAPIKeyID},
	}
}

func mustPatchUUID(value string) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		panic(err)
	}
	return id
}
