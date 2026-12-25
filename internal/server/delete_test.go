package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	deleterOldTime    = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	deleterRecentTime = time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	deleterFutureTime = time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
)

func TestDeleterPausesWhileDisconnectedAndDuringReconnectGrace(t *testing.T) {
	events := &deleteEventRecorder{}
	queries := &recordingDeleteQueries{events: events}
	metadataStore := &recordingDeleteMetadataStore{events: events}
	statusStore := &recordingDeleteStore{events: events}
	deleter := NewDeleter(
		queries,
		nil,
		metadataStore,
		WithGracePeriod(time.Hour),
		WithInactiveTimeout(time.Hour),
		WithCreationGracePeriod(time.Hour),
		WithServerStatusSnapshotCache(statusStore),
	)
	server := deleterServer(1, deleterOldTime, cache.ServerMetrics{
		UpdatedAt: time.Now().Add(-time.Hour - time.Minute),
	})

	deleter.OnNATSDisconnected()

	connected, ready, timeUntilReady := deleter.Status()
	assert.False(t, connected)
	assert.False(t, ready)
	assert.Zero(t, timeUntilReady)
	deleted, err := deleter.DeleteInactiveServers(t.Context(), []util.ServerWithMetrics{server})
	require.NoError(t, err)
	assert.Zero(t, deleted)
	assert.Empty(t, events.snapshot(), "disconnection must suppress all cache and database delete attempts")
	assert.Empty(t, queries.deletedIDsSnapshot())

	deleter.OnNATSConnected()

	connected, ready, timeUntilReady = deleter.Status()
	assert.True(t, connected)
	assert.False(t, ready)
	assert.Greater(t, timeUntilReady, 59*time.Minute)
	assert.LessOrEqual(t, timeUntilReady, time.Hour)
	deleted, err = deleter.DeleteInactiveServers(t.Context(), []util.ServerWithMetrics{server})
	require.NoError(t, err)
	assert.Zero(t, deleted)
	assert.Empty(t, events.snapshot(), "reconnect grace must suppress all cache and database delete attempts")
	assert.Empty(t, queries.deletedIDsSnapshot())

	deleter.mu.Lock()
	deleter.readyAt = deleterOldTime
	deleter.mu.Unlock()

	connected, ready, timeUntilReady = deleter.Status()
	assert.True(t, connected)
	assert.True(t, ready)
	assert.Zero(t, timeUntilReady)
	deleted, err = deleter.DeleteInactiveServers(t.Context(), []util.ServerWithMetrics{server})
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []pgtype.UUID{server.ID}, queries.deletedIDsSnapshot())
	assertCacheAttemptsBeforeDatabase(t, events.snapshot(), server.Server)
}

func TestDeleterInactivePolicyUsesCreationGraceAndLatestMetricsTimestamp(t *testing.T) {
	tests := []struct {
		name      string
		createdAt time.Time
		metrics   cache.ServerMetrics
		want      int
	}{
		{
			name:      "creation grace wins over stale metrics",
			createdAt: deleterFutureTime,
			metrics:   cache.ServerMetrics{UpdatedAt: deleterOldTime},
		},
		{
			name:      "latest metrics keep an old server active",
			createdAt: deleterRecentTime,
			metrics:   cache.ServerMetrics{UpdatedAt: deleterFutureTime},
		},
		{
			name:      "recently crossed inactivity threshold is eligible",
			createdAt: deleterRecentTime,
			metrics:   cache.ServerMetrics{UpdatedAt: time.Now().Add(-time.Hour - time.Minute)},
			want:      1,
		},
		{
			name:      "missing metrics do not fall back to creation time",
			createdAt: deleterOldTime,
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := &recordingDeleteQueries{}
			deleter := readyDeleter(
				queries,
				noopStopMetadataStore{},
				nil,
				WithInactiveTimeout(time.Hour),
				WithCreationGracePeriod(time.Hour),
			)
			server := deleterServer(byte(i+1), tt.createdAt, tt.metrics)

			deleted, err := deleter.DeleteInactiveServers(
				t.Context(),
				[]util.ServerWithMetrics{server},
			)

			require.NoError(t, err)
			assert.Equal(t, tt.want, deleted)
			if tt.want == 0 {
				assert.Empty(t, queries.deletedIDsSnapshot())
			} else {
				assert.Equal(t, []pgtype.UUID{server.ID}, queries.deletedIDsSnapshot())
			}
		})
	}
}

func TestDefaultMetricsRetentionOutlivesInactiveDeletionThreshold(t *testing.T) {
	if cache.DefaultMetricsRetention <= DefaultInactiveTimeout {
		t.Fatalf(
			"default metrics retention = %v, must outlive inactive deletion timeout %v",
			cache.DefaultMetricsRetention,
			DefaultInactiveTimeout,
		)
	}
}

func TestDeleterOnlyUsesMetricsInsideInactiveEvidenceWindow(t *testing.T) {
	snapshotAt := time.Date(2026, time.August, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		metricsAge time.Duration
		wantDelete bool
	}{
		{name: "just below inactivity threshold", metricsAge: time.Hour - time.Nanosecond},
		{name: "just inside evidence window", metricsAge: time.Hour + time.Nanosecond, wantDelete: true},
		{name: "at end of evidence window", metricsAge: time.Hour + cache.DefaultMetricsFreshness, wantDelete: true},
		{name: "just beyond evidence window", metricsAge: time.Hour + cache.DefaultMetricsFreshness + time.Nanosecond},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := &recordingDeleteQueries{}
			deleter := readyDeleter(
				queries,
				noopStopMetadataStore{},
				nil,
				WithInactiveTimeout(time.Hour),
				WithCreationGracePeriod(time.Minute),
			)
			server := deleterServer(byte(i+100), snapshotAt.Add(-2*time.Hour), cache.ServerMetrics{
				UpdatedAt: snapshotAt.Add(-tt.metricsAge),
			})
			server.SnapshotAt = snapshotAt

			deleted, err := deleter.DeleteInactiveServers(t.Context(), []util.ServerWithMetrics{server})

			require.NoError(t, err)
			assert.Equal(t, tt.wantDelete, deleted == 1)
		})
	}
}

func TestDeleterDeleteServerInvalidatesMetadataAndStatusCachesBeforeDatabase(t *testing.T) {
	ctx := t.Context()
	store := cache.NewMemoryStore(-1, 20)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	metadataStore := cache.NewMetadataStore(store, -1)
	server := deleterServer(1, deleterOldTime, cache.ServerMetrics{}).Server
	statusKey := dbscope.ServerStatusSnapshotCacheKey(server.McNetworkID, server.ID)

	require.NoError(t, metadataStore.SetServerMetadata(
		ctx,
		server.ID.String(),
		cache.ServerMetadata{ServerID: server.ID.String()},
	))
	require.NoError(t, store.Set(ctx, statusKey, "cached status", -1))

	events := &deleteEventRecorder{}
	queries := &recordingDeleteQueries{
		events: events,
		beforeDelete: func(t *testing.T, _ context.Context, _ pgtype.UUID) {
			assert.False(t, store.Exists(ctx, "server:"+server.ID.String()+":metadata"))
			assert.False(t, store.Exists(ctx, statusKey))
		},
		t: t,
	}
	deleter := NewDeleter(
		queries,
		nil,
		&recordingDeleteMetadataStore{inner: metadataStore, events: events},
		WithServerStatusSnapshotCache(&recordingDeleteStore{inner: store, events: events}),
	)

	err := deleter.DeleteServer(ctx, server)

	require.NoError(t, err)
	assertCacheAttemptsBeforeDatabase(t, events.snapshot(), server)
	assert.False(t, store.Exists(ctx, "server:"+server.ID.String()+":metadata"))
	assert.False(t, store.Exists(ctx, statusKey))
}

func TestDeleterCacheFailuresAreBestEffortAndDatabaseFailuresAreReturned(t *testing.T) {
	metadataErr := errors.New("metadata unavailable")
	statusErr := errors.New("status cache unavailable")
	databaseErr := errors.New("database unavailable")
	server := deleterServer(1, deleterOldTime, cache.ServerMetrics{}).Server

	t.Run("cache failures do not prevent a database delete", func(t *testing.T) {
		events := &deleteEventRecorder{}
		queries := &recordingDeleteQueries{events: events}
		deleter := NewDeleter(
			queries,
			nil,
			&recordingDeleteMetadataStore{events: events, deleteErr: metadataErr},
			WithServerStatusSnapshotCache(&recordingDeleteStore{events: events, deleteErr: statusErr}),
		)

		err := deleter.DeleteServer(t.Context(), server)

		require.NoError(t, err)
		assertCacheAttemptsBeforeDatabase(t, events.snapshot(), server)
	})

	t.Run("database failure is returned after both cache attempts", func(t *testing.T) {
		events := &deleteEventRecorder{}
		queries := &recordingDeleteQueries{
			events:     events,
			deleteErrs: map[string]error{server.ID.String(): databaseErr},
		}
		deleter := NewDeleter(
			queries,
			nil,
			&recordingDeleteMetadataStore{events: events, deleteErr: metadataErr},
			WithServerStatusSnapshotCache(&recordingDeleteStore{events: events, deleteErr: statusErr}),
		)

		err := deleter.DeleteServer(t.Context(), server)

		require.Error(t, err)
		require.ErrorIs(t, err, databaseErr)
		require.NotErrorIs(t, err, metadataErr)
		require.NotErrorIs(t, err, statusErr)
		require.EqualError(t, err, "failed to delete server "+server.ID.String()+": database unavailable")
		assertCacheAttemptsBeforeDatabase(t, events.snapshot(), server)
	})
}

func TestDeleterStopsAtFirstDatabaseFailureAndReturnsPriorSuccessCount(t *testing.T) {
	eligibleMetrics := cache.ServerMetrics{UpdatedAt: time.Now().Add(-time.Hour - time.Minute)}
	first := deleterServer(1, deleterOldTime, eligibleMetrics)
	second := deleterServer(2, deleterOldTime, eligibleMetrics)
	third := deleterServer(3, deleterOldTime, eligibleMetrics)
	secondErr := errors.New("second delete failed")
	thirdErr := errors.New("third delete failed")
	queries := &recordingDeleteQueries{
		deleteErrs: map[string]error{
			second.ID.String(): secondErr,
			third.ID.String():  thirdErr,
		},
	}
	deleter := readyDeleter(
		queries,
		noopStopMetadataStore{},
		nil,
		WithInactiveTimeout(time.Hour),
		WithCreationGracePeriod(time.Hour),
	)

	deleted, err := deleter.DeleteInactiveServers(
		t.Context(),
		[]util.ServerWithMetrics{first, second, third},
	)

	assert.Equal(t, 1, deleted)
	require.Error(t, err)
	require.ErrorIs(t, err, secondErr)
	require.NotErrorIs(t, err, thirdErr)
	require.EqualError(
		t,
		err,
		"delete inactive server "+second.ID.String()+
			": failed to delete server "+second.ID.String()+": second delete failed",
	)
	assert.Equal(t, []pgtype.UUID{first.ID, second.ID}, queries.deletedIDsSnapshot())
}

func assertCacheAttemptsBeforeDatabase(t *testing.T, events []string, server *db.Server) {
	t.Helper()

	require.Len(t, events, 3)
	assert.ElementsMatch(t, []string{
		"metadata:" + server.ID.String(),
		"status:" + dbscope.ServerStatusSnapshotCacheKey(server.McNetworkID, server.ID),
	}, events[:2])
	assert.Equal(t, "database:"+server.ID.String(), events[2])
}

func readyDeleter(
	queries serverDeleteQueries,
	metadataStore cache.MetadataStore,
	statusStore cache.Store,
	opts ...DeleterOption,
) *Deleter {
	opts = append(opts, WithServerStatusSnapshotCache(statusStore))
	deleter := NewDeleter(queries, nil, metadataStore, opts...)
	deleter.readyAt = deleterOldTime
	return deleter
}

func deleterServer(id byte, createdAt time.Time, metrics cache.ServerMetrics) util.ServerWithMetrics {
	return util.ServerWithMetrics{
		Server: &db.Server{
			ID:          pgtype.UUID{Bytes: [16]byte{15: id}, Valid: true},
			McNetworkID: pgtype.UUID{Bytes: [16]byte{15: 99}, Valid: true},
			CreatedAt:   pgtype.Timestamptz{Time: createdAt, Valid: true},
		},
		Metrics: metrics,
	}
}

type recordingDeleteQueries struct {
	mu           sync.Mutex
	t            *testing.T
	events       *deleteEventRecorder
	deletedIDs   []pgtype.UUID
	deleteErrs   map[string]error
	beforeDelete func(*testing.T, context.Context, pgtype.UUID)
}

func (q *recordingDeleteQueries) DeleteServer(ctx context.Context, id pgtype.UUID) error {
	q.mu.Lock()
	q.deletedIDs = append(q.deletedIDs, id)
	q.events.add("database:" + id.String())
	beforeDelete := q.beforeDelete
	configuredErr := q.deleteErrs[id.String()]
	test := q.t
	q.mu.Unlock()

	if beforeDelete != nil {
		beforeDelete(test, ctx, id)
	}
	return configuredErr
}

func (q *recordingDeleteQueries) deletedIDsSnapshot() []pgtype.UUID {
	q.mu.Lock()
	defer q.mu.Unlock()

	return append([]pgtype.UUID(nil), q.deletedIDs...)
}

type recordingDeleteMetadataStore struct {
	noopStopMetadataStore
	inner     cache.MetadataStore
	events    *deleteEventRecorder
	deleteErr error
}

func (s *recordingDeleteMetadataStore) DeleteServerMetadata(ctx context.Context, serverID string) error {
	s.events.add("metadata:" + serverID)
	if s.inner != nil {
		if err := s.inner.DeleteServerMetadata(ctx, serverID); err != nil {
			return err
		}
	}
	return s.deleteErr
}

type recordingDeleteStore struct {
	inner     cache.Store
	events    *deleteEventRecorder
	deleteErr error
}

func (s *recordingDeleteStore) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	if s.inner == nil {
		return nil
	}
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *recordingDeleteStore) Get(ctx context.Context, key string, dest interface{}) error {
	if s.inner == nil {
		return cache.ErrKeyNotFound
	}
	return s.inner.Get(ctx, key, dest)
}

func (s *recordingDeleteStore) Delete(ctx context.Context, key string) error {
	s.events.add("status:" + key)
	if s.inner != nil {
		if err := s.inner.Delete(ctx, key); err != nil {
			return err
		}
	}
	return s.deleteErr
}

func (s *recordingDeleteStore) Exists(ctx context.Context, key string) bool {
	return s.inner != nil && s.inner.Exists(ctx, key)
}

func (s *recordingDeleteStore) Close() error {
	if s.inner == nil {
		return nil
	}
	return s.inner.Close()
}

type deleteEventRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *deleteEventRecorder) add(event string) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *deleteEventRecorder) snapshot() []string {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}
