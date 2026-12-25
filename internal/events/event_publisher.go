package events

import (
	"context"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/logger"
	"controller-v2/internal/nats"
	"controller-v2/internal/networkstate"

	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// commitReportTimeout bounds the commit report, which every event about a
// server, server group or persistent server waits for.
const commitReportTimeout = time.Second

// EventPublisher publishes controller resource and lifecycle events.
//
// Call the server, server group and persistent server methods only after the
// change they announce has committed: the event carries the network's
// revision read at publish time.
type EventPublisher struct {
	natsManager    *nats.ConnectionManager
	metricsStore   cache.MetricsStore
	commitReporter networkstate.CommitReporter
}

// NewEventPublisher creates a publisher backed by NATS and runtime metrics.
// commitReporter reports the change that an event about a server, server
// group or persistent server announces, and returns the revision the event
// carries.
func NewEventPublisher(
	nm *nats.ConnectionManager,
	metricsStore cache.MetricsStore,
	commitReporter networkstate.CommitReporter,
) *EventPublisher {
	return &EventPublisher{
		natsManager:    nm,
		metricsStore:   metricsStore,
		commitReporter: commitReporter,
	}
}

// Publish after commit so the reported revision covers the announced change.
// If the head read fails, clients still need the event, even though they
// cannot tell which revision includes it.
func (p *EventPublisher) publishEventWithRevision(networkID, resource, action string, event proto.Message, logFields ...zap.Field) {
	var header natsgo.Header
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		logger.Warn("network state revision headers left out of an event",
			zap.String("network_id", networkID),
			zap.Error(fmt.Errorf("parse network id: %w", err)))
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), commitReportTimeout)
		head, err := p.commitReporter.ReportCommit(ctx, networkUUID)
		cancel()
		if err != nil {
			logger.Warn("network state revision headers left out of an event",
				zap.String("network_id", networkID),
				zap.Error(err))
		} else {
			header = buildRevisionHeader(head)
		}
	}
	_ = PublishEventWithHeader(p.natsManager, networkID, resource, action, header, event, logFields...)
}

func buildRevisionHeader(head networkstate.Head) natsgo.Header {
	header := natsgo.Header{}
	head.SetHeaders(header)
	return header
}
