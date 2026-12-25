package communicator

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"controller-v2/internal/logger"
	"controller-v2/internal/serverhost"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// fakeRestartRequester answers each restart request by the subject's
// serverhost and records what it was sent.
type fakeRestartRequester struct {
	// answers maps a subject to the error its request fails with, or to
	// errWaitForDeadline; subjects without an entry are acknowledged.
	answers map[string]error

	mu       sync.Mutex
	subjects []string
	payloads [][]byte
}

// errWaitForDeadline makes a fake request wait until its context ends.
var errWaitForDeadline = errors.New("wait for the request deadline")

func (f *fakeRestartRequester) RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	f.mu.Lock()
	f.subjects = append(f.subjects, subject)
	f.payloads = append(f.payloads, data)
	f.mu.Unlock()

	switch err := f.answers[subject]; {
	case errors.Is(err, errWaitForDeadline):
		<-ctx.Done()
		return nil, ctx.Err()
	case err != nil:
		return nil, err
	default:
		return &natsgo.Msg{Subject: subject}, nil
	}
}

func TestServerhostRestartDispatcherReportsEachOutcomeInOrder(t *testing.T) {
	// logger.Get initializes the shared logger without synchronization, so
	// initialize it before the dispatcher's goroutines emit their events.
	logger.Get()
	requester := &fakeRestartRequester{answers: map[string]error{
		"network-a.serverhost.host-b.restart": natsgo.ErrNoResponders,
		"network-a.serverhost.host-c.restart": errWaitForDeadline,
		"network-a.serverhost.host-d.restart": natsgo.ErrConnectionClosed,
	}}
	dispatcher := NewServerhostRestartDispatcher(requester)
	dispatcher.requestTimeout = 20 * time.Millisecond

	outcomes := dispatcher.DispatchRestarts(t.Context(), "network-a", []string{"host-a", "host-b", "host-c", "host-d"})

	require.Equal(t, []serverhost.RestartOutcome{
		{Acknowledged: true},
		{ErrorMessage: "serverhost is not connected or does not support restarts"},
		{ErrorMessage: "serverhost did not respond"},
		{ErrorMessage: "failed to send restart request to serverhost"},
	}, outcomes)
	require.ElementsMatch(t, []string{
		"network-a.serverhost.host-a.restart",
		"network-a.serverhost.host-b.restart",
		"network-a.serverhost.host-c.restart",
		"network-a.serverhost.host-d.restart",
	}, requester.subjects)
	for _, payload := range requester.payloads {
		require.Empty(t, payload, "a restart request carries no data")
	}
}

func TestServerhostRestartDispatcherDoesNotReportCanceledRequestsAsTimeouts(t *testing.T) {
	requester := &fakeRestartRequester{answers: map[string]error{
		"network-a.serverhost.host-a.restart": errWaitForDeadline,
	}}
	dispatcher := NewServerhostRestartDispatcher(requester)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	outcomes := dispatcher.DispatchRestarts(ctx, "network-a", []string{"host-a"})

	require.Equal(t, []serverhost.RestartOutcome{
		{ErrorMessage: "failed to send restart request to serverhost"},
	}, outcomes)
}
