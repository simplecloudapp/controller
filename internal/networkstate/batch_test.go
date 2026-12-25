package networkstate

import (
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/stretchr/testify/require"
)

const testHistoryID = 7

var (
	serverOne           = makeTestUUID(1)
	serverTwo           = makeTestUUID(2)
	groupOne            = makeTestUUID(3)
	persistentServerOne = makeTestUUID(4)
	serverThree         = makeTestUUID(5)
	groupTwo            = makeTestUUID(6)
)

func TestBuildBatchHoldsEveryChangedItemOnceAndDeletesTheMissingOnesOnly(t *testing.T) {
	network := ownedNetwork{NetworkID: networkA, CopyMode: syncMode, HeadRevision: 13, RelayedRevision: 10}
	changes := []changeEntry{
		{Revision: 11, Kind: entityServer, EntityID: serverOne},
		{Revision: 11, Kind: entityServerGroup, EntityID: groupOne},
		{Revision: 12, Kind: entityServer, EntityID: serverTwo},
		{Revision: 12, Kind: entityPersistentServer, EntityID: persistentServerOne},
		{Revision: 13, Kind: entityServer, EntityID: serverOne},
		{Revision: 13, Kind: entityServer, EntityID: serverTwo},
	}
	serverOneItem := &pb.StateServer{Id: serverOne.Bytes[:], State: "AVAILABLE"}
	groupItem := &pb.StateServerGroup{Id: groupOne.Bytes[:]}
	items := networkItems{
		Servers:      []*pb.StateServer{serverOneItem, {Id: serverThree.Bytes[:]}},
		ServerGroups: []*pb.StateServerGroup{groupItem, {Id: groupTwo.Bytes[:]}},
	}

	batch := buildBatch(network, items, changes, testHistoryID)

	require.Equal(t, uint64(testHistoryID), batch.GetHistoryId())
	require.Equal(t, uint64(10), batch.GetBaseRevision())
	require.Equal(t, uint64(13), batch.GetRevision())
	require.Equal(t, []*pb.StateServer{serverOneItem}, batch.GetServers(), "a server changed twice is sent once")
	require.Equal(t, []*pb.StateServerGroup{groupItem}, batch.GetServerGroups(), "only the changed items of the whole network")
	require.Equal(t, [][]byte{serverTwo.Bytes[:]}, batch.GetDeletedServerIds(), "a server changed twice and gone is deleted once")
	require.Equal(t, [][]byte{persistentServerOne.Bytes[:]}, batch.GetDeletedPersistentServerIds())
	require.Empty(t, batch.GetDeletedServerGroupIds())
}

func TestBuildBatchWithAMissingRevisionMakesClientsBehindItReload(t *testing.T) {
	network := ownedNetwork{NetworkID: networkA, CopyMode: syncMode, HeadRevision: 13, RelayedRevision: 10}
	changesWithoutTwelve := []changeEntry{
		{Revision: 11, Kind: entityServer, EntityID: serverOne},
		{Revision: 13, Kind: entityServer, EntityID: serverTwo},
		{Revision: 13, Kind: entityServer, EntityID: serverOne},
	}
	items := networkItems{Servers: []*pb.StateServer{{Id: serverOne.Bytes[:]}}}

	batch := buildBatch(network, items, changesWithoutTwelve, testHistoryID)

	require.Equal(t, uint64(13), batch.GetBaseRevision(), "the batch starts at its own revision")
	require.Equal(t, uint64(13), batch.GetRevision())
	require.Empty(t, batch.GetServers())
	require.Empty(t, batch.GetDeletedServerIds())
}

func TestBuildBatchIgnoresEntriesOutsideItsRange(t *testing.T) {
	network := ownedNetwork{NetworkID: networkA, CopyMode: syncMode, HeadRevision: 11, RelayedRevision: 10}
	for _, outsideRevision := range []uint64{10, 12} {
		changes := []changeEntry{{Revision: outsideRevision, Kind: entityServer, EntityID: serverTwo}}

		batch := buildBatch(network, networkItems{}, changes, testHistoryID)

		require.Equal(t, batch.GetBaseRevision(), batch.GetRevision(),
			"an entry of revision %d does not stand in for revision 11", outsideRevision)
	}
}
