package communicator

import (
	"context"
	"sync"
	"testing"
	"time"

	natsgo "github.com/nats-io/nats.go"
)

type fakeStopNATSRequester struct {
	mu       sync.Mutex
	subjects []string
	calledCh chan struct{}
	once     sync.Once
}

func newFakeStopNATSRequester() *fakeStopNATSRequester {
	return &fakeStopNATSRequester{
		calledCh: make(chan struct{}),
	}
}

func (f *fakeStopNATSRequester) RequestWithContext(_ context.Context, subject string, _ []byte) (*natsgo.Msg, error) {
	f.mu.Lock()
	f.subjects = append(f.subjects, subject)
	f.mu.Unlock()

	f.once.Do(func() {
		close(f.calledCh)
	})

	return nil, natsgo.ErrTimeout
}

func TestStopRequestDispatcher_IgnoresEmptyInputs(t *testing.T) {
	requester := newFakeStopNATSRequester()
	dispatcher := NewStopRequestDispatcher(requester, NewInFlightTracker(10))

	dispatcher.DispatchStopRequests(context.Background(), "", []string{"server-a"})
	dispatcher.DispatchStopRequests(context.Background(), "network-a", nil)
	dispatcher.DispatchStopRequests(context.Background(), "network-a", []string{})

	select {
	case <-requester.calledCh:
		t.Fatal("did not expect any request calls")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestStopRequestDispatcher_NormalizesServerIDs(t *testing.T) {
	requester := newFakeStopNATSRequester()
	dispatcher := NewStopRequestDispatcher(requester, NewInFlightTracker(10))

	dispatcher.DispatchStopRequests(context.Background(), "network-a", []string{"server-a", "", "server-a", "server-b"})

	select {
	case <-requester.calledCh:
	case <-time.After(1 * time.Second):
		t.Fatal("expected stop requests to be dispatched")
	}

	deadline := time.After(1 * time.Second)
	for {
		requester.mu.Lock()
		callCount := len(requester.subjects)
		requester.mu.Unlock()
		if callCount == 2 {
			return
		}

		select {
		case <-deadline:
			t.Fatalf("expected exactly 2 request calls, got %d", callCount)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}
