//go:build integration

package networkstate_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"controller-v2/internal/networkstate"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

const faultyDeliverySteps = 150

func TestACopyThatFollowsTheRulesMatchesEveryPulseChecksumDespiteFaultyDeliveryAndOwnerChanges(t *testing.T) {
	fixture := newRelayTest(t)
	relays := []*networkstate.Relay{fixture.relay, fixture.newSecondControllersRelay(t)}
	// Odd steps run both relays and the owner change at once, even steps one
	// after the other; owner changes fall on both kinds.
	ownerAtStep := map[int]string{60: secondControllerID, 91: relayControllerID, 120: secondControllerID, 131: relayControllerID}
	random := rand.New(rand.NewPCG(23, 3))
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	delivery := &faultyDelivery{random: random}
	client := &ruleFollowingClient{loader: fixture.loader, networkID: fixture.networkID}

	for step := range faultyDeliverySteps {
		for range 1 + random.IntN(3) {
			require.NoError(t, writer.writeOnce(t.Context(), random))
		}
		owner, found := ownerAtStep[step]
		changeOwner := func() error {
			if !found {
				return nil
			}
			_, err := fixture.pool.Exec(t.Context(),
				`UPDATE mc_networks SET assigned_controller_id = $2 WHERE id = $1`, fixture.networkID, owner)
			return err
		}
		if step%2 == 0 {
			require.NoError(t, changeOwner())
			for _, relay := range relays {
				relay.RunRoundOnPulseTick(t.Context())
			}
		} else {
			var interleaved errgroup.Group
			interleaved.Go(changeOwner)
			for _, relay := range relays {
				interleaved.Go(func() error {
					relay.RunRoundOnPulseTick(t.Context())
					return nil
				})
			}
			require.NoError(t, interleaved.Wait())
		}
		for _, message := range delivery.deliver(fixture.publisher.takeAll()) {
			client.handle(t, message, fmt.Sprintf("step %d", step))
		}
	}
	for _, message := range delivery.deliverHeldBack() {
		client.handle(t, message, "held-back messages")
	}
	for _, relay := range relays {
		relay.RunRoundOnPulseTick(t.Context())
	}
	for _, message := range fixture.publisher.takeAll() {
		client.handle(t, message, "the last clean round")
	}

	require.Positive(t, client.loads-1, "no fault made the client load again")
	require.Positive(t, client.matchedChecksums, "no pulse checksum was compared")
	fixture.copy = client.copy
	fixture.requireCopyEqualsSnapshot(t, "after the last clean round")
}

// faultyDelivery drops, doubles, holds back and swaps messages, as a client
// may see them across reconnects and owner changes.
type faultyDelivery struct {
	random   *rand.Rand
	heldBack []publishedMessage
}

func (d *faultyDelivery) deliver(published []publishedMessage) []publishedMessage {
	arriving := d.heldBack
	d.heldBack = nil
	for _, message := range published {
		switch fault := d.random.IntN(20); {
		case fault < 2:
		case fault < 4:
			arriving = append(arriving, message, message)
		case fault < 6:
			d.heldBack = append(d.heldBack, message)
		default:
			arriving = append(arriving, message)
		}
	}
	for index := 1; index < len(arriving); index++ {
		if d.random.IntN(5) == 0 {
			arriving[index-1], arriving[index] = arriving[index], arriving[index-1]
		}
	}
	return arriving
}

func (d *faultyDelivery) deliverHeldBack() []publishedMessage {
	arriving := d.heldBack
	d.heldBack = nil
	return arriving
}

// ruleFollowingClient keeps a copy by the design's client rules for batches
// and pulses, leaving out copy modes and timing. A pulse checksum that differs
// from the copy at the pulse's revision fails the test, because the copy then
// holds something the database did not hold at that revision.
type ruleFollowingClient struct {
	loader           *networkstate.NetworkStateLoader
	networkID        pgtype.UUID
	copy             *referenceCopy
	loads            int
	matchedChecksums int
}

func (c *ruleFollowingClient) handle(t *testing.T, message publishedMessage, when string) {
	t.Helper()
	switch message.subject {
	case networkstate.BuildBatchSubject(c.networkID):
		batch := &pb.StateBatch{}
		require.NoError(t, proto.Unmarshal(message.data, batch))
		c.handleBatch(batch)
	case networkstate.BuildPulseSubject(c.networkID):
		pulse := &pb.StatePulse{}
		require.NoError(t, proto.Unmarshal(message.data, pulse))
		c.handlePulse(t, pulse, when)
	default:
		t.Fatalf("%s: unexpected subject %s", when, message.subject)
	}
}

func (c *ruleFollowingClient) handleBatch(batch *pb.StateBatch) {
	switch {
	case c.copy == nil:
	case batch.GetHistoryId() != c.copy.historyID, batch.GetBaseRevision() > c.copy.revision:
		c.copy = nil
	case batch.GetRevision() <= c.copy.revision:
	default:
		c.copy.applyItems(batch)
	}
}

func (c *ruleFollowingClient) handlePulse(t *testing.T, pulse *pb.StatePulse, when string) {
	t.Helper()
	switch {
	case c.copy == nil, pulse.GetHistoryId() != c.copy.historyID, pulse.GetRevision() > c.copy.revision:
		c.load(t)
	case pulse.GetRevision() == c.copy.revision && pulse.HasChecksum():
		require.Equal(t, pulse.GetChecksum(), c.copy.computeChecksum(),
			"%s: the copy at revision %d differs from the database", when, c.copy.revision)
		c.matchedChecksums++
	}
}

func (c *ruleFollowingClient) load(t *testing.T) {
	t.Helper()
	state, err := c.loader.Load(t.Context(), c.networkID)
	require.NoError(t, err)
	c.copy = loadReferenceCopy(state)
	c.loads++
}
