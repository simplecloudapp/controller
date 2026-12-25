package networkstate

import (
	"fmt"
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	offMode    = pb.StateCopyMode_STATE_COPY_MODE_OFF
	syncMode   = pb.StateCopyMode_STATE_COPY_MODE_SYNC
	answerMode = pb.StateCopyMode_STATE_COPY_MODE_ANSWER
)

var (
	networkA = makeTestUUID(0xa0)
	networkB = makeTestUUID(0xb0)
	networkC = makeTestUUID(0xc0)
)

func makeTestUUID(last byte) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte{15: last}, Valid: true}
}

type lastPulse int

const (
	neverPulsed lastPulse = iota
	pulsedSameMode
	pulsedOtherMode
)

func (p lastPulse) String() string {
	return [...]string{"never pulsed", "pulsed same mode", "pulsed other mode"}[p]
}

func TestPlanRoundStepsDecidesEachStepFromTheModeTheUnrelayedChangesAndTheLastPulse(t *testing.T) {
	const (
		unrelayed, quiet          = true, false
		everyNetwork, whereNeeded = true, false
		reads, skipsRead          = true, false
		batch, noBatch            = true, false
		stores, noStore           = true, false
		pulses, noPulse           = true, false
	)
	tests := []struct {
		copyMode           pb.StateCopyMode
		hasUnrelayed       bool
		pulsesEveryNetwork bool
		lastPulse          lastPulse
		wantReads          bool
		wantBatch          bool
		wantStore          bool
		wantPulse          bool
	}{
		{offMode, quiet, whereNeeded, neverPulsed, skipsRead, noBatch, noStore, pulses},
		{offMode, quiet, whereNeeded, pulsedSameMode, skipsRead, noBatch, noStore, noPulse},
		{offMode, quiet, whereNeeded, pulsedOtherMode, skipsRead, noBatch, noStore, pulses},
		{offMode, quiet, everyNetwork, neverPulsed, skipsRead, noBatch, noStore, pulses},
		{offMode, quiet, everyNetwork, pulsedSameMode, skipsRead, noBatch, noStore, pulses},
		{offMode, quiet, everyNetwork, pulsedOtherMode, skipsRead, noBatch, noStore, pulses},
		{offMode, unrelayed, whereNeeded, neverPulsed, skipsRead, noBatch, stores, pulses},
		{offMode, unrelayed, whereNeeded, pulsedSameMode, skipsRead, noBatch, stores, noPulse},
		{offMode, unrelayed, whereNeeded, pulsedOtherMode, skipsRead, noBatch, stores, pulses},
		{offMode, unrelayed, everyNetwork, neverPulsed, skipsRead, noBatch, stores, pulses},
		{offMode, unrelayed, everyNetwork, pulsedSameMode, skipsRead, noBatch, stores, pulses},
		{offMode, unrelayed, everyNetwork, pulsedOtherMode, skipsRead, noBatch, stores, pulses},
		{syncMode, quiet, whereNeeded, neverPulsed, reads, noBatch, noStore, pulses},
		{syncMode, quiet, whereNeeded, pulsedSameMode, skipsRead, noBatch, noStore, noPulse},
		{syncMode, quiet, whereNeeded, pulsedOtherMode, reads, noBatch, noStore, pulses},
		{syncMode, quiet, everyNetwork, neverPulsed, reads, noBatch, noStore, pulses},
		{syncMode, quiet, everyNetwork, pulsedSameMode, reads, noBatch, noStore, pulses},
		{syncMode, quiet, everyNetwork, pulsedOtherMode, reads, noBatch, noStore, pulses},
		{syncMode, unrelayed, whereNeeded, neverPulsed, reads, batch, stores, pulses},
		{syncMode, unrelayed, whereNeeded, pulsedSameMode, reads, batch, stores, noPulse},
		{syncMode, unrelayed, whereNeeded, pulsedOtherMode, reads, batch, stores, pulses},
		{syncMode, unrelayed, everyNetwork, neverPulsed, reads, batch, stores, pulses},
		{syncMode, unrelayed, everyNetwork, pulsedSameMode, reads, batch, stores, pulses},
		{syncMode, unrelayed, everyNetwork, pulsedOtherMode, reads, batch, stores, pulses},
		{answerMode, quiet, whereNeeded, neverPulsed, reads, noBatch, noStore, pulses},
		{answerMode, quiet, whereNeeded, pulsedSameMode, skipsRead, noBatch, noStore, noPulse},
		{answerMode, quiet, whereNeeded, pulsedOtherMode, reads, noBatch, noStore, pulses},
		{answerMode, quiet, everyNetwork, neverPulsed, reads, noBatch, noStore, pulses},
		{answerMode, quiet, everyNetwork, pulsedSameMode, reads, noBatch, noStore, pulses},
		{answerMode, quiet, everyNetwork, pulsedOtherMode, reads, noBatch, noStore, pulses},
		{answerMode, unrelayed, whereNeeded, neverPulsed, reads, batch, stores, pulses},
		{answerMode, unrelayed, whereNeeded, pulsedSameMode, reads, batch, stores, noPulse},
		{answerMode, unrelayed, whereNeeded, pulsedOtherMode, reads, batch, stores, pulses},
		{answerMode, unrelayed, everyNetwork, neverPulsed, reads, batch, stores, pulses},
		{answerMode, unrelayed, everyNetwork, pulsedSameMode, reads, batch, stores, pulses},
		{answerMode, unrelayed, everyNetwork, pulsedOtherMode, reads, batch, stores, pulses},
	}
	for _, test := range tests {
		name := fmt.Sprintf("%s unrelayed=%t pulsesEveryNetwork=%t %s", test.copyMode, test.hasUnrelayed, test.pulsesEveryNetwork, test.lastPulse)
		t.Run(name, func(t *testing.T) {
			network := ownedNetwork{NetworkID: networkA, CopyMode: test.copyMode, HeadRevision: 7, RelayedRevision: 7}
			if test.hasUnrelayed {
				network.HeadRevision = 9
			}
			pulsedCopyModes := map[[16]byte]pb.StateCopyMode{}
			switch test.lastPulse {
			case neverPulsed:
			case pulsedSameMode:
				pulsedCopyModes[networkA.Bytes] = test.copyMode
			case pulsedOtherMode:
				pulsedCopyModes[networkA.Bytes] = pickOtherCopyMode(test.copyMode)
			}

			steps := planRoundSteps([]ownedNetwork{network}, pulsedCopyModes, test.pulsesEveryNetwork)

			require.Equal(t, []roundStep{{
				network:               network,
				readsNetwork:          test.wantReads,
				sendsBatch:            test.wantBatch,
				storesRelayedRevision: test.wantStore,
				sendsPulse:            test.wantPulse,
			}}, steps)
		})
	}
}

func pickOtherCopyMode(copyMode pb.StateCopyMode) pb.StateCopyMode {
	if copyMode == syncMode {
		return answerMode
	}
	return syncMode
}

func TestPlanRoundStepsDecidesForEachNetworkOnItsOwn(t *testing.T) {
	pulsedNetwork := ownedNetwork{NetworkID: networkA, CopyMode: syncMode, HeadRevision: 3, RelayedRevision: 3}
	newlyOwnedNetwork := ownedNetwork{NetworkID: networkB, CopyMode: syncMode, HeadRevision: 5, RelayedRevision: 5}
	pulsedCopyModes := map[[16]byte]pb.StateCopyMode{networkA.Bytes: syncMode, networkC.Bytes: syncMode}

	steps := planRoundSteps([]ownedNetwork{pulsedNetwork, newlyOwnedNetwork}, pulsedCopyModes, pulseWhereNeeded)

	require.Equal(t, []roundStep{
		{network: pulsedNetwork},
		{network: newlyOwnedNetwork, readsNetwork: true, sendsPulse: true},
	}, steps)
}

func TestParseStoredCopyModeTreatsAnUnknownModeAsOff(t *testing.T) {
	require.Equal(t, syncMode, parseStoredCopyMode("sync"))
	require.Equal(t, answerMode, parseStoredCopyMode("answer"))
	require.Equal(t, offMode, parseStoredCopyMode("off"))
	require.Equal(t, offMode, parseStoredCopyMode("later"))
}
