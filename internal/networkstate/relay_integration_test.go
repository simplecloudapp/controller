//go:build integration

package networkstate_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/networkstate"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

func TestEachWriteGoesOutAsOneBatchFromTheRevisionBeforeItAndThenAPulseWithTheNetworksChecksum(t *testing.T) {
	fixture := newRelayTest(t)
	random := rand.New(rand.NewPCG(17, 1))
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	batchSubject := networkstate.BuildBatchSubject(fixture.networkID)
	pulseSubject := networkstate.BuildPulseSubject(fixture.networkID)
	fixture.relay.RunRound(t.Context())
	fixture.publisher.takeAll()

	for round := range sequentialWriteRounds {
		when := fmt.Sprintf("after write %d", round)
		revisionBefore := fixture.copy.revision
		require.NoError(t, writer.writeOnce(t.Context(), random))

		fixture.relay.RunRoundOnPulseTick(t.Context())

		messages := fixture.publisher.takeAll()
		require.Len(t, messages, 2, when)
		require.Equal(t, batchSubject, messages[0].subject, "%s: the batch goes out first", when)
		require.Equal(t, pulseSubject, messages[1].subject, when)
		batch := decodeBatches(t, fixture.networkID, messages)[0]
		require.Equal(t, revisionBefore, batch.GetBaseRevision(), when)
		require.Equal(t, revisionBefore+1, batch.GetRevision(), when)
		fixture.applyMessages(t, messages)
		fixture.requirePulseChecksumEqualsCopy(t, when)
		fixture.requireCopyEqualsSnapshot(t, when)
		fixture.requireNoRelayedChangesLeft(t, when)
	}
}

func TestANetworkWithoutCopiesIsMarkedRelayedWithoutReadingItsRows(t *testing.T) {
	fixture := newRelayTest(t)
	fixture.setCopyMode(t, "off")
	serverID, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	require.NoError(t, fixture.metrics.SetServerMetrics(t.Context(), serverID.String(), cache.ServerMetrics{PlayerCount: 3}))
	database := &rowReadCountingDatabase{Pool: fixture.pool}
	relay := fixture.newRelay(database, fixture.publisher)

	relay.RunRoundOnPulseTick(t.Context())

	require.Zero(t, database.rowReads.Load(), "the round read rows of a network without copies")
	messages := fixture.publisher.takeAll()
	require.Len(t, messages, 1, "a batch went out for a network without copies")
	require.Equal(t, networkstate.BuildPulseSubject(fixture.networkID), messages[0].subject)
	var pulse pb.StatePulse
	require.NoError(t, proto.Unmarshal(messages[0].data, &pulse))
	require.Equal(t, pb.StateCopyMode_STATE_COPY_MODE_OFF, pulse.GetCopyMode())
	require.False(t, pulse.HasChecksum())
	require.Empty(t, pulse.GetMetrics())
	head, err := db.New(fixture.pool).GetNetworkStateHead(t.Context(), fixture.networkID)
	require.NoError(t, err)
	require.Equal(t, uint64(head.Revision), pulse.GetRevision())
	require.Equal(t, uint64(head.Revision), readStoredRelayedRevision(t, fixture), "the head revision was not marked relayed")
	fixture.requireNoRelayedChangesLeft(t, "after the round")
}

func TestAChangedCopyModeAndANewlyOwnedNetworkArePulsedByTheNextRoundBetweenPulseTicks(t *testing.T) {
	fixture := newRelayTest(t)
	fixture.setCopyMode(t, "off")
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	fixture.relay.RunRound(t.Context())
	firstPulse := fixture.publisher.decodeLastPulse(t, fixture.networkID)
	fixture.relay.RunRound(t.Context())
	require.Empty(t, fixture.publisher.takeAll(), "a round between pulse ticks pulsed a network whose mode stayed")
	fixture.setCopyMode(t, "sync")

	fixture.relay.RunRound(t.Context())
	switchedPulse := fixture.publisher.decodeLastPulse(t, fixture.networkID)
	assignedNetworkID := insertOwnedNetwork(t, fixture, "assigned")
	fixture.relay.RunRound(t.Context())
	assignedRoundMessages := fixture.publisher.takeAll()

	require.Equal(t, pb.StateCopyMode_STATE_COPY_MODE_OFF, firstPulse.GetCopyMode(), "a newly owned network got no pulse")
	require.Equal(t, pb.StateCopyMode_STATE_COPY_MODE_SYNC, switchedPulse.GetCopyMode())
	headRevision, checksum := fixture.loadChecksum(t)
	require.Equal(t, headRevision, switchedPulse.GetRevision())
	require.True(t, switchedPulse.HasChecksum())
	require.Equal(t, checksum, switchedPulse.GetChecksum())
	require.Len(t, assignedRoundMessages, 1, "a network owned before got a pulse between pulse ticks")
	require.Equal(t, networkstate.BuildPulseSubject(assignedNetworkID), assignedRoundMessages[0].subject)
}

func TestANewOwnerContinuesAtTheStoredRelayedRevisionAfterAHandoverWhileAServerhostKeepsAlive(t *testing.T) {
	fixture := newRelayTest(t)
	fixture.insertServerhostWithKeepAlive(t, time.Now())
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	fixture.relay.RunRound(t.Context())
	fixture.applyMessages(t, fixture.publisher.takeAll())
	relayedByFormerOwner := readStoredRelayedRevision(t, fixture)
	secondRelay := fixture.newSecondControllersRelay(t)
	fixture.assignNetwork(t, pgtype.Text{})
	for range 3 {
		_, err := writer.createGroupWithServer(t.Context())
		require.NoError(t, err)
		fixture.relay.RunRound(t.Context())
		secondRelay.RunRound(t.Context())
	}
	roundsWithoutOwner := fixture.publisher.takeAll()
	fixture.assignNetwork(t, pgtype.Text{String: secondControllerID, Valid: true})

	secondRelay.RunRound(t.Context())

	require.Empty(t, roundsWithoutOwner, "a relay published for a network nobody owns")
	batches := decodeBatches(t, fixture.networkID, fixture.publisher.takeAll())
	require.Len(t, batches, 1)
	require.Equal(t, relayedByFormerOwner, batches[0].GetBaseRevision())
	fixture.copy.apply(t, batches[0])
	fixture.requireCopyEqualsSnapshot(t, "after the new owner's round")
}

func TestAnInactiveNetworkTakesRevisionsWithoutChangesAndGetsAnEmptyBatchAtTheHeadRevisionWhenActiveAgain(t *testing.T) {
	fixture := newRelayTest(t)
	fixture.insertServerhostWithKeepAlive(t, time.Now().Add(-2*time.Minute))
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	fixture.relay.RunRound(t.Context())
	fixture.publisher.takeAll()
	relayedBeforeInactive := readStoredRelayedRevision(t, fixture)
	fixture.assignNetwork(t, pgtype.Text{})
	for range 2 {
		_, err := writer.createGroupWithServer(t.Context())
		require.NoError(t, err)
	}
	var changesWhileInactive int
	err = fixture.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM network_state_changes WHERE mc_network_id = $1`, fixture.networkID).Scan(&changesWhileInactive)
	require.NoError(t, err)
	fixture.assignNetwork(t, pgtype.Text{String: relayControllerID, Valid: true})

	fixture.relay.RunRound(t.Context())

	require.Zero(t, changesWhileInactive, "an inactive network recorded changes")
	headRevision, _ := fixture.loadChecksum(t)
	require.Equal(t, relayedBeforeInactive+2, headRevision, "writes to an inactive network took no revision")
	batches := decodeBatches(t, fixture.networkID, fixture.publisher.takeAll())
	require.Len(t, batches, 1)
	require.Equal(t, headRevision, batches[0].GetBaseRevision(), "a client behind the head revision must reload")
	require.Equal(t, headRevision, batches[0].GetRevision())
	require.Empty(t, batches[0].GetServers())
	require.Empty(t, batches[0].GetServerGroups())
}

func TestAHoleInTheChangeLogGivesAnEmptyBatchAtTheHeadRevision(t *testing.T) {
	fixture := newRelayTest(t)
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	for range 3 {
		_, err := writer.createGroupWithServer(t.Context())
		require.NoError(t, err)
	}
	_, err := fixture.pool.Exec(t.Context(),
		`DELETE FROM network_state_changes WHERE mc_network_id = $1 AND revision = 2`, fixture.networkID)
	require.NoError(t, err)

	fixture.relay.RunRound(t.Context())

	batches := decodeBatches(t, fixture.networkID, fixture.publisher.takeAll())
	require.Len(t, batches, 1)
	require.Equal(t, uint64(3), batches[0].GetBaseRevision(), "a client behind the head revision must reload")
	require.Equal(t, uint64(3), batches[0].GetRevision())
	require.Empty(t, batches[0].GetServers())
	require.Empty(t, batches[0].GetServerGroups())
}

func TestARowChangedWithoutTheTriggersChangesTheNextPulsesChecksumAtTheSameRevision(t *testing.T) {
	fixture := newRelayTest(t)
	serverID, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	fixture.relay.RunRoundOnPulseTick(t.Context())
	pulseBefore := fixture.publisher.decodeLastPulse(t, fixture.networkID)
	writeWithoutTrigger(t, fixture, `UPDATE servers SET state = 'INGAME' WHERE id = $1`, serverID)

	fixture.relay.RunRoundOnPulseTick(t.Context())

	pulseAfter := fixture.publisher.decodeLastPulse(t, fixture.networkID)
	headRevision, checksum := fixture.loadChecksum(t)
	require.Equal(t, pulseBefore.GetRevision(), pulseAfter.GetRevision(), "the change took no revision")
	require.Equal(t, headRevision, pulseAfter.GetRevision())
	require.NotEqual(t, pulseBefore.GetChecksum(), pulseAfter.GetChecksum())
	require.Equal(t, checksum, pulseAfter.GetChecksum())
}

func TestANetworkWithARowThatCannotBeBuiltGetsNoBatchNoPulseAndOneWarningWhileTheOtherNetworkGetsBoth(t *testing.T) {
	fixture := newRelayTest(t)
	brokenNetworkID := insertOwnedNetwork(t, fixture, "broken")
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	_, err = newRandomWriter(fixture.pool, brokenNetworkID, 1).createGroupWithServer(t.Context())
	require.NoError(t, err)
	// Properties that are not a JSON object cannot be built.
	_, err = fixture.pool.Exec(t.Context(),
		`UPDATE servers SET properties = '[]' WHERE mc_network_id = $1`, brokenNetworkID)
	require.NoError(t, err)

	fixture.relay.RunRoundOnPulseTick(t.Context())
	fixture.relay.RunRoundOnPulseTick(t.Context())

	subjects := map[string]bool{}
	for _, message := range fixture.publisher.takeAll() {
		subjects[message.subject] = true
	}
	require.Equal(t, map[string]bool{
		networkstate.BuildBatchSubject(fixture.networkID): true,
		networkstate.BuildPulseSubject(fixture.networkID): true,
	}, subjects)
	require.Equal(t, 1, countLogged("WARN", "network state not relayed", brokenNetworkID.String()),
		"two failed rounds did not log exactly one warning about the broken network")
}

func TestARepairedNetworkIsPulsedByTheNextRoundBetweenPulseTicks(t *testing.T) {
	fixture := newRelayTest(t)
	serverID, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	fixture.relay.RunRoundOnPulseTick(t.Context())
	fixture.publisher.takeAll()
	_, err = fixture.pool.Exec(t.Context(), `UPDATE servers SET properties = '[]' WHERE id = $1`, serverID)
	require.NoError(t, err)
	fixture.relay.RunRound(t.Context())
	require.Empty(t, fixture.publisher.takeAll(), "a network whose rows cannot be built was relayed")
	_, err = fixture.pool.Exec(t.Context(), `UPDATE servers SET properties = '{}' WHERE id = $1`, serverID)
	require.NoError(t, err)

	fixture.relay.RunRound(t.Context())

	messages := fixture.publisher.takeAll()
	require.Len(t, messages, 2, "the repaired network waited for the next pulse tick")
	require.Equal(t, networkstate.BuildBatchSubject(fixture.networkID), messages[0].subject)
	require.Equal(t, networkstate.BuildPulseSubject(fixture.networkID), messages[1].subject)
	var pulse pb.StatePulse
	require.NoError(t, proto.Unmarshal(messages[1].data, &pulse))
	headRevision, checksum := fixture.loadChecksum(t)
	require.Equal(t, headRevision, pulse.GetRevision())
	require.Equal(t, checksum, pulse.GetChecksum())
}

func insertOwnedNetwork(t *testing.T, fixture *relayTest, name string) pgtype.UUID {
	t.Helper()
	var networkID pgtype.UUID
	err := fixture.pool.QueryRow(t.Context(),
		`INSERT INTO mc_networks (name, assigned_controller_id, state_copy_mode) VALUES ($1, $2, 'sync') RETURNING id`,
		name, relayControllerID).Scan(&networkID)
	require.NoError(t, err)
	return networkID
}

func TestConcurrentWritesKeepTheRelayedCopyEqualToTheSnapshot(t *testing.T) {
	fixture := newRelayTest(t)
	ctx := t.Context()

	writersDone := make(chan struct{})
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		for {
			select {
			case <-writersDone:
				return
			default:
			}
			fixture.relay.RunRound(ctx)
		}
	}()
	writers, _ := errgroup.WithContext(ctx)
	for writerIndex := range concurrentWriters {
		writers.Go(func() error {
			random := rand.New(rand.NewPCG(uint64(writerIndex), 2))
			writer := newRandomWriter(fixture.pool, fixture.networkID, writerIndex+1)
			for range concurrentWrites {
				if err := writer.writeOnce(ctx, random); err != nil {
					return err
				}
			}
			return nil
		})
	}
	require.NoError(t, writers.Wait())
	close(writersDone)
	<-relayDone
	fixture.relay.RunRoundOnPulseTick(ctx)

	fixture.applyMessages(t, fixture.publisher.takeAll())
	fixture.requireCopyEqualsSnapshot(t, "after the concurrent writes")
	fixture.requirePulseChecksumEqualsCopy(t, "after the concurrent writes")
}

func TestPulseStatesTheHeadAndTheFreshMetricsOfTheNetworksServers(t *testing.T) {
	fixture := newRelayTest(t)
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	serverID, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	require.NoError(t, fixture.metrics.SetServerMetrics(t.Context(), serverID.String(), cache.ServerMetrics{
		PlayerCount: 12, CPUUsage: 40.5, MemoryUsage: 900, LastActivity: time.Unix(1700000000, 5),
	}))

	fixture.relay.RunRoundOnPulseTick(t.Context())

	pulse := fixture.publisher.decodeLastPulse(t, fixture.networkID)
	headRevision, _ := fixture.loadChecksum(t)
	require.Equal(t, headRevision, pulse.GetRevision())
	require.Len(t, pulse.GetMetrics(), 1)
	require.Equal(t, serverID.Bytes[:], pulse.GetMetrics()[0].GetServerId())
	require.Equal(t, uint32(12), pulse.GetMetrics()[0].GetPlayerCount())
	require.Equal(t, int64(1700000000_000000005), pulse.GetMetrics()[0].GetLastActivityNanos())
}

func TestEveryControllerHearsAReportedCommit(t *testing.T) {
	fixture := newRelayTest(t)
	controllers := []chan pgtype.UUID{make(chan pgtype.UUID, 1), make(chan pgtype.UUID, 1)}
	for _, announcedNetworkIDs := range controllers {
		manager, connection := connectNATSManager(t)
		require.NoError(t, networkstate.SubscribeToChangeAnnouncements(manager, announcedNetworkIDs))
		require.NoError(t, connection.Flush())
	}
	announcingManager, _ := connectNATSManager(t)

	_, err := networkstate.NewPrimaryCommitReporter(fixture.pool, announcingManager).ReportCommit(t.Context(), fixture.networkID)
	require.NoError(t, err)

	for index, announcedNetworkIDs := range controllers {
		select {
		case announced := <-announcedNetworkIDs:
			require.Equal(t, fixture.networkID, announced)
		case <-time.After(5 * time.Second):
			t.Fatalf("controller %d did not hear the announcement", index)
		}
	}
}

func TestABatchReadUnderAnotherHistoryIDStoresNoRelayedRevision(t *testing.T) {
	tests := []struct {
		name string
		// writes before the round whose store meets the new history id; with
		// more than one, the earlier rounds store a relayed revision first.
		writeRounds int
	}{
		{name: "no relayed revision stored yet", writeRounds: 1},
		{name: "a relayed revision stored before", writeRounds: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRelayTest(t)
			writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
			publisher := &failoverPublisher{
				pool:               fixture.pool,
				networkID:          fixture.networkID,
				failOverAfterBatch: test.writeRounds,
				failoverErrs:       make(chan error, 1),
			}
			relay := fixture.newRelay(fixture.pool, publisher)
			for range test.writeRounds {
				_, err := writer.createGroupWithServer(t.Context())
				require.NoError(t, err)
				relay.RunRound(t.Context())
			}
			require.NoError(t, <-publisher.failoverErrs)
			beforeFailover := decodeBatches(t, fixture.networkID, publisher.takeAll())
			storedBeforeFailover := beforeFailover[len(beforeFailover)-1].GetBaseRevision()

			stored := readStoredRelayedRevision(t, fixture)
			relay.RunRound(t.Context())

			require.Equal(t, storedBeforeFailover, stored, "a relayed revision of the old history id was stored under the new one")
			afterFailover := decodeBatches(t, fixture.networkID, publisher.takeAll())
			require.Len(t, afterFailover, 1)
			require.NotEqual(t, beforeFailover[0].GetHistoryId(), afterFailover[0].GetHistoryId())
			require.Equal(t, stored, afterFailover[0].GetBaseRevision(), "under the new history id the range is relayed again")
			require.Equal(t, beforeFailover[len(beforeFailover)-1].GetRevision(), afterFailover[0].GetRevision())
		})
	}
}

func TestHistoryIDIsTheSameInEverySessionTimeZone(t *testing.T) {
	fixture := newRelayTest(t)
	historyIDs := map[string]int64{}
	for _, timeZone := range []string{"UTC", "Pacific/Kiritimati", "America/Adak"} {
		var historyID int64
		err := pgx.BeginFunc(t.Context(), fixture.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `SELECT set_config('TimeZone', $1, true)`, timeZone); err != nil {
				return err
			}
			return tx.QueryRow(t.Context(), `SELECT network_state_history_id()`).Scan(&historyID)
		})
		require.NoError(t, err)
		historyIDs[timeZone] = historyID
	}

	require.Equal(t, historyIDs["UTC"], historyIDs["Pacific/Kiritimati"])
	require.Equal(t, historyIDs["UTC"], historyIDs["America/Adak"])
}

func TestABatchThatFailsToPublishIsRelayedAgainByTheNextRound(t *testing.T) {
	for _, test := range []struct {
		name      string
		oversized bool
		attempts  int
	}{
		{name: "batch fails", attempts: 1},
		{name: "gap batch fails", oversized: true, attempts: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRelayTest(t)
			_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
			require.NoError(t, err)
			publisher := &failingPublisher{oversized: test.oversized}
			relay := fixture.newRelay(fixture.pool, publisher)

			relay.RunRound(t.Context())

			require.Equal(t, test.attempts, publisher.attempts)
			require.Zero(t, readStoredRelayedRevision(t, fixture))
			fixture.relay.RunRound(t.Context())
			fixture.applyMessages(t, fixture.publisher.takeAll())
			fixture.requireCopyEqualsSnapshot(t, "after the round that published")
		})
	}
}

func TestOversizedBatchMakesClientsReloadThenNormalBatchesResume(t *testing.T) {
	fixture := newRelayTest(t)
	manager, connection := connectNATSManager(t)
	subscription, err := connection.SubscribeSync(networkstate.BuildBatchSubject(fixture.networkID))
	require.NoError(t, err)
	relay := fixture.newRelay(fixture.pool, manager)
	serverID, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	_, err = fixture.pool.Exec(t.Context(),
		`UPDATE servers SET properties = jsonb_build_object('large', repeat('x', $2::integer)) WHERE id = $1`,
		serverID, connection.MaxPayload())
	require.NoError(t, err)

	relay.RunRound(t.Context())

	message, err := subscription.NextMsg(5 * time.Second)
	require.NoError(t, err)
	var gap pb.StateBatch
	require.NoError(t, proto.Unmarshal(message.Data, &gap))
	state, err := fixture.loader.Load(t.Context(), fixture.networkID)
	require.NoError(t, err)
	require.True(t, proto.Equal(&gap, &pb.StateBatch{
		HistoryId: state.HistoryId, BaseRevision: state.Revision, Revision: state.Revision,
	}))
	require.Equal(t, state.Revision, readStoredRelayedRevision(t, fixture))
	fixture.requireNoRelayedChangesLeft(t, "after the gap batch")

	fixture.copy = loadReferenceCopy(state)
	_, err = fixture.pool.Exec(t.Context(), `UPDATE servers SET properties = '{}' WHERE id = $1`, serverID)
	require.NoError(t, err)
	relay.RunRound(t.Context())
	message, err = subscription.NextMsg(5 * time.Second)
	require.NoError(t, err)
	fixture.applyMessages(t, []publishedMessage{{subject: message.Subject, data: message.Data}})
	fixture.requireCopyEqualsSnapshot(t, "after the first normal batch")
}

func TestTwoRelaysThatBothOwnANetworkNeverMoveItsRelayedRevisionBack(t *testing.T) {
	fixture := newRelayTest(t)
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	publisher := &formerOwnerPublisher{pool: fixture.pool, networkID: fixture.networkID, storeErrs: make(chan error, 1)}
	relay := fixture.newRelay(fixture.pool, publisher)

	relay.RunRound(t.Context())

	require.NoError(t, <-publisher.storeErrs)
	batches := decodeBatches(t, fixture.networkID, publisher.takeAll())
	require.Len(t, batches, 1)
	formerOwnersRevision := batches[0].GetRevision() + 1
	require.Equal(t, formerOwnersRevision, readStoredRelayedRevision(t, fixture))
}

func TestARoundReadsItsRowsAtTheRevisionItRelays(t *testing.T) {
	fixture := newRelayTest(t)
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	database := &writeDuringReadDatabase{Pool: fixture.pool, networkID: fixture.networkID}
	relay := fixture.newRelay(database, fixture.publisher)

	relay.RunRound(t.Context())

	require.True(t, database.wrote.Load(), "the round read no servers")
	batches := decodeBatches(t, fixture.networkID, fixture.publisher.takeAll())
	require.Len(t, batches, 1)
	require.Len(t, batches[0].GetServers(), 1)
	require.Equal(t, "AVAILABLE", batches[0].GetServers()[0].GetState(),
		"the batch holds a server row newer than its revision")
}

func TestRelayLoopRunsRoundsAtStartAndForOwnedNetworksAndPulsesOnItsTick(t *testing.T) {
	fixture := newRelayTest(t)
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	announcedNetworkIDs := make(chan pgtype.UUID, 1)
	roundTicks := make(chan time.Time)
	pulseTicks := make(chan time.Time)
	loopCtx, stopLoop := context.WithCancel(t.Context())
	defer stopLoop()
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		fixture.relay.RunOnTicks(loopCtx, announcedNetworkIDs, roundTicks, pulseTicks)
	}()

	firstBatch := waitForPublished(t, fixture.publisher, networkstate.BuildBatchSubject(fixture.networkID))
	waitForPublished(t, fixture.publisher, networkstate.BuildPulseSubject(fixture.networkID))
	_, err = writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	announcedNetworkIDs <- unownedNetworkID
	require.Never(t, func() bool { return len(fixture.publisher.takeAll()) > 0 }, 200*time.Millisecond, 10*time.Millisecond,
		"an announcement of a network no controller owns started a round")
	announcedNetworkIDs <- fixture.networkID
	announcedBatch := waitForPublished(t, fixture.publisher, networkstate.BuildBatchSubject(fixture.networkID))
	pulseTicks <- time.Now()
	pulseData := waitForPublished(t, fixture.publisher, networkstate.BuildPulseSubject(fixture.networkID))
	stopLoop()

	var first, announced pb.StateBatch
	require.NoError(t, proto.Unmarshal(firstBatch, &first))
	require.NoError(t, proto.Unmarshal(announcedBatch, &announced))
	var pulse pb.StatePulse
	require.NoError(t, proto.Unmarshal(pulseData, &pulse))
	require.Equal(t, first.GetRevision(), announced.GetBaseRevision(), "the announcement started the next round")
	require.Equal(t, announced.GetRevision(), pulse.GetRevision())
	select {
	case <-loopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop when its context ended")
	}
}

func TestRelayLoopRunsARoundOnARoundTickWithoutAnAnnouncement(t *testing.T) {
	fixture := newRelayTest(t)
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	// Buffered, so that a loop that never takes the tick fails the wait below
	// instead of blocking the send.
	roundTicks := make(chan time.Time, 1)
	loopCtx, stopLoop := context.WithCancel(t.Context())
	defer stopLoop()
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		fixture.relay.RunOnTicks(loopCtx, make(chan pgtype.UUID), roundTicks, make(chan time.Time))
	}()
	firstBatch := waitForPublished(t, fixture.publisher, networkstate.BuildBatchSubject(fixture.networkID))
	_, err = writer.createGroupWithServer(t.Context())
	require.NoError(t, err)

	roundTicks <- time.Now()
	timedBatch := waitForPublished(t, fixture.publisher, networkstate.BuildBatchSubject(fixture.networkID))
	stopLoop()
	select {
	case <-loopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop when its context ended")
	}

	var first, timed pb.StateBatch
	require.NoError(t, proto.Unmarshal(firstBatch, &first))
	require.NoError(t, proto.Unmarshal(timedBatch, &timed))
	require.Equal(t, first.GetRevision(), timed.GetBaseRevision())
	require.Greater(t, timed.GetRevision(), first.GetRevision())
}

func TestRelayLoopRunsALastRoundWithPulsesWhenItsContextEnds(t *testing.T) {
	fixture := newRelayTest(t)
	loopCtx, stopLoop := context.WithCancel(t.Context())
	defer stopLoop()
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		fixture.relay.RunOnTicks(loopCtx, make(chan pgtype.UUID), make(chan time.Time), make(chan time.Time))
	}()
	waitForPublished(t, fixture.publisher, networkstate.BuildPulseSubject(fixture.networkID))

	stopLoop()
	<-loopDone

	_, found := fixture.publisher.takeThrough(networkstate.BuildPulseSubject(fixture.networkID))
	require.True(t, found, "no pulse went out when the loop's context ended")
}
