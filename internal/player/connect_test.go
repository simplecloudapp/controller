package player

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

const (
	connectSuccess        = playerv2.ConnectResult_CONNECT_RESULT_SUCCESS
	connectServerNotFound = playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND
	connectFailed         = playerv2.ConnectResult_CONNECT_RESULT_FAILED
)

// fakeProxy answers connect requests with results by server ID, one per
// request in order; the last result repeats. It records what it received.
type fakeProxy struct {
	results map[string][]playerv2.ConnectResult
	err     error

	subjects []string
	requests []*playerv2.ConnectPlayerRequest
}

func (p *fakeProxy) RequestWithContext(_ context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	var request playerv2.ConnectPlayerRequest
	err := proto.Unmarshal(data, &request)
	if err != nil {
		return nil, err
	}
	p.subjects = append(p.subjects, subject)
	p.requests = append(p.requests, &request)
	if p.err != nil {
		return nil, p.err
	}

	result := p.nextResult(request.GetServerId())
	response := &playerv2.ConnectPlayerResponse{Result: result}
	responseData, err := proto.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &natsgo.Msg{Data: responseData}, nil
}

func (p *fakeProxy) nextResult(serverID string) playerv2.ConnectResult {
	results := p.results[serverID]
	if len(results) == 0 {
		return playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED
	}
	result := results[0]
	if len(results) > 1 {
		p.results[serverID] = results[1:]
	}
	return result
}

func (p *fakeProxy) sentServerIDs() []string {
	serverIDs := make([]string, 0, len(p.requests))
	for _, request := range p.requests {
		serverIDs = append(serverIDs, request.GetServerId())
	}
	return serverIDs
}

// recordedWait is a retry wait and how many requests were sent before it.
type recordedWait struct {
	delay          time.Duration
	requestsBefore int
}

// retryWaitRecorder records retry waits instead of sleeping.
type retryWaitRecorder struct {
	proxy *fakeProxy
	waits []recordedWait
}

func (r *retryWaitRecorder) wait(_ context.Context, delay time.Duration) error {
	wait := recordedWait{delay: delay, requestsBefore: len(r.proxy.requests)}
	r.waits = append(r.waits, wait)
	return nil
}

// newTestConnector returns a connector that picks the first candidate in
// random mode and records its retry waits instead of sleeping.
func newTestConnector(proxy *fakeProxy) (Connector, *retryWaitRecorder) {
	recorder := &retryWaitRecorder{proxy: proxy}
	connector := NewConnector("network-id", proxy)
	connector.randomIndex = func(int) int { return 0 }
	connector.waitForRetry = recorder.wait
	return connector, recorder
}

func testCandidates(serverIDs ...string) []connectCandidate {
	candidates := make([]connectCandidate, 0, len(serverIDs))
	for _, serverID := range serverIDs {
		candidate := connectCandidate{serverID: serverID, serverName: "name-" + serverID}
		candidates = append(candidates, candidate)
	}
	return candidates
}

// assertRetryWaits checks that the connector waited connectRetryDelay exactly
// once, after waitAfterRequest requests, or never when waitAfterRequest is 0.
func assertRetryWaits(t *testing.T, recorder *retryWaitRecorder, waitAfterRequest int) {
	t.Helper()

	var want []recordedWait
	if waitAfterRequest > 0 {
		wait := recordedWait{delay: connectRetryDelay, requestsBefore: waitAfterRequest}
		want = append(want, wait)
	}
	if !slices.Equal(recorder.waits, want) {
		t.Fatalf("waits = %+v, want %+v", recorder.waits, want)
	}
}

func TestConnectorSendsOnlyTheServerID(t *testing.T) {
	t.Parallel()

	proxy := &fakeProxy{results: map[string][]playerv2.ConnectResult{"a": {connectSuccess}}}
	connector, _ := newTestConnector(proxy)
	destination := ConnectDestination{candidates: testCandidates("a")}

	_, err := connector.Connect(t.Context(), "player-id", destination)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}

	wantSubjects := []string{"network-id.player.player-id.connect"}
	if !slices.Equal(proxy.subjects, wantSubjects) {
		t.Fatalf("subjects = %v, want %v", proxy.subjects, wantSubjects)
	}
	wantRequest := &playerv2.ConnectPlayerRequest{PlayerId: "player-id", ServerId: "a"}
	if !proto.Equal(proxy.requests[0], wantRequest) {
		t.Fatalf("request = %v, want %v", proxy.requests[0], wantRequest)
	}
}

func TestConnectorWithoutCandidatesSendsNothing(t *testing.T) {
	t.Parallel()

	proxy := &fakeProxy{}
	connector, _ := newTestConnector(proxy)

	outcome, err := connector.Connect(t.Context(), "player-id", ConnectDestination{})
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	wantOutcome := ConnectOutcome{NoServerAvailable: true}
	if outcome != wantOutcome {
		t.Fatalf("outcome = %+v, want %+v", outcome, wantOutcome)
	}
	if len(proxy.requests) != 0 {
		t.Fatalf("sent %d requests, want none", len(proxy.requests))
	}
}

func TestConnectorRetries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		candidates       []connectCandidate
		selectionMode    playerv2.ServerSelectionMode
		results          map[string][]playerv2.ConnectResult
		wantSent         []string
		waitAfterRequest int
		wantOutcome      ConnectOutcome
	}{
		{
			name:        "success is not retried",
			candidates:  testCandidates("a"),
			results:     map[string][]playerv2.ConnectResult{"a": {connectSuccess}},
			wantSent:    []string{"a"},
			wantOutcome: ConnectOutcome{Result: connectSuccess, ServerName: "name-a"},
		},
		{
			name:        "other results are not retried",
			candidates:  testCandidates("a"),
			results:     map[string][]playerv2.ConnectResult{"a": {connectFailed}},
			wantSent:    []string{"a"},
			wantOutcome: ConnectOutcome{Result: connectFailed, ServerName: "name-a"},
		},
		{
			name:             "server the proxy does not know is retried once",
			candidates:       testCandidates("a"),
			results:          map[string][]playerv2.ConnectResult{"a": {connectServerNotFound, connectSuccess}},
			wantSent:         []string{"a", "a"},
			waitAfterRequest: 1,
			wantOutcome:      ConnectOutcome{Result: connectSuccess, ServerName: "name-a"},
		},
		{
			name:             "retry gives up",
			candidates:       testCandidates("a"),
			results:          map[string][]playerv2.ConnectResult{"a": {connectServerNotFound}},
			wantSent:         []string{"a", "a"},
			waitAfterRequest: 1,
			wantOutcome:      ConnectOutcome{Result: connectServerNotFound, ServerName: "name-a"},
		},
		{
			name:        "tries another server the proxy knows",
			candidates:  testCandidates("a", "b", "c"),
			results:     map[string][]playerv2.ConnectResult{"a": {connectServerNotFound}, "b": {connectSuccess}},
			wantSent:    []string{"a", "b"},
			wantOutcome: ConnectOutcome{Result: connectSuccess, ServerName: "name-b"},
		},
		{
			name: "re-selects by player count after excluding a server",
			candidates: []connectCandidate{
				{serverID: "a", serverName: "name-a", playerCount: 1},
				{serverID: "b", serverName: "name-b", playerCount: 5},
				{serverID: "c", serverName: "name-c", playerCount: 3},
			},
			selectionMode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS,
			results:       map[string][]playerv2.ConnectResult{"a": {connectServerNotFound}, "c": {connectSuccess}},
			wantSent:      []string{"a", "c"},
			wantOutcome:   ConnectOutcome{Result: connectSuccess, ServerName: "name-c"},
		},
		{
			name:       "tries three servers, then the last once more after the delay",
			candidates: testCandidates("a", "b", "c", "d"),
			results: map[string][]playerv2.ConnectResult{
				"a": {connectServerNotFound},
				"b": {connectServerNotFound},
				"c": {connectServerNotFound},
				"d": {connectSuccess},
			},
			wantSent:         []string{"a", "b", "c", "c"},
			waitAfterRequest: 3,
			wantOutcome:      ConnectOutcome{Result: connectServerNotFound, ServerName: "name-c"},
		},
		{
			name:       "last remaining group server is retried once",
			candidates: testCandidates("a", "b"),
			results: map[string][]playerv2.ConnectResult{
				"a": {connectServerNotFound},
				"b": {connectServerNotFound, connectSuccess},
			},
			wantSent:         []string{"a", "b", "b"},
			waitAfterRequest: 2,
			wantOutcome:      ConnectOutcome{Result: connectSuccess, ServerName: "name-b"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			proxy := &fakeProxy{results: test.results}
			connector, recorder := newTestConnector(proxy)
			destination := ConnectDestination{candidates: test.candidates, selectionMode: test.selectionMode}
			givenCandidates := slices.Clone(test.candidates)

			outcome, err := connector.Connect(t.Context(), "player-id", destination)
			if err != nil {
				t.Fatalf("Connect() error = %v", err)
			}
			if outcome != test.wantOutcome {
				t.Fatalf("outcome = %+v, want %+v", outcome, test.wantOutcome)
			}
			sent := proxy.sentServerIDs()
			if !slices.Equal(sent, test.wantSent) {
				t.Fatalf("sent = %v, want %v", sent, test.wantSent)
			}
			assertRetryWaits(t, recorder, test.waitAfterRequest)
			if !slices.Equal(destination.candidates, givenCandidates) {
				t.Fatalf("candidates = %v, want them unchanged: %v", destination.candidates, givenCandidates)
			}
		})
	}
}

func TestConnectorDoesNotRetryRequestErrors(t *testing.T) {
	t.Parallel()

	proxy := &fakeProxy{err: natsgo.ErrNoResponders}
	connector, recorder := newTestConnector(proxy)
	destination := ConnectDestination{candidates: testCandidates("a", "b")}

	_, err := connector.Connect(t.Context(), "player-id", destination)
	if !errors.Is(err, natsgo.ErrNoResponders) {
		t.Fatalf("err = %v, want %v", err, natsgo.ErrNoResponders)
	}
	if len(proxy.requests) != 1 {
		t.Fatalf("sent %d requests, want 1", len(proxy.requests))
	}
	assertRetryWaits(t, recorder, 0)
}

func TestConnectorStopsWhenCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	proxy := &fakeProxy{}
	connector, _ := newTestConnector(proxy)
	destination := ConnectDestination{candidates: testCandidates("a")}

	_, err := connector.Connect(ctx, "player-id", destination)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if len(proxy.requests) != 0 {
		t.Fatalf("sent %d requests, want none", len(proxy.requests))
	}
}

func TestConnectorStopsWaitingForTheRetryWhenCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	proxy := &cancelingProxy{cancel: cancel}
	connector := NewConnector("network-id", proxy)
	destination := ConnectDestination{candidates: testCandidates("a")}

	_, err := connector.Connect(ctx, "player-id", destination)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if proxy.requests != 1 {
		t.Fatalf("sent %d requests, want 1", proxy.requests)
	}
}

// cancelingProxy answers SERVER_NOT_FOUND and cancels the connect's context.
type cancelingProxy struct {
	cancel   context.CancelFunc
	requests int
}

func (p *cancelingProxy) RequestWithContext(context.Context, string, []byte) (*natsgo.Msg, error) {
	p.requests++
	p.cancel()
	response := &playerv2.ConnectPlayerResponse{Result: connectServerNotFound}
	responseData, err := proto.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &natsgo.Msg{Data: responseData}, nil
}

func TestSelectConnectCandidate(t *testing.T) {
	t.Parallel()

	candidates := []connectCandidate{
		{serverID: "a", playerCount: 5},
		{serverID: "b", playerCount: 2},
		{serverID: "c", playerCount: 9},
		{serverID: "d", playerCount: 2},
	}
	tests := []struct {
		name        string
		mode        playerv2.ServerSelectionMode
		randomIndex int
		want        string
	}{
		{name: "random uses random index", mode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM, randomIndex: 2, want: "c"},
		{name: "unspecified is random", mode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_UNSPECIFIED, randomIndex: 3, want: "d"},
		{name: "min players keeps first on tie", mode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS, randomIndex: 2, want: "b"},
		{name: "max players", mode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS, randomIndex: 0, want: "c"},
		{name: "first", mode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_FIRST, randomIndex: 2, want: "a"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			selected := selectConnectCandidate(candidates, test.mode, test.randomIndex)
			if selected.serverID != test.want {
				t.Fatalf("selected = %q, want %q", selected.serverID, test.want)
			}
		})
	}
}
