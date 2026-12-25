package networkstate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	// A round also runs without an announcement, in case one is lost.
	roundInterval = time.Second
	pulseInterval = 5 * time.Second
	// The last round at shutdown runs after Run's context ended, so it gets
	// its own limit; shutdown waits for it.
	lastRoundTimeout = time.Second
)

// The values of runRound's pulsesEveryNetwork. A round that pulses only where
// needed still pulses each network whose clients may not know its mode.
const (
	pulseEveryNetwork = true
	pulseWhereNeeded  = false
)

type subjectPublisher interface {
	Publish(subject string, data []byte) error
}

// The relay's subjects all have this infix after the network id, so that one
// wildcard covers each of them.
const copySubjectInfix = ".state."

func buildBatchSubject(networkID pgtype.UUID) string {
	return networkID.String() + copySubjectInfix + "v1.batch"
}

func buildPulseSubject(networkID pgtype.UUID) string {
	return networkID.String() + copySubjectInfix + "v1.pulse"
}

// BuildCopySubjectsWildcard returns the wildcard that covers every subject
// the relay publishes on for networkID; network credentials may not publish
// on it.
func BuildCopySubjectsWildcard(networkID string) string {
	return networkID + copySubjectInfix + ">"
}

// Relay publishes the changes of the networks this controller owns as
// batches, in revision order, and a pulse for each of them every five
// seconds.
type Relay struct {
	database     primaryDatabase
	publisher    subjectPublisher
	metrics      cache.MetricsStore
	now          func() time.Time
	controllerID string

	// Both are replaced at the end of every round whose read succeeded.
	ownedNetworkIDs map[[16]byte]bool
	pulsedCopyModes map[[16]byte]pb.StateCopyMode
}

// NewRelay creates a relay for the networks assigned to controllerID.
// database must connect to the primary, and publisher must send batches and
// pulses on one connection, so that they arrive in the order they were sent.
func NewRelay(
	database primaryDatabase,
	publisher subjectPublisher,
	metrics cache.MetricsStore,
	now func() time.Time,
	controllerID string,
) *Relay {
	return &Relay{
		database:     database,
		publisher:    publisher,
		metrics:      metrics,
		now:          now,
		controllerID: controllerID,
	}
}

// Run relays until ctx ends. A value on announcedNetworkIDs names a network
// whose revision may have gone up; it starts a round at once if the last
// round found that network owned by this controller. Everything runs in this
// one goroutine, so a pulse never goes out before the batch it describes.
func (r *Relay) Run(ctx context.Context, announcedNetworkIDs <-chan pgtype.UUID) {
	roundTicker := time.NewTicker(roundInterval)
	defer roundTicker.Stop()
	pulseTicker := time.NewTicker(pulseInterval)
	defer pulseTicker.Stop()
	r.runOnTicks(ctx, announcedNetworkIDs, roundTicker.C, pulseTicker.C)
}

// runOnTicks runs a round at once, then on every round tick and announcement
// of an owned network, and a round with pulses on every pulse tick. When ctx
// ends, it runs one last round with pulses, so that clients keep trusting
// their copies while another controller takes the networks over: a client
// stops 15 s after its last pulse.
func (r *Relay) runOnTicks(
	ctx context.Context,
	announcedNetworkIDs <-chan pgtype.UUID,
	roundTicks, pulseTicks <-chan time.Time,
) {
	r.runRound(ctx, pulseWhereNeeded)
	for {
		select {
		case <-ctx.Done():
			lastRoundCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastRoundTimeout)
			r.runRound(lastRoundCtx, pulseEveryNetwork)
			cancel()
			return
		case networkID := <-announcedNetworkIDs:
			queuedNetworkIDs := takeQueuedAnnouncements(networkID, announcedNetworkIDs)
			if r.ownsAny(queuedNetworkIDs) {
				r.runRound(ctx, pulseWhereNeeded)
			}
		case <-roundTicks:
			r.runRound(ctx, pulseWhereNeeded)
		case <-pulseTicks:
			r.runRound(ctx, pulseEveryNetwork)
		}
	}
}

// takeQueuedAnnouncements takes every network id queued behind first and
// returns them with first, because one round covers them all.
func takeQueuedAnnouncements(first pgtype.UUID, announcedNetworkIDs <-chan pgtype.UUID) []pgtype.UUID {
	queuedNetworkIDs := []pgtype.UUID{first}
	for {
		select {
		case networkID := <-announcedNetworkIDs:
			queuedNetworkIDs = append(queuedNetworkIDs, networkID)
		default:
			return queuedNetworkIDs
		}
	}
}

// ownsAny reports whether the last round found any of networkIDs owned. A
// network assigned since then is not known yet; the next timed round picks
// it up.
func (r *Relay) ownsAny(networkIDs []pgtype.UUID) bool {
	for _, networkID := range networkIDs {
		if r.ownedNetworkIDs[networkID.Bytes] {
			return true
		}
	}
	return false
}

// roundSnapshot is what a round read in its one transaction.
type roundSnapshot struct {
	historyID        uint64
	rowsByNetwork    map[[16]byte]networkRows
	changesByNetwork map[[16]byte][]changeEntry
}

// runRound plans each owned network's step, then carries the steps out. A
// network whose step fails gets no pulse in this round. Its last pulse is
// then forgotten, so the next round tries the whole step again, pulse
// included.
func (r *Relay) runRound(ctx context.Context, pulsesEveryNetwork bool) {
	steps, snapshot, err := r.readAndPlanRound(ctx, pulsesEveryNetwork)
	if err != nil {
		if logger.ShouldLog("network_state_relay_round_failed") {
			logger.WithRateLimit("network_state_relay_round_failed").Warn("network state relay round failed", zap.Error(err))
		}
		return
	}

	ownedNetworkIDs := make(map[[16]byte]bool, len(steps))
	pulsedCopyModes := make(map[[16]byte]pb.StateCopyMode, len(steps))
	for _, step := range steps {
		networkID := step.network.NetworkID
		ownedNetworkIDs[networkID.Bytes] = true
		if err := r.relayNetwork(ctx, snapshot, step); err != nil {
			rateLimitKey := "network_state_not_relayed_" + networkID.String()
			if logger.ShouldLog(rateLimitKey) {
				logger.WithRateLimit(rateLimitKey).Warn("network state not relayed",
					zap.String("network_id", networkID.String()),
					zap.Uint64("revision", step.network.HeadRevision),
					zap.Error(err))
			}
			continue
		}
		if step.sendsPulse {
			pulsedCopyModes[networkID.Bytes] = step.network.CopyMode
		} else if pulsedCopyMode, known := r.pulsedCopyModes[networkID.Bytes]; known {
			pulsedCopyModes[networkID.Bytes] = pulsedCopyMode
		}
	}
	r.ownedNetworkIDs = ownedNetworkIDs
	r.pulsedCopyModes = pulsedCopyModes
}

// readAndPlanRound reads the history id and the owned networks, plans each
// network's step, and reads the rows and change log entries that the steps
// need, all in one snapshot, so that a batch and a checksum equal the
// database at their revision.
func (r *Relay) readAndPlanRound(ctx context.Context, pulsesEveryNetwork bool) ([]roundStep, roundSnapshot, error) {
	tx, err := r.database.BeginTx(ctx, consistentRead)
	if err != nil {
		return nil, roundSnapshot{}, fmt.Errorf("begin round: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	historyID, err := db.New(tx).GetNetworkStateHistoryID(ctx)
	if err != nil {
		return nil, roundSnapshot{}, fmt.Errorf("read history id: %w", err)
	}
	ownedNetworks, err := r.listOwnedNetworks(ctx, tx)
	if err != nil {
		return nil, roundSnapshot{}, err
	}
	steps := planRoundSteps(ownedNetworks, r.pulsedCopyModes, pulsesEveryNetwork)

	var readNetworkIDs []pgtype.UUID
	changesByNetwork := make(map[[16]byte][]changeEntry)
	for _, step := range steps {
		if step.readsNetwork {
			readNetworkIDs = append(readNetworkIDs, step.network.NetworkID)
		}
		if !step.sendsBatch {
			continue
		}
		changes, err := listUnrelayedChanges(ctx, tx, step.network)
		if err != nil {
			return nil, roundSnapshot{}, err
		}
		changesByNetwork[step.network.NetworkID.Bytes] = changes
	}
	rowsByNetwork, err := listNetworkRows(ctx, tx, readNetworkIDs)
	if err != nil {
		return nil, roundSnapshot{}, err
	}
	return steps, roundSnapshot{
		historyID:        uint64(historyID),
		rowsByNetwork:    rowsByNetwork,
		changesByNetwork: changesByNetwork,
	}, nil
}

func (r *Relay) listOwnedNetworks(ctx context.Context, database db.DBTX) ([]ownedNetwork, error) {
	controllerID := pgtype.Text{String: r.controllerID, Valid: true}
	rows, err := db.New(database).ListNetworkStateRevisionsForController(ctx, controllerID)
	if err != nil {
		return nil, fmt.Errorf("read owned networks: %w", err)
	}
	ownedNetworks := make([]ownedNetwork, 0, len(rows))
	for _, row := range rows {
		ownedNetworks = append(ownedNetworks, ownedNetwork{
			NetworkID:       row.McNetworkID,
			CopyMode:        parseStoredCopyMode(row.StateCopyMode),
			HeadRevision:    uint64(row.Revision),
			RelayedRevision: uint64(row.RelayedRevision),
		})
	}
	return ownedNetworks, nil
}

func listUnrelayedChanges(ctx context.Context, database db.DBTX, network ownedNetwork) ([]changeEntry, error) {
	entries, err := db.New(database).ListNetworkStateChangesAfter(ctx, db.ListNetworkStateChangesAfterParams{
		McNetworkID:   network.NetworkID,
		AfterRevision: int64(network.RelayedRevision),
	})
	if err != nil {
		return nil, fmt.Errorf("list changes of network %s: %w", network.NetworkID, err)
	}
	changes := make([]changeEntry, 0, len(entries))
	for _, entry := range entries {
		changes = append(changes, changeEntry{
			Revision: uint64(entry.Revision),
			Kind:     entityKind(entry.EntityKind),
			EntityID: entry.EntityID,
		})
	}
	return changes, nil
}

// relayNetwork carries out one network's step and stops at the first
// failure. Publishing comes before storing the relayed revision: a crash in
// between sends the range again, which clients drop or apply again.
func (r *Relay) relayNetwork(ctx context.Context, snapshot roundSnapshot, step roundStep) error {
	network := step.network
	var checksum *uint64
	var serverIDs []pgtype.UUID
	if step.readsNetwork {
		items, err := buildNetworkItems(snapshot.rowsByNetwork[network.NetworkID.Bytes])
		if err != nil {
			return err
		}
		if step.sendsBatch {
			if err := r.publishBatch(network, items, snapshot); err != nil {
				return err
			}
		}
		itemsChecksum := items.checksum()
		checksum = &itemsChecksum
		serverIDs = items.serverIDs()
	}
	if step.storesRelayedRevision {
		if err := r.markRevisionRelayed(ctx, network.NetworkID, snapshot.historyID, network.HeadRevision); err != nil {
			return err
		}
	}
	if !step.sendsPulse {
		return nil
	}
	metrics, err := loadFreshMetrics(ctx, r.metrics, serverIDs, r.now())
	if err != nil {
		return fmt.Errorf("load server metrics: %w", err)
	}
	pulse := &pb.StatePulse{
		HistoryId: snapshot.historyID,
		Revision:  network.HeadRevision,
		CopyMode:  network.CopyMode,
		Checksum:  checksum,
		Metrics:   metrics,
	}
	return r.publish(buildPulseSubject(network.NetworkID), pulse)
}

// publishBatch publishes network's batch, or the gap batch when the batch is
// larger than the broker accepts, so that clients reload instead of waiting
// for a batch that never fits.
func (r *Relay) publishBatch(network ownedNetwork, items networkItems, snapshot roundSnapshot) error {
	subject := buildBatchSubject(network.NetworkID)
	batch := buildBatch(network, items, snapshot.changesByNetwork[network.NetworkID.Bytes], snapshot.historyID)
	err := r.publish(subject, batch)
	if errors.Is(err, natsgo.ErrMaxPayload) {
		return r.publish(subject, buildGapBatch(network, snapshot.historyID))
	}
	return err
}

func (r *Relay) publish(subject string, message proto.Message) error {
	data, err := proto.Marshal(message)
	if err != nil {
		return fmt.Errorf("marshal message for %s: %w", subject, err)
	}
	if err := r.publisher.Publish(subject, data); err != nil {
		return fmt.Errorf("publish on %s: %w", subject, err)
	}
	return nil
}

// markRevisionRelayed stores revision as relayed, unless the history id is
// no longer historyID, the one the round read, and deletes the change log
// entries up to the stored revision.
func (r *Relay) markRevisionRelayed(ctx context.Context, networkID pgtype.UUID, historyID, revision uint64) error {
	tx, err := r.database.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin marking relayed: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	queries := db.New(tx)
	if err := queries.StoreNetworkStateRelayedRevision(ctx, db.StoreNetworkStateRelayedRevisionParams{
		McNetworkID:     networkID,
		RelayedRevision: int64(revision),
		RoundHistoryID:  int64(historyID),
	}); err != nil {
		return fmt.Errorf("store relayed revision: %w", err)
	}
	if err := queries.DeleteRelayedNetworkStateChanges(ctx, networkID); err != nil {
		return fmt.Errorf("delete relayed changes: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit marking relayed: %w", err)
	}
	return nil
}
