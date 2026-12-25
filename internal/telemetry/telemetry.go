package telemetry

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Telemetry records controller metrics and reconciliation traces.
type Telemetry interface {
	RecordServerMetrics(ctx context.Context, serverID uuid.UUID, serverName string, serverType string, groupID *uuid.UUID, groupName string, persistentServerID *uuid.UUID, persistentServerName string, networkID uuid.UUID, networkName string, cpuPercent float64, memoryMB float64, playerCount int64)
	RecordServerLifecycle(ctx context.Context, serverID uuid.UUID, serverName string, serverType string, groupID *uuid.UUID, groupName string, persistentServerID *uuid.UUID, persistentServerName string, networkID uuid.UUID, networkName string, event string)
	RecordGroupMetrics(ctx context.Context, groupID uuid.UUID, networkID uuid.UUID, groupName string, networkName string, scalingMode string, totalServers int, totalPlayers int64, avgCPU float64, avgMemoryMB float64)
	RecordNetworkMetrics(ctx context.Context, networkID uuid.UUID, networkName string, groupCount int, serverCount int, blueprintCount int)
	RecordReconcilerExecution(ctx context.Context, duration time.Duration, success bool, networksReconciled int, groupsReconciled int, serversReconciled int)
	StartNetworkReconciliationSpan(ctx context.Context, networkID uuid.UUID, networkName string) (context.Context, trace.Span)
	StartGroupReconciliationSpan(ctx context.Context, groupID uuid.UUID, groupName string, networkID uuid.UUID) (context.Context, trace.Span)
	StartPersistentServerReconciliationSpan(ctx context.Context, persistentServerID uuid.UUID, persistentServerName string, networkID uuid.UUID) (context.Context, trace.Span)
	StartReconcilerTickSpan(ctx context.Context) (context.Context, trace.Span)
}

type telemetryImpl struct {
	provider *Provider

	serverInstruments
	groupInstruments
	networkInstruments
	reconcilerInstruments
}

type serverInstruments struct {
	serverCPUUsage    metric.Float64Histogram
	serverMemoryUsage metric.Float64Histogram
	serverPlayerCount metric.Int64Gauge
	serverOnlineCount metric.Int64UpDownCounter
}

type groupInstruments struct {
	groupServerCount metric.Int64Gauge
	groupPlayerCount metric.Int64Gauge
	groupAvgCPU      metric.Float64Gauge
	groupAvgMemory   metric.Float64Gauge
}

type networkInstruments struct {
	networkGroupCount     metric.Int64Gauge
	networkServerCount    metric.Int64Gauge
	networkBlueprintCount metric.Int64Gauge
}

type reconcilerInstruments struct {
	reconcilerDuration      metric.Float64Histogram
	reconcilerSuccessCount  metric.Int64Counter
	reconcilerErrorCount    metric.Int64Counter
	reconcilerNetworksCount metric.Int64Counter
	reconcilerGroupsCount   metric.Int64Counter
	reconcilerServersCount  metric.Int64Counter
}

type noOpTelemetry struct{}

func (n *noOpTelemetry) RecordServerMetrics(_ context.Context, _ uuid.UUID, _ string, _ string, _ *uuid.UUID, _ string, _ *uuid.UUID, _ string, _ uuid.UUID, _ string, _ float64, _ float64, _ int64) {
}

func (n *noOpTelemetry) RecordServerLifecycle(_ context.Context, _ uuid.UUID, _ string, _ string, _ *uuid.UUID, _ string, _ *uuid.UUID, _ string, _ uuid.UUID, _ string, _ string) {
}

func (n *noOpTelemetry) RecordGroupMetrics(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ string, _ string, _ string, _ int, _ int64, _ float64, _ float64) {
}

func (n *noOpTelemetry) RecordNetworkMetrics(_ context.Context, _ uuid.UUID, _ string, _ int, _ int, _ int) {
}

func (n *noOpTelemetry) RecordReconcilerExecution(_ context.Context, _ time.Duration, _ bool, _ int, _ int, _ int) {
}

func (n *noOpTelemetry) StartNetworkReconciliationSpan(ctx context.Context, _ uuid.UUID, _ string) (context.Context, trace.Span) {
	return ctx, trace.SpanFromContext(ctx)
}

func (n *noOpTelemetry) StartGroupReconciliationSpan(ctx context.Context, _ uuid.UUID, _ string, _ uuid.UUID) (context.Context, trace.Span) {
	return ctx, trace.SpanFromContext(ctx)
}

func (n *noOpTelemetry) StartPersistentServerReconciliationSpan(ctx context.Context, _ uuid.UUID, _ string, _ uuid.UUID) (context.Context, trace.Span) {
	return ctx, trace.SpanFromContext(ctx)
}

func (n *noOpTelemetry) StartReconcilerTickSpan(ctx context.Context) (context.Context, trace.Span) {
	return ctx, trace.SpanFromContext(ctx)
}

// NewTelemetry creates telemetry instruments backed by provider.
func NewTelemetry(provider *Provider) (Telemetry, error) {
	if !provider.Enabled() {
		return &noOpTelemetry{}, nil
	}

	meter := provider.Meter()
	server, err := newServerInstruments(meter)
	if err != nil {
		return nil, err
	}
	group, err := newGroupInstruments(meter)
	if err != nil {
		return nil, err
	}
	network, err := newNetworkInstruments(meter)
	if err != nil {
		return nil, err
	}
	reconciler, err := newReconcilerInstruments(meter)
	if err != nil {
		return nil, err
	}

	return &telemetryImpl{
		provider:              provider,
		serverInstruments:     server,
		groupInstruments:      group,
		networkInstruments:    network,
		reconcilerInstruments: reconciler,
	}, nil
}

func newServerInstruments(meter metric.Meter) (serverInstruments, error) {
	serverCPUUsage, err := meter.Float64Histogram(
		"server.cpu_usage_percent",
		metric.WithDescription("CPU usage percentage of the server"),
		metric.WithUnit("%"),
	)
	if err != nil {
		return serverInstruments{}, err
	}

	serverMemoryUsage, err := meter.Float64Histogram(
		"server.memory_usage_mb",
		metric.WithDescription("Memory usage in megabytes of the server"),
		metric.WithUnit("MB"),
	)
	if err != nil {
		return serverInstruments{}, err
	}

	serverPlayerCount, err := meter.Int64Gauge(
		"server.player_count",
		metric.WithDescription("Number of players on the server"),
		metric.WithUnit("players"),
	)
	if err != nil {
		return serverInstruments{}, err
	}

	serverOnlineCount, err := meter.Int64UpDownCounter(
		"server.online_count",
		metric.WithDescription("Number of online servers"),
		metric.WithUnit("servers"),
	)
	if err != nil {
		return serverInstruments{}, err
	}

	return serverInstruments{
		serverCPUUsage:    serverCPUUsage,
		serverMemoryUsage: serverMemoryUsage,
		serverPlayerCount: serverPlayerCount,
		serverOnlineCount: serverOnlineCount,
	}, nil
}

func newGroupInstruments(meter metric.Meter) (groupInstruments, error) {
	groupServerCount, err := meter.Int64Gauge(
		"group.server_count",
		metric.WithDescription("Total number of servers in the group"),
		metric.WithUnit("servers"),
	)
	if err != nil {
		return groupInstruments{}, err
	}

	groupPlayerCount, err := meter.Int64Gauge(
		"group.player_count",
		metric.WithDescription("Total number of players across all servers in the group"),
		metric.WithUnit("players"),
	)
	if err != nil {
		return groupInstruments{}, err
	}

	groupAvgCPU, err := meter.Float64Gauge(
		"group.avg_cpu_percent",
		metric.WithDescription("Average CPU usage percentage across servers in the group"),
		metric.WithUnit("%"),
	)
	if err != nil {
		return groupInstruments{}, err
	}

	groupAvgMemory, err := meter.Float64Gauge(
		"group.avg_memory_mb",
		metric.WithDescription("Average memory usage in megabytes across servers in the group"),
		metric.WithUnit("MB"),
	)
	if err != nil {
		return groupInstruments{}, err
	}

	return groupInstruments{
		groupServerCount: groupServerCount,
		groupPlayerCount: groupPlayerCount,
		groupAvgCPU:      groupAvgCPU,
		groupAvgMemory:   groupAvgMemory,
	}, nil
}

func newNetworkInstruments(meter metric.Meter) (networkInstruments, error) {
	networkGroupCount, err := meter.Int64Gauge(
		"network.group_count",
		metric.WithDescription("Total number of server groups in the network"),
		metric.WithUnit("groups"),
	)
	if err != nil {
		return networkInstruments{}, err
	}

	networkServerCount, err := meter.Int64Gauge(
		"network.server_count",
		metric.WithDescription("Total number of servers in the network"),
		metric.WithUnit("servers"),
	)
	if err != nil {
		return networkInstruments{}, err
	}

	networkBlueprintCount, err := meter.Int64Gauge(
		"network.blueprint_count",
		metric.WithDescription("Total number of blueprints in the network"),
		metric.WithUnit("blueprints"),
	)
	if err != nil {
		return networkInstruments{}, err
	}

	return networkInstruments{
		networkGroupCount:     networkGroupCount,
		networkServerCount:    networkServerCount,
		networkBlueprintCount: networkBlueprintCount,
	}, nil
}

func newReconcilerInstruments(meter metric.Meter) (reconcilerInstruments, error) {
	reconcilerDuration, err := meter.Float64Histogram(
		"reconciler.execution_duration_seconds",
		metric.WithDescription("Duration of reconciler execution"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	reconcilerSuccessCount, err := meter.Int64Counter(
		"reconciler.executions_total",
		metric.WithDescription("Total number of successful reconciler executions"),
		metric.WithUnit("executions"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	reconcilerErrorCount, err := meter.Int64Counter(
		"reconciler.errors_total",
		metric.WithDescription("Total number of reconciler errors"),
		metric.WithUnit("errors"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	reconcilerNetworksCount, err := meter.Int64Counter(
		"reconciler.networks_reconciled_total",
		metric.WithDescription("Total number of networks reconciled"),
		metric.WithUnit("networks"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	reconcilerGroupsCount, err := meter.Int64Counter(
		"reconciler.groups_reconciled_total",
		metric.WithDescription("Total number of groups reconciled"),
		metric.WithUnit("groups"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	reconcilerServersCount, err := meter.Int64Counter(
		"reconciler.servers_reconciled_total",
		metric.WithDescription("Total number of servers reconciled"),
		metric.WithUnit("servers"),
	)
	if err != nil {
		return reconcilerInstruments{}, err
	}

	return reconcilerInstruments{
		reconcilerDuration:      reconcilerDuration,
		reconcilerSuccessCount:  reconcilerSuccessCount,
		reconcilerErrorCount:    reconcilerErrorCount,
		reconcilerNetworksCount: reconcilerNetworksCount,
		reconcilerGroupsCount:   reconcilerGroupsCount,
		reconcilerServersCount:  reconcilerServersCount,
	}, nil
}

func (t *telemetryImpl) RecordServerMetrics(ctx context.Context, serverID uuid.UUID, serverName string, serverType string, groupID *uuid.UUID, groupName string, persistentServerID *uuid.UUID, persistentServerName string, networkID uuid.UUID, networkName string, cpuPercent float64, memoryMB float64, playerCount int64) {
	attrs := []attribute.KeyValue{
		attribute.String("server_id", serverID.String()),
		attribute.String("server_name", serverName),
		attribute.String("server_type", serverType),
		attribute.String("network_id", networkID.String()),
		attribute.String("network_name", networkName),
	}
	if groupID != nil {
		attrs = append(attrs, attribute.String("group_id", groupID.String()))
		if groupName != "" {
			attrs = append(attrs, attribute.String("group_name", groupName))
		}
	}
	if persistentServerID != nil {
		attrs = append(attrs, attribute.String("persistent_server_id", persistentServerID.String()))
		if persistentServerName != "" {
			attrs = append(attrs, attribute.String("persistent_server_name", persistentServerName))
		}
	}

	t.serverCPUUsage.Record(ctx, cpuPercent, metric.WithAttributes(attrs...))
	t.serverMemoryUsage.Record(ctx, memoryMB, metric.WithAttributes(attrs...))
	t.serverPlayerCount.Record(ctx, playerCount, metric.WithAttributes(attrs...))
}

func (t *telemetryImpl) RecordServerLifecycle(ctx context.Context, serverID uuid.UUID, serverName string, serverType string, groupID *uuid.UUID, groupName string, persistentServerID *uuid.UUID, persistentServerName string, networkID uuid.UUID, networkName string, event string) {
	attrs := []attribute.KeyValue{
		attribute.String("server_id", serverID.String()),
		attribute.String("server_name", serverName),
		attribute.String("server_type", serverType),
		attribute.String("network_id", networkID.String()),
		attribute.String("network_name", networkName),
		attribute.String("event", event),
	}
	if groupID != nil {
		attrs = append(attrs, attribute.String("group_id", groupID.String()))
		if groupName != "" {
			attrs = append(attrs, attribute.String("group_name", groupName))
		}
	}
	if persistentServerID != nil {
		attrs = append(attrs, attribute.String("persistent_server_id", persistentServerID.String()))
		if persistentServerName != "" {
			attrs = append(attrs, attribute.String("persistent_server_name", persistentServerName))
		}
	}

	delta, record := serverLifecycleDelta(event)
	if record {
		t.serverOnlineCount.Add(ctx, delta, metric.WithAttributes(attrs...))
	}
}

func serverLifecycleDelta(event string) (int64, bool) {
	switch event {
	case "start":
		return 1, true
	case "stop":
		return -1, true
	default:
		return 0, false
	}
}

func (t *telemetryImpl) RecordGroupMetrics(ctx context.Context, groupID uuid.UUID, networkID uuid.UUID, groupName string, networkName string, scalingMode string, totalServers int, totalPlayers int64, avgCPU float64, avgMemoryMB float64) {
	attrs := []attribute.KeyValue{
		attribute.String("group_id", groupID.String()),
		attribute.String("group_name", groupName),
		attribute.String("network_id", networkID.String()),
		attribute.String("network_name", networkName),
		attribute.String("scaling_mode", scalingMode),
	}

	t.groupServerCount.Record(ctx, int64(totalServers), metric.WithAttributes(attrs...))
	t.groupPlayerCount.Record(ctx, totalPlayers, metric.WithAttributes(attrs...))
	t.groupAvgCPU.Record(ctx, avgCPU, metric.WithAttributes(attrs...))
	t.groupAvgMemory.Record(ctx, avgMemoryMB, metric.WithAttributes(attrs...))
}

func (t *telemetryImpl) RecordNetworkMetrics(ctx context.Context, networkID uuid.UUID, networkName string, groupCount int, serverCount int, blueprintCount int) {
	attrs := []attribute.KeyValue{
		attribute.String("network_id", networkID.String()),
		attribute.String("network_name", networkName),
	}

	t.networkGroupCount.Record(ctx, int64(groupCount), metric.WithAttributes(attrs...))
	t.networkServerCount.Record(ctx, int64(serverCount), metric.WithAttributes(attrs...))
	t.networkBlueprintCount.Record(ctx, int64(blueprintCount), metric.WithAttributes(attrs...))
}

func (t *telemetryImpl) RecordReconcilerExecution(ctx context.Context, duration time.Duration, success bool, networksReconciled int, groupsReconciled int, serversReconciled int) {
	attrs := []attribute.KeyValue{
		attribute.Bool("success", success),
	}

	t.reconcilerDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))

	if success {
		t.reconcilerSuccessCount.Add(ctx, 1, metric.WithAttributes(attrs...))
	} else {
		t.reconcilerErrorCount.Add(ctx, 1, metric.WithAttributes(attrs...))
	}

	t.reconcilerNetworksCount.Add(ctx, int64(networksReconciled), metric.WithAttributes(attrs...))
	t.reconcilerGroupsCount.Add(ctx, int64(groupsReconciled), metric.WithAttributes(attrs...))
	t.reconcilerServersCount.Add(ctx, int64(serversReconciled), metric.WithAttributes(attrs...))
}

func (t *telemetryImpl) StartNetworkReconciliationSpan(ctx context.Context, networkID uuid.UUID, networkName string) (context.Context, trace.Span) {
	return t.provider.Tracer().Start(ctx, "network.reconcile",
		trace.WithAttributes(
			attribute.String("network_id", networkID.String()),
			attribute.String("network_name", networkName),
		),
	)
}

func (t *telemetryImpl) StartGroupReconciliationSpan(ctx context.Context, groupID uuid.UUID, groupName string, networkID uuid.UUID) (context.Context, trace.Span) {
	return t.provider.Tracer().Start(ctx, "group.reconcile",
		trace.WithAttributes(
			attribute.String("group_id", groupID.String()),
			attribute.String("group_name", groupName),
			attribute.String("network_id", networkID.String()),
		),
	)
}

func (t *telemetryImpl) StartPersistentServerReconciliationSpan(ctx context.Context, persistentServerID uuid.UUID, persistentServerName string, networkID uuid.UUID) (context.Context, trace.Span) {
	return t.provider.Tracer().Start(ctx, "persistent_server.reconcile",
		trace.WithAttributes(
			attribute.String("persistent_server_id", persistentServerID.String()),
			attribute.String("persistent_server_name", persistentServerName),
			attribute.String("network_id", networkID.String()),
		),
	)
}

func (t *telemetryImpl) StartReconcilerTickSpan(ctx context.Context) (context.Context, trace.Span) {
	return t.provider.Tracer().Start(ctx, "reconciler.tick")
}
