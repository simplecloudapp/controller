package networkstate

import (
	"context"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/singleflight"
)

// snapshotLoadTimeout bounds a shared load, which can outlive the request that
// started it.
const snapshotLoadTimeout = 10 * time.Second

// NetworkStateLoader loads whole network states for GET /v0/network-state.
//
//nolint:revive // "Loader" alone would not say what it loads at its fields and arguments in the web package.
type NetworkStateLoader struct {
	database primaryDatabase
	metrics  cache.MetricsStore
	now      func() time.Time
	loads    singleflight.Group
}

type itemsAtHead struct {
	head  Head
	items networkItems
}

// NewNetworkStateLoader creates a loader. database must connect to the
// primary: a lagging replica could return a revision whose next batches went
// out before the client subscribed.
func NewNetworkStateLoader(
	database primaryDatabase,
	metrics cache.MetricsStore,
	now func() time.Time,
) *NetworkStateLoader {
	return &NetworkStateLoader{
		database: database,
		metrics:  metrics,
		now:      now,
	}
}

// Load returns networkID's state at the revision current when Load starts,
// or a later one. It returns nil when copies are off.
func (l *NetworkStateLoader) Load(ctx context.Context, networkID pgtype.UUID) (*pb.NetworkState, error) {
	network, err := db.New(l.database).GetMcNetworkById(ctx, networkID)
	if err != nil {
		return nil, fmt.Errorf("read network state copy mode: %w", err)
	}
	mode := parseStoredCopyMode(network.StateCopyMode)
	if !keepsCopies(mode) {
		return nil, nil
	}

	loaded, err := l.loadItems(ctx, networkID)
	if err != nil {
		return nil, err
	}
	metrics, err := loadFreshMetrics(ctx, l.metrics, loaded.items.serverIDs(), l.now())
	if err != nil {
		return nil, fmt.Errorf("load server metrics: %w", err)
	}
	return &pb.NetworkState{
		CopyMode:          mode,
		HistoryId:         loaded.head.HistoryID,
		Revision:          loaded.head.Revision,
		Servers:           loaded.items.Servers,
		ServerGroups:      loaded.items.ServerGroups,
		PersistentServers: loaded.items.PersistentServers,
		Metrics:           metrics,
	}, nil
}

// loadItems reads the head first, so the snapshot is never older than the
// request. Requests that read the same head share one load. That load reads
// the head again in its own transaction, at or above the requests' head. It
// runs without the first request's cancellation, so a client that goes away
// fails none of the requests waiting for the load. A waiting request holds no
// database connection, because it read the head with a single statement, and
// stops waiting when its own request ends.
func (l *NetworkStateLoader) loadItems(ctx context.Context, networkID pgtype.UUID) (itemsAtHead, error) {
	head, err := readHead(ctx, l.database, networkID)
	if err != nil {
		return itemsAtHead{}, err
	}
	loadKey := fmt.Sprintf("%x/%d/%d", networkID.Bytes, head.HistoryID, head.Revision)

	results := l.loads.DoChan(loadKey, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotLoadTimeout)
		defer cancel()
		return l.readItemsAtCurrentHead(loadCtx, networkID)
	})
	select {
	case <-ctx.Done():
		return itemsAtHead{}, fmt.Errorf("wait for network state: %w", ctx.Err())
	case result := <-results:
		if result.Err != nil {
			return itemsAtHead{}, fmt.Errorf("read network state: %w", result.Err)
		}
		return result.Val.(itemsAtHead), nil
	}
}

func (l *NetworkStateLoader) readItemsAtCurrentHead(ctx context.Context, networkID pgtype.UUID) (itemsAtHead, error) {
	tx, err := l.database.BeginTx(ctx, consistentRead)
	if err != nil {
		return itemsAtHead{}, fmt.Errorf("begin snapshot transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	head, err := readHead(ctx, tx, networkID)
	if err != nil {
		return itemsAtHead{}, err
	}
	rowsByNetwork, err := listNetworkRows(ctx, tx, []pgtype.UUID{networkID})
	if err != nil {
		return itemsAtHead{}, err
	}
	items, err := buildNetworkItems(rowsByNetwork[networkID.Bytes])
	if err != nil {
		return itemsAtHead{}, err
	}
	return itemsAtHead{head: head, items: items}, nil
}
