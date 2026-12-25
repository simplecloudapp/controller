package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const maxPlayerCountReceiptAge = 15 * time.Second

var errScheduledStopSkipped = errors.New("server no longer eligible for scheduled restart")

type serverRestartQueries interface {
	CompleteServerRestartRequests(ctx context.Context) ([]pgtype.UUID, error)
	ListServerRestartCandidates(ctx context.Context, now pgtype.Timestamptz) ([]db.ListServerRestartCandidatesRow, error)
}

type serverRestartClock interface {
	Now() time.Time
}

// ScheduledRestarts lets the leader stop one empty server per network per pass.
// Normal reconciliation decides which servers to start afterwards.
type ScheduledRestarts struct {
	queries      serverRestartQueries
	scopeFactory networkscope.Factory
	stopService  *StopService
	metricsStore cache.MetricsStore
	clock        serverRestartClock
}

// NewScheduledRestarts creates the leader job for server restart requests.
func NewScheduledRestarts(
	queries serverRestartQueries,
	scopeFactory networkscope.Factory,
	stopService *StopService,
	metricsStore cache.MetricsStore,
	clock serverRestartClock,
) *ScheduledRestarts {
	return &ScheduledRestarts{
		queries:      queries,
		scopeFactory: scopeFactory,
		stopService:  stopService,
		metricsStore: metricsStore,
		clock:        clock,
	}
}

// RunIfDue reports whether a request completed or a server was a candidate.
// Completion also runs outside the stop window.
func (r *ScheduledRestarts) RunIfDue(ctx context.Context) (bool, error) {
	completedRequests, err := r.queries.CompleteServerRestartRequests(ctx)
	if err != nil {
		return false, fmt.Errorf("complete server restart requests: %w", err)
	}
	for _, requestID := range completedRequests {
		logger.Info("Server restart request completed", zap.String("request_id", requestID.String()))
	}

	now := pgtype.Timestamptz{Time: r.clock.Now(), Valid: true}
	candidates, err := r.queries.ListServerRestartCandidates(ctx, now)
	if err != nil {
		return len(completedRequests) > 0, fmt.Errorf("list server restart candidates: %w", err)
	}
	ran := len(completedRequests) > 0 || len(candidates) > 0
	return ran, r.stopOneServerPerNetwork(ctx, candidates)
}

// stopOneServerPerNetwork tries a network's candidates in order until one
// stops or one fails; a failure leaves the other networks unaffected.
func (r *ScheduledRestarts) stopOneServerPerNetwork(ctx context.Context, candidates []db.ListServerRestartCandidatesRow) error {
	var stopErrors []error
	finishedNetworks := make(map[pgtype.UUID]bool)
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			stopErrors = append(stopErrors, err)
			break
		}
		if finishedNetworks[candidate.McNetworkID] {
			continue
		}
		stopped, err := r.stopIfEmpty(ctx, candidate)
		if err != nil {
			stopErrors = append(stopErrors, err)
		}
		finishedNetworks[candidate.McNetworkID] = stopped || err != nil
	}
	return errors.Join(stopErrors...)
}

func (r *ScheduledRestarts) stopIfEmpty(ctx context.Context, candidate db.ListServerRestartCandidatesRow) (bool, error) {
	serverID := candidate.ID.String()
	transition := scheduledStop{metricsStore: r.metricsStore, clock: r.clock}
	empty, err := transition.isEmpty(ctx, serverID)
	if err != nil || !empty {
		return false, err
	}
	scope, err := r.scopeFactory.ForNetworkUUID(candidate.McNetworkID)
	if err != nil {
		return false, err
	}
	err = r.stopService.StopServer(ctx, scope, serverID, transition)
	switch {
	case err == nil:
		logger.Info(
			"Scheduled server stop requested",
			zap.String("network_id", scope.NetworkID()),
			zap.String("server_id", serverID),
		)
		return true, nil
	case errors.Is(err, errScheduledStopSkipped), errors.Is(err, ErrServerAlreadyStopped),
		errors.Is(err, ErrServerNotFound):
		return false, nil
	default:
		return false, fmt.Errorf("stop server %s: %w", serverID, err)
	}
}

type scheduledStop struct {
	metricsStore cache.MetricsStore
	clock        serverRestartClock
}

func (s scheduledStop) isEmpty(ctx context.Context, serverID string) (bool, error) {
	metrics, err := s.metricsStore.GetServerMetrics(ctx, serverID)
	if errors.Is(err, cache.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read player count for server %s: %w", serverID, err)
	}
	return hasRecentZeroPlayerCount(metrics, s.clock.Now()), nil
}

func (s scheduledStop) transitionToStopping(ctx context.Context, queries dbscope.NetworkQueries, server db.Server) (bool, error) {
	// A player may have joined while the stop service loaded the server and its configuration.
	empty, err := s.isEmpty(ctx, server.ID.String())
	if err != nil {
		return false, err
	}
	if !empty {
		return false, errScheduledStopSkipped
	}
	stopped, err := queries.StopServerForRestart(ctx, server.ID, s.clock.Now())
	if err != nil {
		return false, err
	}
	if !stopped {
		return false, errScheduledStopSkipped
	}
	return true, nil
}

func hasRecentZeroPlayerCount(metrics cache.ServerMetrics, now time.Time) bool {
	return metrics.PlayerCount == 0 &&
		cache.IsMetricsObservationFresh(metrics.PlayerCountReceivedAt, now, maxPlayerCountReceiptAge)
}
