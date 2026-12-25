package reconciliation

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/allocation"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap/zapcore"
)

func TestReconcileNetworkDispatchesPlannedAndQueuedServers(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	queued := f.groupServer(20, util.ServerStateQueued)
	// The queued server uses another host so it does not consume the two new-start slots.
	queued.ServerhostID = testPGUUID(76)
	secondHost := f.hosts[0]
	secondHost.ID = queued.ServerhostID
	f.hosts = append(f.hosts, secondHost)
	f.groups[0].ScalingConfig = []byte(`{"scaling_mode":"SERVERS","min_servers":2,"max_servers":4,"scale_down":{}}`)
	inactive := validStartRequestGroup(testPGUUID(80), f.network.ID, "inactive")
	inactive.Active = false
	f.groups = append(f.groups, inactive)
	stopOne := f.groupServer(21, util.ServerStateAvailable)
	stopOne.ServerGroupID = inactive.ID
	stopTwo := f.groupServer(22, util.ServerStateAvailable)
	stopTwo.ServerGroupID = inactive.ID
	f.servers = []util.ServerWithMetrics{{Server: queued}, {Server: stopOne}, {Server: stopTwo}}
	f.manualStarts = []db.ManualServerStart{{ID: testPGUUID(90), ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(time.Second)}}
	f.communicator.beforeDispatch = func() {
		assert.Equal(t, [][]pgtype.UUID{{testPGUUID(90)}}, f.resolver.deleted, "manual requests resolve before dispatch")
		assert.Zero(t, f.telemetry.networkMetrics, "network metrics follow dispatch")
	}

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	require.Len(t, f.registration.params, 2, "one autoscaler and one manual start")
	assert.Equal(t, []string{stopOne.ID.String(), stopTwo.ID.String()}, f.communicator.stops)
	require.Len(t, f.communicator.requests, 3)
	assert.Equal(t, queued.ID.String(), f.communicator.requests[0].Request.GetServerId())
	for i, params := range f.registration.params {
		request := f.communicator.requests[i+1]
		assert.Equal(t, testPGUUID(byte(61+i)).String(), request.Request.GetServerId())
		assert.Equal(t, params.ServerhostID, request.Host.ID)
		assert.Equal(t, f.groups[0].Name, request.Request.GetServerGroup().GetBaseConfig().GetName())
		assert.Equal(t, f.network.ID, params.McNetworkID)
		assert.Equal(t, f.groups[0].ID, params.ServerGroupID)
		assert.Equal(t, util.ServerStateQueued, params.State)
		assert.Same(t, f.telemetry.event, wideevent.FromContext(f.registration.contexts[i]))
	}
	assert.Equal(t, f.network.ID.String(), f.communicator.networkID)
	assert.Equal(t, 1, f.communicator.dispatches)
	assert.Equal(t, 1, f.telemetry.networkMetrics)
	assert.Equal(t, []int{2, 3, 0}, f.telemetry.networkCounts)
	assert.Equal(t, int64(2), eventIntegerField(t, f.telemetry.event, "servers_to_start"))
	assert.Equal(t, int64(2), eventIntegerField(t, f.telemetry.event, "servers_to_stop"))
	assert.Equal(t, int64(2), eventIntegerField(t, f.telemetry.event, "registered_servers_count"))
	assert.Equal(t, int64(3), eventIntegerField(t, f.telemetry.event, "start_requests_count"))
	assert.Equal(t, false, wideEventMap(t, f.telemetry.event)["is_noop"])
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkStopsAfterPartialDeletionFailure(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	backendErr := errors.New("delete failed")
	f.deletion.failOnCall, f.deletion.err = 2, backendErr
	for _, id := range []byte{20, 21} {
		f.servers = append(f.servers, util.ServerWithMetrics{
			Server:     f.groupServer(id, util.ServerStateAvailable),
			SnapshotAt: time.Now(),
			Metrics:    cache.ServerMetrics{UpdatedAt: time.Now().Add(-server.DefaultInactiveTimeout - time.Second)},
		})
	}
	require.ErrorIs(t, f.executor.reconcileNetwork(t.Context(), f.info()), backendErr)
	assert.Len(t, f.deletion.ids, 2)
	assert.Empty(t, f.registration.params)
	assert.Zero(t, f.telemetry.groupMetrics)
	assert.Zero(t, f.communicator.dispatches)
	assert.Zero(t, f.telemetry.networkMetrics)
	assert.Equal(t, int64(1), eventIntegerField(t, f.telemetry.event, "deleted_inactive_servers"))
	f.assertOutcome(t, "error", "delete_inactive_servers_failed")
}

func TestReconcileNetworkPreservesServerStartFailures(t *testing.T) {
	registerErr := errors.New("register failed")
	resolveErr := errors.New("resolve failed")
	for _, tc := range []struct {
		name                    string
		registerErr, resolveErr error
		errorType               string
	}{
		{"registration", registerErr, nil, "register_servers_failed"},
		{"registration and resolution", registerErr, resolveErr, "register_servers_and_resolve_manual_starts_failed"},
		{"resolution", nil, resolveErr, "resolve_manual_starts_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNetworkReconcileFixture(t)
			// The group is at its maximum once its one planned server starts, so the manual start
			// fails for capacity, and resolving that failure runs whether registration works or not.
			f.groups[0].ScalingConfig = []byte(`{"scaling_mode":"SERVERS","min_servers":1,"max_servers":1,"scale_down":{}}`)
			f.manualStarts = []db.ManualServerStart{{ID: testPGUUID(90), ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(time.Second)}}
			if tc.registerErr != nil {
				f.registration.failOnCall, f.registration.err = 1, tc.registerErr
			}
			f.resolver.failErr = tc.resolveErr
			err := f.executor.reconcileNetwork(t.Context(), f.info())
			wantErr := tc.registerErr
			if tc.resolveErr != nil {
				wantErr = tc.resolveErr
			}
			require.ErrorIs(t, err, wantErr)
			if tc.registerErr != nil && tc.resolveErr != nil {
				require.NotErrorIs(t, err, tc.registerErr)
			}
			require.Len(t, f.registration.params, 1)
			require.Len(t, f.resolver.failed, 1)
			assert.Equal(t, []pgtype.UUID{testPGUUID(90)}, f.resolver.failed[0].Column1)
			assert.Equal(t, "no capacity: group is at maximum servers", f.resolver.failed[0].FailureReason.String)
			assert.Empty(t, f.resolver.deleted)
			assert.Zero(t, f.communicator.dispatches)
			assert.Zero(t, f.telemetry.networkMetrics)
			f.assertOutcome(t, "error", tc.errorType)
			assert.Equal(t, err.Error(), f.telemetry.event.ErrorMessage)
		})
	}
}

func TestReconcileNetworkKeepsARecentManualStartPendingWithoutActiveHost(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.hosts = nil
	f.manualStarts = []db.ManualServerStart{{ID: testPGUUID(90), ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(time.Minute)}}
	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))
	assert.Empty(t, f.resolver.deleted)
	assert.Empty(t, f.resolver.failed, "a start queued a minute ago waits for a host")
	assert.Empty(t, f.registration.params)
	assert.Empty(t, f.communicator.requests)
	assert.Equal(t, 1, f.communicator.dispatches)
	assert.Equal(t, 1, f.telemetry.networkMetrics)
	assert.Equal(t, int64(1), eventIntegerField(t, f.telemetry.event, "servers_to_start"))
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkFailsAManualStartThatWaitedTooLongWithoutActiveHost(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.hosts = nil
	f.manualStarts = []db.ManualServerStart{{ID: testPGUUID(90), ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(5*time.Minute + 30*time.Second)}}
	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))
	assert.Empty(t, f.resolver.deleted)
	require.Len(t, f.resolver.failed, 1)
	assert.Equal(t, []pgtype.UUID{testPGUUID(90)}, f.resolver.failed[0].Column1)
	assert.Equal(t, "gave up after 5 minutes: no allowed server host was active", f.resolver.failed[0].FailureReason.String)
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkFailsAnOverdueManualStartEvenWhenAHostHasRoom(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.manualStarts = []db.ManualServerStart{{ID: testPGUUID(90), ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(time.Hour)}}

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	// A request this old was not handled while it could still be useful, so it starts nothing.
	assert.Empty(t, f.registration.params)
	assert.Empty(t, f.resolver.deleted)
	require.Len(t, f.resolver.failed, 1)
	assert.Equal(t, []pgtype.UUID{testPGUUID(90)}, f.resolver.failed[0].Column1)
	assert.Equal(t, "gave up after 6 minutes: the reconciler did not handle it", f.resolver.failed[0].FailureReason.String)
}

func TestDecideManualStartOutcomesNamesTheRequestsOwnHostsWhenNoneIsActive(t *testing.T) {
	now := time.Now()
	offline := testPGUUID(95)
	onlineElsewhere := testPGUUID(96)
	pinnedToOfflineHost := allocation.ServerStartCandidate{
		ManualStartID:   offline,
		HostPreferences: []allocation.HostPreference{{HostID: "offline-host", Priority: 100}},
	}
	mayUseTheActiveHost := allocation.ServerStartCandidate{
		ManualStartID:   onlineElsewhere,
		HostPreferences: []allocation.HostPreference{{HostID: "active-host", Priority: 100}},
	}
	tick := manualStartTick{
		accepted:      []allocation.ServerStartCandidate{pinnedToOfflineHost, mayUseTheActiveHost},
		activeHostIDs: map[string]bool{"active-host": true},
		queuedAt:      map[pgtype.UUID]time.Time{offline: now.Add(-time.Hour), onlineElsewhere: now.Add(-time.Hour)},
		now:           now,
	}

	outcomes := decideManualStartOutcomes(tick)

	assert.ElementsMatch(t, []ManualStartFailure{
		{ID: offline, Reason: "gave up after 5 minutes: no allowed server host was active"},
		{ID: onlineElsewhere, Reason: "gave up after 5 minutes: no server host had room"},
	}, outcomes.failures)
}

func queuedAgo(age time.Duration) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-age), Valid: true}
}

func TestReconcileNetworkDoesNotStartFailedManualStarts(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.manualStarts = []db.ManualServerStart{{
		ID:            testPGUUID(90),
		ServerGroupID: f.groups[0].ID,
		Status:        models.ManualServerStartStatusFailed,
	}}

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	assert.Empty(t, f.registration.params)
	assert.Empty(t, f.resolver.deleted)
	assert.Empty(t, f.resolver.failed)
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkFailsManualStartsThatAllocationCannotPlace(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	// Each manual start fits the host alone, but not both together.
	f.hosts[0].MaximumMemory = 1536
	manualStartIDs := []pgtype.UUID{testPGUUID(90), testPGUUID(91)}
	for _, id := range manualStartIDs {
		manualStart := db.ManualServerStart{ID: id, ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(5*time.Minute + 30*time.Second)}
		f.manualStarts = append(f.manualStarts, manualStart)
	}

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	require.Len(t, f.registration.params, 1)
	require.Len(t, f.resolver.deleted, 1)
	require.Len(t, f.resolver.deleted[0], 1)
	require.Len(t, f.resolver.failed, 1)
	require.Len(t, f.resolver.failed[0].Column1, 1)
	assert.ElementsMatch(t, manualStartIDs, []pgtype.UUID{f.resolver.deleted[0][0], f.resolver.failed[0].Column1[0]})
	assert.Equal(t, "gave up after 5 minutes: no server host had room", f.resolver.failed[0].FailureReason.String)
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkReportsScopeFailure(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.network.ID.Valid = false
	err := f.executor.reconcileNetwork(t.Context(), f.info())
	require.EqualError(t, err, "network scope: invalid network ID")
	assert.Zero(t, f.communicator.dispatches)
	assert.Zero(t, f.telemetry.networkMetrics)
	f.assertOutcome(t, "error", "communicate_changes_failed")
	assert.Equal(t, err.Error(), f.telemetry.event.ErrorMessage)
}

func TestReconcileNetworkNoopStillDispatchesAndRecordsMetrics(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))
	assert.Empty(t, f.registration.params)
	assert.Empty(t, f.communicator.requests)
	assert.Empty(t, f.communicator.stops)
	assert.Equal(t, 1, f.communicator.dispatches)
	assert.Equal(t, 1, f.telemetry.networkMetrics)
	assert.Equal(t, true, wideEventMap(t, f.telemetry.event)["is_noop"])
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkFailsManualStartsWhoseRegistrationDidNotHappen(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	f.registration.failOnCall = 2
	f.registration.err = errors.New("database unavailable")
	manualStartIDs := []pgtype.UUID{testPGUUID(90), testPGUUID(91)}
	for _, id := range manualStartIDs {
		manualStart := db.ManualServerStart{ID: id, ServerGroupID: f.groups[0].ID, CreatedAt: queuedAgo(5*time.Minute + 30*time.Second)}
		f.manualStarts = append(f.manualStarts, manualStart)
	}

	require.Error(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	// The first server was registered, so its request is fulfilled. The second request got no
	// server and fails.
	require.Len(t, f.resolver.deleted, 1)
	require.Len(t, f.resolver.deleted[0], 1)
	require.Len(t, f.resolver.failed, 1)
	require.Len(t, f.resolver.failed[0].Column1, 1)
	assert.ElementsMatch(t, manualStartIDs, []pgtype.UUID{f.resolver.deleted[0][0], f.resolver.failed[0].Column1[0]})
	assert.Equal(t, "gave up after 5 minutes: server registration failed", f.resolver.failed[0].FailureReason.String)
}

func TestFinalizeManualStartsDeletesFulfilledStartsBeforeStoringFailures(t *testing.T) {
	failedID := testPGUUID(10)
	fulfilledID := testPGUUID(11)
	resolver := &recordingManualStartResolver{}
	executor := &Executor{database: DatabaseDependencies{ManualStartResolver: resolver}}
	failures := []ManualStartFailure{{ID: failedID, Reason: "no capacity"}}

	errType, err := executor.finalizeManualStarts(context.Background(), failures, []pgtype.UUID{fulfilledID}, nil)

	require.NoError(t, err)
	assert.Empty(t, errType)
	assert.Equal(t, []string{"delete", "fail"}, resolver.calls)
	require.Len(t, resolver.failed, 1)
	assert.Equal(t, []pgtype.UUID{failedID}, resolver.failed[0].Column1)
	assert.Equal(t, [][]pgtype.UUID{{fulfilledID}}, resolver.deleted)
}

type recordingManualStartResolver struct {
	calls   []string
	failed  []db.FailManualServerStartsByIDsParams
	deleted [][]pgtype.UUID
	failErr error
}

func (r *recordingManualStartResolver) FailManualServerStartsByIDs(
	_ context.Context,
	params db.FailManualServerStartsByIDsParams,
) error {
	r.calls = append(r.calls, "fail")
	r.failed = append(r.failed, params)
	return r.failErr
}

func (r *recordingManualStartResolver) DeleteManualServerStartsByIDs(
	_ context.Context,
	ids []pgtype.UUID,
) error {
	r.calls = append(r.calls, "delete")
	r.deleted = append(r.deleted, ids)
	return nil
}

type networkReconcileFixture struct {
	executor     *Executor
	network      db.McNetwork
	groups       []db.ServerGroup
	hosts        []db.Serverhost
	servers      []util.ServerWithMetrics
	manualStarts []db.ManualServerStart
	restarts     []db.RollingRestart
	registration *recordingServerRegistration
	resolver     *recordingManualStartResolver
	deletion     *recordingNetworkDeletion
	communicator *recordingNetworkCommunicator
	telemetry    *recordingNetworkTelemetry
	spans        *tracetest.SpanRecorder
}

func newNetworkReconcileFixture(t *testing.T) *networkReconcileFixture {
	t.Helper()
	f := &networkReconcileFixture{
		network:      db.McNetwork{ID: testPGUUID(70), Name: "network"},
		registration: &recordingServerRegistration{},
		resolver:     &recordingManualStartResolver{},
		communicator: &recordingNetworkCommunicator{},
		spans:        tracetest.NewSpanRecorder(),
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(f.spans))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	f.telemetry = &recordingNetworkTelemetry{tracer: provider.Tracer("reconcile-network-test")}
	f.deletion = &recordingNetworkDeletion{telemetry: f.telemetry}
	group := validStartRequestGroup(testPGUUID(71), f.network.ID, "lobby")
	group.ScalingConfig = []byte(`{"scaling_mode":"SERVERS","min_servers":0,"max_servers":4,"scale_down":{}}`)
	group.DeploymentConfig = []byte(`{"strategy":"blacklist","hosts":[]}`)
	group.MinMemory, group.MaxMemory, group.MaxPlayers = 512, 1024, 20
	f.groups = []db.ServerGroup{group}
	f.hosts = []db.Serverhost{{ID: testPGUUID(75), HostName: "edge", MaximumMemory: 16384,
		LastKeepAlive: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}}
	store := cache.NewMemoryStore(time.Hour, 100)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	deleter := server.NewDeleter(f.deletion, nil, cache.NewMetadataStore(store, time.Hour), server.WithGracePeriod(-time.Second))
	deleter.OnNATSConnected()
	f.executor = &Executor{
		database:  DatabaseDependencies{ServerRegistration: f.registration, ManualStartResolver: f.resolver},
		telemetry: f.telemetry, serverDeleter: deleter, serverHostCommunicator: f.communicator,
	}
	return f
}

func (f *networkReconcileFixture) info() *util.NetworkInfo {
	return util.NewNetworkInfo(f.network, f.servers, f.groups, f.hosts, nil, nil, f.manualStarts, nil, nil, f.restarts)
}

func (f *networkReconcileFixture) groupServer(id byte, state string) *db.Server {
	return &db.Server{ID: testPGUUID(id), McNetworkID: f.network.ID, ServerGroupID: f.groups[0].ID,
		ServerhostID: f.hosts[0].ID, NumericalID: int32(id), State: state, MinMemory: 512, MaxMemory: 1024, MaxPlayers: 20,
		UpdatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}
}

func (f *networkReconcileFixture) assertOutcome(t *testing.T, outcome, errorType string) {
	t.Helper()
	event := f.telemetry.event
	require.NotNil(t, event)
	assert.Equal(t, "reconciler_network", event.EventType)
	assert.Equal(t, reconcileNetworkOperation, event.Operation)
	assert.Equal(t, f.network.ID.String(), event.NetworkID)
	assert.Equal(t, f.network.Name, wideEventMap(t, event)["network_name"])
	assert.Equal(t, outcome, event.Outcome)
	assert.Equal(t, errorType, event.ErrorType)
	assert.Equal(t, outcome, f.telemetry.outcomeAtSpanEnd, "event finalized before span ends")
	ended := f.spans.Ended()
	require.Len(t, ended, 1)
	assert.Equal(t, "network.reconcile", ended[0].Name())
	assert.Equal(t, codes.Unset, ended[0].Status().Code)
	assert.Equal(t, uuid.UUID(f.network.ID.Bytes).String(), spanAttributeValue(ended[0], "network_id"))
	assert.Equal(t, f.network.Name, spanAttributeValue(ended[0], "network_name"))
}

type recordingNetworkDeletion struct {
	telemetry  *recordingNetworkTelemetry
	ids        []pgtype.UUID
	failOnCall int
	err        error
}

func (d *recordingNetworkDeletion) DeleteServer(ctx context.Context, id pgtype.UUID) error {
	d.telemetry.event = wideevent.FromContext(ctx)
	d.ids = append(d.ids, id)
	if len(d.ids) == d.failOnCall {
		return d.err
	}
	return nil
}

type recordingNetworkCommunicator struct {
	dispatches     int
	networkID      string
	stops          []string
	requests       []server.StartRequestAndHost
	beforeDispatch func()
}

func (c *recordingNetworkCommunicator) CommunicateChanges(_ context.Context, scope networkscope.NetworkScope, stops []string, requests []server.StartRequestAndHost) {
	if c.beforeDispatch != nil {
		c.beforeDispatch()
	}
	c.dispatches++
	c.networkID, c.stops, c.requests = scope.NetworkID(), stops, requests
}

type recordingNetworkTelemetry struct {
	telemetry.Telemetry
	tracer                       trace.Tracer
	event                        *wideevent.WideEvent
	groupMetrics, networkMetrics int
	networkCounts                []int
	outcomeAtSpanEnd             string
}

func (t *recordingNetworkTelemetry) StartNetworkReconciliationSpan(ctx context.Context, networkID uuid.UUID, networkName string) (context.Context, trace.Span) {
	ctx, span := t.tracer.Start(ctx, "network.reconcile", trace.WithAttributes(
		attribute.String("network_id", networkID.String()), attribute.String("network_name", networkName)))
	return ctx, recordingEndSpan{Span: span, telemetry: t}
}
func (t *recordingNetworkTelemetry) RecordGroupMetrics(ctx context.Context, _ uuid.UUID, _ uuid.UUID, _ string, _ string, _ string, _ int, _ int64, _ float64, _ float64) {
	t.groupMetrics++
	t.event = wideevent.FromContext(ctx)
}
func (t *recordingNetworkTelemetry) RecordNetworkMetrics(ctx context.Context, _ uuid.UUID, _ string, groups, servers, blueprints int) {
	t.networkMetrics++
	t.networkCounts = []int{groups, servers, blueprints}
	t.event = wideevent.FromContext(ctx)
}

type recordingEndSpan struct {
	trace.Span
	telemetry *recordingNetworkTelemetry
}

func (s recordingEndSpan) End(options ...trace.SpanEndOption) {
	if s.telemetry.event != nil {
		s.telemetry.outcomeAtSpanEnd = s.telemetry.event.Outcome
	}
	s.Span.End(options...)
}

func networkReconcileInfoOnly() *util.NetworkInfo {
	return util.NewNetworkInfo(db.McNetwork{ID: testPGUUID(1), Name: "network"}, nil, nil, nil, nil, nil, nil, nil, nil, nil)
}

func testPGUUID(lastByte byte) pgtype.UUID {
	var bytes [16]byte
	bytes[15] = lastByte
	return pgtype.UUID{Bytes: bytes, Valid: true}
}

func spanAttributeValue(span sdktrace.ReadOnlySpan, key string) string {
	for _, item := range span.Attributes() {
		if string(item.Key) == key {
			return item.Value.AsString()
		}
	}
	return ""
}

func eventIntegerField(t *testing.T, event *wideevent.WideEvent, key string) int64 {
	t.Helper()
	encoder := zapcore.NewMapObjectEncoder()
	for _, field := range event.ToFields() {
		field.AddTo(encoder)
	}
	value, ok := encoder.Fields[key]
	require.True(t, ok)
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	default:
		t.Fatalf("field %q has unexpected type %T", key, value)
		return 0
	}
}

func TestDecideManualStartOutcomesMatchesRequestsByTheirAllocation(t *testing.T) {
	now := time.Now()
	registered := testPGUUID(91)
	cutOff := testPGUUID(92)
	notPlaced := testPGUUID(93)
	recent := testPGUUID(94)
	manualStart := func(id pgtype.UUID) allocation.ServerStartCandidate {
		preferences := []allocation.HostPreference{{HostID: "active-host", Priority: 100}}
		return allocation.ServerStartCandidate{ManualStartID: id, HostPreferences: preferences}
	}
	allocated := func(id pgtype.UUID) allocation.ServerAllocation {
		candidate := manualStart(id)
		return allocation.ServerAllocation{Candidate: &candidate}
	}
	tick := manualStartTick{
		// The accepted order differs from the allocation order, as it does when an autoscaler
		// server is placed first.
		accepted:        []allocation.ServerStartCandidate{manualStart(cutOff), manualStart(notPlaced), manualStart(registered), manualStart(recent)},
		allocations:     []allocation.ServerAllocation{{Candidate: &allocation.ServerStartCandidate{}}, allocated(registered), allocated(cutOff)},
		registeredCount: 2,
		activeHostIDs:   map[string]bool{"active-host": true},
		queuedAt: map[pgtype.UUID]time.Time{
			registered: now.Add(-time.Hour),
			cutOff:     now.Add(-time.Hour),
			notPlaced:  now.Add(-time.Hour),
			recent:     now.Add(-time.Minute),
		},
		now: now,
	}

	outcomes := decideManualStartOutcomes(tick)

	assert.Equal(t, []pgtype.UUID{registered}, outcomes.fulfilledIDs)
	assert.ElementsMatch(t, []ManualStartFailure{
		{ID: cutOff, Reason: "gave up after 5 minutes: server registration failed"},
		{ID: notPlaced, Reason: "gave up after 5 minutes: no server host had room"},
	}, outcomes.failures, "the recent request waits")
}
