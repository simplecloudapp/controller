package reconciliation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestAddMetricsToServersPreservesMissingAndFreshObservations(t *testing.T) {
	metricsStore := newNetworkDataMetricsStore(t)
	executor := newNetworkDataExecutor(newNetworkDataSources())
	executor.metricsStore = metricsStore
	server := db.Server{ID: pgtype.UUID{Bytes: [16]byte{15: 1}, Valid: true}}

	withoutMetrics, err := executor.addMetricsToServersAt(t.Context(), []db.Server{server}, time.Now())
	if err != nil {
		t.Fatalf("addMetricsToServersAt() missing error = %v", err)
	}
	if withoutMetrics[0].MetricsFresh {
		t.Fatalf("missing observation = %#v, want missing and not fresh", withoutMetrics[0])
	}

	if err := metricsStore.SetServerMetrics(t.Context(), server.ID.String(), cache.ServerMetrics{PlayerCount: 0}); err != nil {
		t.Fatalf("SetServerMetrics() error = %v", err)
	}
	withMetrics, err := executor.addMetricsToServersAt(t.Context(), []db.Server{server}, time.Now())
	if err != nil {
		t.Fatalf("addMetricsToServersAt() observed error = %v", err)
	}
	if !withMetrics[0].MetricsFresh {
		t.Fatalf("observed zero-player metrics = %#v, want present and fresh", withMetrics[0])
	}
}

func TestAddMetricsToServersUsesProvidedSnapshotTime(t *testing.T) {
	metricsStore := newNetworkDataMetricsStore(t)
	executor := newNetworkDataExecutor(newNetworkDataSources())
	executor.metricsStore = metricsStore
	server := db.Server{ID: pgtype.UUID{Bytes: [16]byte{15: 2}, Valid: true}}
	snapshotAt := time.Date(2026, time.August, 1, 10, 0, 0, 0, time.UTC)

	servers, err := executor.addMetricsToServersAt(t.Context(), []db.Server{server}, snapshotAt)

	if err != nil {
		t.Fatalf("addMetricsToServersAt() error = %v", err)
	}
	if got := servers[0].SnapshotAt; !got.Equal(snapshotAt) {
		t.Fatalf("snapshot time = %v, want %v", got, snapshotAt)
	}
}

func newNetworkDataMetricsStore(t *testing.T) cache.MetricsStore {
	t.Helper()

	backend := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		if err := backend.Close(); err != nil {
			t.Fatalf("close metrics backend: %v", err)
		}
	})
	return cache.NewMetricsStore(backend, time.Minute)
}

type networkDataSources struct {
	serverGroups      func(context.Context, []pgtype.UUID) ([]db.ServerGroup, error)
	servers           func(context.Context, []pgtype.UUID) ([]db.Server, error)
	serverHosts       func(context.Context, []pgtype.UUID) ([]db.Serverhost, error)
	blueprints        func(context.Context, []pgtype.UUID) ([]db.Blueprint, error)
	persistentServers func(context.Context, []pgtype.UUID) ([]db.PersistentServer, error)
	manualStarts      func(context.Context, []pgtype.UUID) ([]db.ManualServerStart, error)
	rollingRestarts   func(context.Context, []pgtype.UUID) ([]db.RollingRestart, error)
	plugins           func(context.Context, []pgtype.UUID) ([]db.Plugin, error)
	pluginAssignments func(context.Context, []pgtype.UUID) ([]db.PluginAssignment, error)
}

func newNetworkDataSources() *networkDataSources {
	return &networkDataSources{
		serverGroups: func(context.Context, []pgtype.UUID) ([]db.ServerGroup, error) {
			return nil, nil
		},
		servers: func(context.Context, []pgtype.UUID) ([]db.Server, error) {
			return nil, nil
		},
		serverHosts: func(context.Context, []pgtype.UUID) ([]db.Serverhost, error) {
			return nil, nil
		},
		blueprints: func(context.Context, []pgtype.UUID) ([]db.Blueprint, error) {
			return nil, nil
		},
		persistentServers: func(context.Context, []pgtype.UUID) ([]db.PersistentServer, error) {
			return nil, nil
		},
		manualStarts: func(context.Context, []pgtype.UUID) ([]db.ManualServerStart, error) {
			return nil, nil
		},
		rollingRestarts: func(context.Context, []pgtype.UUID) ([]db.RollingRestart, error) {
			return nil, nil
		},
		plugins: func(context.Context, []pgtype.UUID) ([]db.Plugin, error) {
			return nil, nil
		},
		pluginAssignments: func(context.Context, []pgtype.UUID) ([]db.PluginAssignment, error) {
			return nil, nil
		},
	}
}

func (s *networkDataSources) GetServerGroupsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.ServerGroup, error) {
	return s.serverGroups(ctx, ids)
}

func (s *networkDataSources) GetServersForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.Server, error) {
	return s.servers(ctx, ids)
}

func (s *networkDataSources) GetServerHostsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.Serverhost, error) {
	return s.serverHosts(ctx, ids)
}

func (s *networkDataSources) GetBlueprintsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.Blueprint, error) {
	return s.blueprints(ctx, ids)
}

func (s *networkDataSources) GetPersistentServersForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.PersistentServer, error) {
	return s.persistentServers(ctx, ids)
}

func (s *networkDataSources) GetManualServerStartsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.ManualServerStart, error) {
	return s.manualStarts(ctx, ids)
}

func (s *networkDataSources) GetRollingRestartsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.RollingRestart, error) {
	return s.rollingRestarts(ctx, ids)
}

func (s *networkDataSources) GetPluginsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.Plugin, error) {
	return s.plugins(ctx, ids)
}

func (s *networkDataSources) GetPluginAssignmentsForNetworks(ctx context.Context, ids []pgtype.UUID) ([]db.PluginAssignment, error) {
	return s.pluginAssignments(ctx, ids)
}

func newNetworkDataExecutor(sources *networkDataSources) *Executor {
	return &Executor{
		database: DatabaseDependencies{NetworkData: sources},
	}
}

func TestFetchAllNetworkDataBuildsEveryIndex(t *testing.T) {
	networkID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	networks := []db.McNetwork{{ID: networkID}}
	sources := newNetworkDataSources()
	sources.serverGroups = func(context.Context, []pgtype.UUID) ([]db.ServerGroup, error) {
		return []db.ServerGroup{{McNetworkID: networkID}}, nil
	}
	sources.servers = func(context.Context, []pgtype.UUID) ([]db.Server, error) {
		return []db.Server{{McNetworkID: networkID}}, nil
	}
	sources.serverHosts = func(context.Context, []pgtype.UUID) ([]db.Serverhost, error) {
		return []db.Serverhost{{McNetworkID: networkID}}, nil
	}
	sources.blueprints = func(context.Context, []pgtype.UUID) ([]db.Blueprint, error) {
		return []db.Blueprint{{McNetworkID: networkID}}, nil
	}
	sources.persistentServers = func(context.Context, []pgtype.UUID) ([]db.PersistentServer, error) {
		return []db.PersistentServer{{McNetworkID: networkID}}, nil
	}
	sources.manualStarts = func(context.Context, []pgtype.UUID) ([]db.ManualServerStart, error) {
		return []db.ManualServerStart{{McNetworkID: networkID}}, nil
	}
	sources.rollingRestarts = func(context.Context, []pgtype.UUID) ([]db.RollingRestart, error) {
		return []db.RollingRestart{{McNetworkID: networkID}}, nil
	}
	sources.plugins = func(context.Context, []pgtype.UUID) ([]db.Plugin, error) {
		return []db.Plugin{{McNetworkID: networkID}}, nil
	}
	sources.pluginAssignments = func(context.Context, []pgtype.UUID) ([]db.PluginAssignment, error) {
		return []db.PluginAssignment{{McNetworkID: networkID}}, nil
	}

	data, err := newNetworkDataExecutor(sources).fetchAllNetworkData(t.Context(), networks)
	if err != nil {
		t.Fatalf("fetchAllNetworkData() error = %v, want nil", err)
	}

	assertNetworkIndex(t, "server groups", data.ServerGroups, data.ServerGroupsByNetwork, networkID, serverGroupNetworkID)
	assertNetworkIndex(t, "servers", data.Servers, data.ServersByNetwork, networkID, serverNetworkID)
	assertNetworkIndex(t, "server hosts", data.ServerHosts, data.ServerHostsByNetwork, networkID, serverHostNetworkID)
	assertNetworkIndex(t, "blueprints", data.Blueprints, data.BlueprintsByNetwork, networkID, blueprintNetworkID)
	assertNetworkIndex(t, "persistent servers", data.PersistentServers, data.PersistentServersByNetwork, networkID, persistentServerNetworkID)
	assertNetworkIndex(t, "manual starts", data.ManualServerStarts, data.ManualServerStartsByNetwork, networkID, manualServerStartNetworkID)
	assertNetworkIndex(t, "rolling restarts", data.RollingRestarts, data.RollingRestartsByNetwork, networkID, rollingRestartNetworkID)
	assertNetworkIndex(t, "plugins", data.Plugins, data.PluginsByNetwork, networkID, pluginNetworkID)
	assertNetworkIndex(t, "plugin assignments", data.PluginAssignments, data.PluginAssignmentsByNetwork, networkID, pluginAssignmentNetworkID)
}

func TestFetchAllNetworkDataHonorsCallerCancellation(t *testing.T) {
	started := make(chan struct{})
	sources := newNetworkDataSources()
	sources.rollingRestarts = func(ctx context.Context, _ []pgtype.UUID) ([]db.RollingRestart, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}

	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := newNetworkDataExecutor(sources).fetchAllNetworkData(
			ctx,
			[]db.McNetwork{{ID: pgtype.UUID{Valid: true}}},
		)
		result <- err
	}()

	<-started
	cancel()

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("fetchAllNetworkData() error = nil, want cancellation error")
		}
		wantContext := "failed to fetch rolling restarts for 1 networks: context canceled"
		if !strings.Contains(err.Error(), wantContext) {
			t.Fatalf("fetchAllNetworkData() error = %q, want source context %q", err, wantContext)
		}
	case <-time.After(time.Second):
		t.Fatal("fetchAllNetworkData() did not return promptly after caller cancellation")
	}
}

func TestFetchAllNetworkDataCancelsBlockedFetchesAfterFailure(t *testing.T) {
	sourceErr := errors.New("server group source unavailable")
	blockedFetchStarted := make(chan struct{})
	blockedFetchCanceled := make(chan struct{})
	sources := newNetworkDataSources()
	sources.rollingRestarts = func(ctx context.Context, _ []pgtype.UUID) ([]db.RollingRestart, error) {
		close(blockedFetchStarted)
		<-ctx.Done()
		close(blockedFetchCanceled)
		return nil, ctx.Err()
	}
	sources.serverGroups = func(context.Context, []pgtype.UUID) ([]db.ServerGroup, error) {
		<-blockedFetchStarted
		return nil, sourceErr
	}

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	data, err := newNetworkDataExecutor(sources).fetchAllNetworkData(
		ctx,
		[]db.McNetwork{{ID: pgtype.UUID{Valid: true}}},
	)
	elapsed := time.Since(start)

	if data != nil {
		t.Fatalf("fetchAllNetworkData() data = %#v, want nil after source failure", data)
	}
	if !errors.Is(err, sourceErr) {
		t.Fatalf("fetchAllNetworkData() error = %v, want wrapped source error", err)
	}
	wantContext := "failed to fetch server groups for 1 networks: server group source unavailable"
	if !strings.Contains(err.Error(), wantContext) {
		t.Fatalf("fetchAllNetworkData() error = %q, want source context %q", err, wantContext)
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("fetchAllNetworkData() took %v, want peer failure to cancel blocked fetch promptly", elapsed)
	}
	select {
	case <-blockedFetchCanceled:
	default:
		t.Fatal("fetchAllNetworkData() returned before the blocked fetch observed cancellation")
	}
}

func assertNetworkIndex[T any](
	t *testing.T,
	name string,
	items []T,
	index map[pgtype.UUID][]T,
	networkID pgtype.UUID,
	getNetworkID func(T) pgtype.UUID,
) {
	t.Helper()
	if len(items) != 1 {
		t.Fatalf("%s items = %d, want 1", name, len(items))
	}
	if len(index) != 1 || len(index[networkID]) != 1 {
		t.Fatalf("%s index = %#v, want one item under network %s", name, index, networkID.String())
	}
	if got := getNetworkID(index[networkID][0]); got != networkID {
		t.Fatalf("%s indexed network = %s, want %s", name, got.String(), networkID.String())
	}
}

func TestFetchAllNetworkDataBatchesRollingRestartsAndIsolatesNetworkViews(t *testing.T) {
	networkOne := db.McNetwork{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}}
	networkTwo := db.McNetwork{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}}
	emptyNetwork := db.McNetwork{ID: pgtype.UUID{Bytes: [16]byte{3}, Valid: true}}
	groupOne := pgtype.UUID{Bytes: [16]byte{11}, Valid: true}
	groupTwo := pgtype.UUID{Bytes: [16]byte{12}, Valid: true}
	groupThree := pgtype.UUID{Bytes: [16]byte{13}, Valid: true}
	restarts := []db.RollingRestart{
		{McNetworkID: networkOne.ID, ServerGroupID: groupOne},
		{McNetworkID: networkOne.ID, ServerGroupID: groupTwo},
		{McNetworkID: networkTwo.ID, ServerGroupID: groupThree},
	}
	sources := newNetworkDataSources()
	calls := 0
	var requestedIDs []pgtype.UUID
	sources.rollingRestarts = func(_ context.Context, ids []pgtype.UUID) ([]db.RollingRestart, error) {
		calls++
		requestedIDs = slices.Clone(ids)
		return restarts, nil
	}
	executor := newNetworkDataExecutor(sources)
	data, err := executor.fetchAllNetworkData(t.Context(), []db.McNetwork{networkOne, networkTwo, emptyNetwork})
	require.NoError(t, err)
	require.Equal(t, 1, calls, "all networks and groups must share one restart read")
	require.Equal(t, []pgtype.UUID{networkOne.ID, networkTwo.ID, emptyNetwork.ID}, requestedIDs)
	require.Equal(t, restarts, data.RollingRestarts)
	require.Equal(t, restarts[:2], data.RollingRestartsByNetwork[networkOne.ID])
	require.Equal(t, restarts[2:], data.RollingRestartsByNetwork[networkTwo.ID])
	require.Empty(t, data.RollingRestartsByNetwork[emptyNetwork.ID])
	for _, tc := range []struct {
		network db.McNetwork
		want    []db.RollingRestart
	}{{networkOne, restarts[:2]}, {networkTwo, restarts[2:]}, {emptyNetwork, nil}} {
		info, err := executor.createNetworkInfo(t.Context(), tc.network, data)
		require.NoError(t, err)
		require.Equal(t, tc.want, info.GetRollingRestarts(), "network view must contain only its own operations")
	}
	require.Equal(t, 1, calls, "creating network views must not query restarts again")
}
