package server

import (
	"context"
	"fmt"
	"sync"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/logger"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const (
	// DefaultGracePeriod is the delay after connection before deletion resumes.
	DefaultGracePeriod = 1 * time.Minute
	// DefaultInactiveTimeout is the inactivity required before deletion.
	DefaultInactiveTimeout = 1 * time.Hour
	// DefaultCreationGracePeriod is the minimum server age before deletion.
	DefaultCreationGracePeriod = 1 * time.Minute
)

// Deleter removes servers that stayed inactive or stuck past their limits.
type Deleter struct {
	queries       serverDeleteQueries
	metrics       cache.MetricsStore
	metadataStore cache.MetadataStore
	statusCache   cache.Store
	publisher     *events.EventPublisher

	mu                  sync.RWMutex
	readyAt             time.Time
	gracePeriod         time.Duration
	inactiveTimeout     time.Duration
	creationGracePeriod time.Duration
}

type serverDeleteQueries interface {
	DeleteServer(ctx context.Context, id pgtype.UUID) error
}

// DeleterOption configures a Deleter.
type DeleterOption func(*Deleter)

// WithGracePeriod sets the delay after a NATS connection before deletion resumes.
func WithGracePeriod(d time.Duration) DeleterOption {
	return func(s *Deleter) {
		s.gracePeriod = d
	}
}

// WithInactiveTimeout sets how long a server may remain inactive before deletion.
func WithInactiveTimeout(d time.Duration) DeleterOption {
	return func(s *Deleter) {
		s.inactiveTimeout = d
	}
}

// WithCreationGracePeriod sets the minimum server age before inactivity checks apply.
func WithCreationGracePeriod(d time.Duration) DeleterOption {
	return func(s *Deleter) {
		s.creationGracePeriod = d
	}
}

// WithServerStatusSnapshotCache configures the cache invalidated when a server is deleted.
func WithServerStatusSnapshotCache(store cache.Store) DeleterOption {
	return func(s *Deleter) {
		s.statusCache = store
	}
}

// WithEventPublisher configures the publisher that announces deleted stuck servers.
func WithEventPublisher(publisher *events.EventPublisher) DeleterOption {
	return func(s *Deleter) {
		s.publisher = publisher
	}
}

// NewDeleter creates a deleter with safe inactivity and startup defaults.
func NewDeleter(queries serverDeleteQueries, metrics cache.MetricsStore, metadataStore cache.MetadataStore, opts ...DeleterOption) *Deleter {
	d := &Deleter{
		queries:             queries,
		metrics:             metrics,
		metadataStore:       metadataStore,
		gracePeriod:         DefaultGracePeriod,
		inactiveTimeout:     DefaultInactiveTimeout,
		creationGracePeriod: DefaultCreationGracePeriod,
		readyAt:             time.Now().Add(DefaultGracePeriod),
	}

	for _, opt := range opts {
		opt(d)
	}

	return d
}

// OnNATSConnected should be called when NATS connection is established or re-established.
// It starts the grace period timer, during which no servers will be deleted.
func (d *Deleter) OnNATSConnected() {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.readyAt = time.Now().Add(d.gracePeriod)
	logger.Info("NATS connected, server deletion will resume after grace period",
		zap.Time("ready_at", d.readyAt),
		zap.Duration("grace_period", d.gracePeriod))
}

// OnNATSDisconnected should be called when NATS connection is lost.
// It immediately pauses all server deletions until reconnection.
func (d *Deleter) OnNATSDisconnected() {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.readyAt = time.Time{}
	logger.Warn("NATS disconnected, server deletion paused")
}

// IsReady returns true if NATS is connected and the grace period has elapsed.
func (d *Deleter) IsReady() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()

	return !d.readyAt.IsZero() && time.Now().After(d.readyAt)
}

// Status returns the current state of the deleter for monitoring/debugging.
func (d *Deleter) Status() (connected bool, ready bool, timeUntilReady time.Duration) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if d.readyAt.IsZero() {
		return false, false, 0
	}

	now := time.Now()
	if now.After(d.readyAt) {
		return true, true, 0
	}

	return true, false, d.readyAt.Sub(now)
}

// DeleteServer deletes a single server from the database.
func (d *Deleter) DeleteServer(ctx context.Context, server *db.Server) error {
	_ = d.metadataStore.DeleteServerMetadata(ctx, server.ID.String())
	dbscope.InvalidateServerStatusSnapshot(ctx, d.statusCache, server.McNetworkID, server.ID)

	if err := d.queries.DeleteServer(ctx, server.ID); err != nil {
		return fmt.Errorf("failed to delete server %s: %w", server.ID.String(), err)
	}
	return nil
}

// DeleteInactiveServers checks all provided servers and deletes those that have been
// inactive longer than the configured timeout.
//
// Deletions only occur when:
//   - NATS is connected
//   - The grace period has elapsed since the last NATS connection/reconnection
//   - The server was created more than creationGracePeriod ago
//   - A metrics observation recently crossed the inactivity threshold
//
// This ensures servers aren't incorrectly deleted due to communication layer issues
// or before they have a chance to report metrics.
func (d *Deleter) DeleteInactiveServers(ctx context.Context, servers []util.ServerWithMetrics) (int, error) {
	if !d.IsReady() {
		connected, _, timeUntilReady := d.Status()
		if !connected {
			logger.Debug("Skipping server deletion check: NATS disconnected")
		} else {
			logger.Debug("Skipping server deletion check: in grace period",
				zap.Duration("time_until_ready", timeUntilReady))
		}
		return 0, nil
	}

	deletedCount := 0
	for _, server := range servers {
		deleted, err := d.checkAndDeleteServer(ctx, server)
		if err != nil {
			return deletedCount, err
		}
		if deleted {
			deletedCount++
		}
	}

	return deletedCount, nil
}

func (d *Deleter) checkAndDeleteServer(ctx context.Context, server util.ServerWithMetrics) (deleted bool, err error) {
	snapshotAt := server.SnapshotAt
	if snapshotAt.IsZero() {
		snapshotAt = time.Now()
	}
	if !d.eligibleForInactiveDeletion(server, snapshotAt) {
		return false, nil
	}

	if err := d.DeleteServer(ctx, server.Server); err != nil {
		return false, fmt.Errorf("delete inactive server %s: %w", server.ID.String(), err)
	}

	return true, nil
}

func (d *Deleter) eligibleForInactiveDeletion(server util.ServerWithMetrics, now time.Time) bool {
	if server.CreatedAt.Valid && now.Sub(server.CreatedAt.Time) < d.creationGracePeriod {
		return false
	}

	// A missing or old observation is not evidence that a server is inactive.
	// Deletion is only safe during the short window immediately after an
	// observation crosses the inactivity threshold.
	if server.Metrics.UpdatedAt.IsZero() {
		return false
	}

	metricsAge := now.Sub(server.Metrics.UpdatedAt)
	return metricsAge > d.inactiveTimeout &&
		metricsAge <= d.inactiveTimeout+cache.DefaultMetricsFreshness
}

// DeleteStuckServers deletes the given servers, which stayed too long in a
// transitional state, as their serverhost's cleanup-complete event would
// have, and returns how many it deleted. It skips a server that changed since
// it was read. A process that still runs stops soon after: its start wrapper
// stops it when the controller rejects its next status report, and its
// serverhost stops every server the controller no longer lists.
//
// Like DeleteInactiveServers, it deletes nothing while NATS is down and for
// the grace period after it reconnects: a server that finished starting
// during an outage becomes AVAILABLE only with the start wrapper's next
// status report, sent every 5 seconds.
func (d *Deleter) DeleteStuckServers(ctx context.Context, scope networkscope.NetworkScope, servers []util.ServerWithMetrics) (int, error) {
	if !d.IsReady() {
		return 0, nil
	}

	deletedCount := 0
	for _, server := range servers {
		deleted, err := d.deleteStuckServer(ctx, scope, server.Server)
		if err != nil {
			return deletedCount, err
		}
		if deleted {
			deletedCount++
		}
	}
	return deletedCount, nil
}

func (d *Deleter) deleteStuckServer(ctx context.Context, scope networkscope.NetworkScope, server *db.Server) (bool, error) {
	queries := scope.Queries()
	// A config that can't be read, such as a group's broken workflows config,
	// can also be what kept the server stuck, so it must not keep the server.
	configs, configErr := FetchConfigs(ctx, queries, server)

	deleted, err := queries.DeleteServerUnchangedSince(ctx, server.ID, server.State, server.UpdatedAt)
	if err != nil {
		return false, fmt.Errorf("delete stuck server %s: %w", server.ID.String(), err)
	}
	if !deleted {
		return false, nil
	}
	_ = d.metadataStore.DeleteServerMetadata(ctx, server.ID.String())

	if configErr != nil {
		logger.Warn("Deleted a stuck server without announcing it: its config can't be read",
			zap.String("server_id", server.ID.String()),
			zap.String("state", server.State),
			zap.Error(configErr))
		return true, nil
	}
	if d.publisher != nil && configs != nil {
		d.publisher.ServerDeleted(scope.NetworkID(), server, configs.Group, configs.Persistent)
	}
	return true, nil
}
