package networkstate

import (
	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

// ownedNetwork is a network this controller owns, as a round read it.
type ownedNetwork struct {
	NetworkID       pgtype.UUID
	CopyMode        pb.StateCopyMode
	HeadRevision    uint64
	RelayedRevision uint64
}

func (n ownedNetwork) hasUnrelayedChanges() bool {
	return n.HeadRevision > n.RelayedRevision
}

// roundStep is what one round does for one owned network, in this order:
// read the network whole, send its batch, store its relayed revision, send
// its pulse.
type roundStep struct {
	network               ownedNetwork
	readsNetwork          bool
	sendsBatch            bool
	storesRelayedRevision bool
	sendsPulse            bool
}

// planRoundSteps decides what a round does for each owned network. A network
// gets a pulse in every round that pulses every network, and also right after
// the round that finds it newly owned or in another copy mode than its last
// pulse stated, so that its clients need not wait for the next pulse tick. A
// network is read whole when its clients keep copies and it has a batch or a
// pulse to send.
func planRoundSteps(
	ownedNetworks []ownedNetwork,
	pulsedCopyModes map[[16]byte]pb.StateCopyMode,
	pulsesEveryNetwork bool,
) []roundStep {
	steps := make([]roundStep, 0, len(ownedNetworks))
	for _, network := range ownedNetworks {
		pulsedCopyMode, known := pulsedCopyModes[network.NetworkID.Bytes]
		sendsPulse := pulsesEveryNetwork || !known || pulsedCopyMode != network.CopyMode
		// A network without copies has its range stored as relayed without a
		// batch: its clients dropped their copies on the pulse that stated the
		// mode, and a client that missed that pulse gets a later pulse ahead of
		// its copy and reloads.
		storesRelayedRevision := network.hasUnrelayedChanges()
		sendsBatch := storesRelayedRevision && keepsCopies(network.CopyMode)
		steps = append(steps, roundStep{
			network:               network,
			readsNetwork:          sendsBatch || (keepsCopies(network.CopyMode) && sendsPulse),
			sendsBatch:            sendsBatch,
			storesRelayedRevision: storesRelayedRevision,
			sendsPulse:            sendsPulse,
		})
	}
	return steps
}

// keepsCopies reports whether clients keep a copy in copyMode. Every network
// starts in mode off, so that mode must cost close to nothing: the relay reads
// no rows of such a network.
func keepsCopies(copyMode pb.StateCopyMode) bool {
	return copyMode == pb.StateCopyMode_STATE_COPY_MODE_SYNC ||
		copyMode == pb.StateCopyMode_STATE_COPY_MODE_ANSWER
}

func parseStoredCopyMode(storedCopyMode string) pb.StateCopyMode {
	switch storedCopyMode {
	case "sync":
		return pb.StateCopyMode_STATE_COPY_MODE_SYNC
	case "answer":
		return pb.StateCopyMode_STATE_COPY_MODE_ANSWER
	default:
		return pb.StateCopyMode_STATE_COPY_MODE_OFF
	}
}
