package player

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
)

const (
	maxConnectCandidates = 3
	connectRetryDelay    = 500 * time.Millisecond
)

// ConnectOutcome is how a connect ended: either no server was available, so
// nothing was sent, or the proxy answered Result for the server ServerName.
type ConnectOutcome struct {
	NoServerAvailable bool
	Result            playerv2.ConnectResult
	// ServerName is the cloud name of the server the connect was last tried on.
	ServerName string
}

// ConnectDestination is the connectable servers a connect target resolved
// to, and how to pick among them. It is empty when the target has none.
type ConnectDestination struct {
	candidates    []connectCandidate
	selectionMode playerv2.ServerSelectionMode
}

type connectCandidate struct {
	serverID    string
	serverName  string
	playerCount int64
}

// Connector sends players of one network to servers through the proxy that
// holds them.
type Connector struct {
	networkID    string
	requester    ProxyRequester
	randomIndex  func(n int) int
	waitForRetry func(ctx context.Context, delay time.Duration) error
}

// NewConnector creates a connector for the network's players.
func NewConnector(networkID string, requester ProxyRequester) Connector {
	return Connector{
		networkID:    networkID,
		requester:    requester,
		randomIndex:  rand.IntN,
		waitForRetry: waitUnlessCanceled,
	}
}

// Connect sends the player to a server of destination, picked by its
// selection mode. The proxy only ever receives the server ID.
//
// A proxy answers SERVER_NOT_FOUND for a server it has not registered yet,
// typically one that just became available. Connect then tries another
// server, up to maxConnectCandidates, and finally waits connectRetryDelay and
// tries the last one once more. A single server gets only that last retry. An
// error means a request got no valid reply, or ctx ended before a request or
// during the wait.
func (c Connector) Connect(ctx context.Context, playerID string, destination ConnectDestination) (ConnectOutcome, error) {
	if len(destination.candidates) == 0 {
		outcome := ConnectOutcome{NoServerAvailable: true}
		return outcome, nil
	}

	candidate, result, err := c.sendUntilKnown(ctx, playerID, destination)
	if err != nil {
		return ConnectOutcome{}, err
	}
	if result == playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND {
		result, err = c.resendAfterDelay(ctx, playerID, candidate)
		if err != nil {
			return ConnectOutcome{}, err
		}
	}

	outcome := ConnectOutcome{Result: result, ServerName: candidate.serverName}
	return outcome, nil
}

// sendUntilKnown sends the player to candidates picked by selection mode
// until the proxy knows one or maxConnectCandidates were tried. It returns
// the last candidate tried.
func (c Connector) sendUntilKnown(
	ctx context.Context,
	playerID string,
	destination ConnectDestination,
) (connectCandidate, playerv2.ConnectResult, error) {
	remaining := slices.Clone(destination.candidates)
	var candidate connectCandidate
	result := playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND
	for attempt := 0; attempt < maxConnectCandidates; attempt++ {
		if len(remaining) == 0 {
			break
		}
		err := ctx.Err()
		if err != nil {
			return connectCandidate{}, playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED, err
		}

		randomIndex := c.randomIndex(len(remaining))
		candidate = selectConnectCandidate(remaining, destination.selectionMode, randomIndex)
		result, err = c.sendConnectRequest(ctx, playerID, candidate.serverID)
		if err != nil {
			return connectCandidate{}, playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED, err
		}
		if result != playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND {
			return candidate, result, nil
		}

		remaining = removeCandidate(remaining, candidate)
	}
	return candidate, result, nil
}

func (c Connector) resendAfterDelay(
	ctx context.Context,
	playerID string,
	candidate connectCandidate,
) (playerv2.ConnectResult, error) {
	err := c.waitForRetry(ctx, connectRetryDelay)
	if err != nil {
		return playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED, err
	}
	return c.sendConnectRequest(ctx, playerID, candidate.serverID)
}

func (c Connector) sendConnectRequest(ctx context.Context, playerID string, serverID string) (playerv2.ConnectResult, error) {
	subject := fmt.Sprintf("%s.player.%s.connect", c.networkID, playerID)
	request := &playerv2.ConnectPlayerRequest{
		PlayerId: playerID,
		ServerId: serverID,
	}
	var response playerv2.ConnectPlayerResponse
	err := RequestFromProxy(ctx, c.requester, subject, request, &response)
	if err != nil {
		return playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED, err
	}
	return response.GetResult(), nil
}

// selectConnectCandidate picks a candidate by selectionMode. FIRST picks the
// first candidate, which is the lowest numerical ID. Random and unspecified
// modes pick candidates[randomIndex]; the other modes ignore it. Ties keep
// the earlier candidate.
func selectConnectCandidate(
	candidates []connectCandidate,
	selectionMode playerv2.ServerSelectionMode,
	randomIndex int,
) connectCandidate {
	switch selectionMode {
	case playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS:
		return selectFewestPlayers(candidates)
	case playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS:
		return selectMostPlayers(candidates)
	case playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_FIRST:
		return candidates[0]
	default:
		return candidates[randomIndex]
	}
}

func selectFewestPlayers(candidates []connectCandidate) connectCandidate {
	selected := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.playerCount < selected.playerCount {
			selected = candidate
		}
	}
	return selected
}

func selectMostPlayers(candidates []connectCandidate) connectCandidate {
	selected := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.playerCount > selected.playerCount {
			selected = candidate
		}
	}
	return selected
}

// removeCandidate deletes removed from candidates in place and returns the
// shortened slice.
func removeCandidate(candidates []connectCandidate, removed connectCandidate) []connectCandidate {
	return slices.DeleteFunc(candidates, func(candidate connectCandidate) bool {
		return candidate.serverID == removed.serverID
	})
}

// waitUnlessCanceled waits delay, or returns ctx's error once ctx ends.
func waitUnlessCanceled(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
