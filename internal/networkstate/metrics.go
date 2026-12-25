package networkstate

import (
	"context"
	"math"
	"time"

	"controller-v2/internal/cache"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

// loadFreshMetrics returns the metrics of the servers whose last report is
// fresh at now, by the rule the HTTP API uses. A client shows zeros for the
// servers left out, as the HTTP API does.
func loadFreshMetrics(
	ctx context.Context,
	store cache.MetricsStore,
	serverIDs []pgtype.UUID,
	now time.Time,
) ([]*pb.StateServerMetrics, error) {
	freshMetrics := make([]*pb.StateServerMetrics, 0, len(serverIDs))
	for _, serverID := range serverIDs {
		metrics, fresh, err := cache.LoadFreshServerMetrics(ctx, store, serverID.String(), now)
		if err != nil {
			return nil, err
		}
		if !fresh {
			continue
		}
		freshMetrics = append(freshMetrics, buildStateServerMetrics(serverID, metrics))
	}
	return freshMetrics, nil
}

func buildStateServerMetrics(serverID pgtype.UUID, metrics cache.ServerMetrics) *pb.StateServerMetrics {
	stateMetrics := &pb.StateServerMetrics{
		ServerId:    serverID.Bytes[:],
		PlayerCount: clampPlayerCountToUint32(metrics.PlayerCount),
		CpuUsage:    metrics.CPUUsage,
		MemoryUsage: metrics.MemoryUsage,
	}
	if !metrics.LastActivity.IsZero() {
		lastActivityNanos := metrics.LastActivity.UnixNano()
		stateMetrics.LastActivityNanos = &lastActivityNanos
	}
	return stateMetrics
}

// clampPlayerCountToUint32 fits a stored count into the pulse's uint32. A ping
// reports an int32, so only a misreporting server stores a negative count;
// the HTTP API shows that count, the wire carries 0.
func clampPlayerCountToUint32(playerCount int64) uint32 {
	if playerCount <= 0 {
		return 0
	}
	if playerCount > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(playerCount)
}
