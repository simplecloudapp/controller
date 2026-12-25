package server

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type noServerRowExecutor struct {
	stopServiceTestExecutor
}

func (noServerRowExecutor) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return stopPreflightTestRow{err: pgx.ErrNoRows}
}

func newHeapUsageHandlerKnowingServer(
	t *testing.T,
	networkID, serverID pgtype.UUID,
) (*HeapUsageHandler, cache.MetricsStore) {
	t.Helper()
	statusSnapshots := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() { require.NoError(t, statusSnapshots.Close()) })
	require.NoError(t, statusSnapshots.Set(
		t.Context(),
		dbscope.ServerStatusSnapshotCacheKey(networkID, serverID),
		db.GetServerStatusSnapshotByIDAndNetworkRow{ID: serverID, State: util.ServerStateAvailable},
		time.Minute,
	))
	metricsStore := newTestMetricsStore(t)
	return NewHeapUsageHandler(networkscope.NewFactory(noServerRowExecutor{}, statusSnapshots), metricsStore), metricsStore
}

func TestHeapUsageHandlerStoresUsedHeapInMegabytes(t *testing.T) {
	networkID, serverID := pgxUUID(101), pgxUUID(102)
	handler, metricsStore := newHeapUsageHandlerKnowingServer(t, networkID, serverID)

	err := handler.Handle(t.Context(), networkID.String(), serverID.String(), []byte("402653184"))

	require.NoError(t, err)
	heapUsageMB, err := metricsStore.GetServerHeapUsage(t.Context(), serverID.String())
	require.NoError(t, err)
	require.NotNil(t, heapUsageMB)
	assert.InDelta(t, 384.0, *heapUsageMB, 0.001)
}

func TestHeapUsageHandlerDropsReportForServerOfAnotherNetwork(t *testing.T) {
	ownerNetworkID, otherNetworkID, serverID := pgxUUID(103), pgxUUID(104), pgxUUID(105)
	handler, metricsStore := newHeapUsageHandlerKnowingServer(t, ownerNetworkID, serverID)

	err := handler.Handle(t.Context(), otherNetworkID.String(), serverID.String(), []byte("402653184"))

	require.NoError(t, err)
	heapUsageMB, err := metricsStore.GetServerHeapUsage(t.Context(), serverID.String())
	require.NoError(t, err)
	assert.Nil(t, heapUsageMB)
}

func TestHeapUsageHandlerRejectsPayloadThatIsNotAByteCount(t *testing.T) {
	networkID, serverID := pgxUUID(106), pgxUUID(107)
	handler, metricsStore := newHeapUsageHandlerKnowingServer(t, networkID, serverID)

	for _, payload := range []string{"", "abc", "-1", "1.5", " 1", "9223372036854775808"} {
		t.Run(payload, func(t *testing.T) {
			err := handler.Handle(t.Context(), networkID.String(), serverID.String(), []byte(payload))

			require.ErrorContains(t, err, "parse heap used bytes")
			heapUsageMB, err := metricsStore.GetServerHeapUsage(t.Context(), serverID.String())
			require.NoError(t, err)
			assert.Nil(t, heapUsageMB)
		})
	}
}
