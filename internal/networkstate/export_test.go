package networkstate

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// The integration tests run the relay's rounds one by one, and its loop with
// their own ticks instead of real time.

type (
	PrimaryDatabase  = primaryDatabase
	SubjectPublisher = subjectPublisher
)

func (r *Relay) RunOnTicks(ctx context.Context, announcedNetworkIDs <-chan pgtype.UUID, roundTicks, pulseTicks <-chan time.Time) {
	r.runOnTicks(ctx, announcedNetworkIDs, roundTicks, pulseTicks)
}

func (r *Relay) RunRound(ctx context.Context) {
	r.runRound(ctx, pulseWhereNeeded)
}

func (r *Relay) RunRoundOnPulseTick(ctx context.Context) {
	r.runRound(ctx, pulseEveryNetwork)
}

func BuildBatchSubject(networkID pgtype.UUID) string {
	return buildBatchSubject(networkID)
}

func BuildPulseSubject(networkID pgtype.UUID) string {
	return buildPulseSubject(networkID)
}
