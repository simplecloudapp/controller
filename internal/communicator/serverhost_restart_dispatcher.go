package communicator

import (
	"context"
	"controller-v2/internal/serverhost"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"sync"
	"time"

	natsgo "github.com/nats-io/nats.go"
)

const serverhostRestartRequestTimeout = 10 * time.Second

// ServerhostRestartDispatcher asks serverhosts over NATS to restart
// themselves. It implements serverhost.RestartDispatcher.
type ServerhostRestartDispatcher struct {
	natsRequester  natsRequester
	requestTimeout time.Duration
}

// NewServerhostRestartDispatcher creates a dispatcher for serverhost restart
// requests.
func NewServerhostRestartDispatcher(natsRequester natsRequester) *ServerhostRestartDispatcher {
	return &ServerhostRestartDispatcher{
		natsRequester:  natsRequester,
		requestTimeout: serverhostRestartRequestTimeout,
	}
}

// DispatchRestarts sends one empty restart request to each serverhost in
// parallel and returns their outcomes in serverhostIDs order. A serverhost
// acknowledges as soon as it receives the request, before it decides whether
// to restart, so an acknowledgment does not mean that it restarts.
func (d *ServerhostRestartDispatcher) DispatchRestarts(
	ctx context.Context,
	networkID string,
	serverhostIDs []string,
) []serverhost.RestartOutcome {
	outcomes := make([]serverhost.RestartOutcome, len(serverhostIDs))

	var waitGroup sync.WaitGroup
	for i, serverhostID := range serverhostIDs {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			outcomes[i] = d.sendRestartRequest(ctx, networkID, serverhostID)
		}()
	}

	waitGroup.Wait()
	return outcomes
}

func (d *ServerhostRestartDispatcher) sendRestartRequest(
	ctx context.Context,
	networkID string,
	serverhostID string,
) serverhost.RestartOutcome {
	subject := serverhostRestartSubject(networkID, serverhostID)

	event := wideevent.New("serverhost_restart_request")
	event.Operation = "restart_serverhost"
	event.NetworkID = networkID
	event.ServerhostID = serverhostID
	event.Subject = subject
	defer wideevent.Emit(event)

	if err := d.request(ctx, subject); err != nil {
		errorType, message := serverhostRestartFailure(err)
		event.SetError(errorType, err.Error())
		return serverhost.RestartOutcome{ErrorMessage: message}
	}

	event.SetSuccess()
	return serverhost.RestartOutcome{Acknowledged: true}
}

func serverhostRestartSubject(networkID string, serverhostID string) string {
	return fmt.Sprintf("%s.serverhost.%s.restart", networkID, serverhostID)
}

// serverhostRestartFailure returns the wide event error type and the
// caller-facing message for a failed restart request.
func serverhostRestartFailure(err error) (errorType string, message string) {
	switch {
	case errors.Is(err, natsgo.ErrNoResponders):
		return "nats_no_responders", "serverhost is not connected or does not support restarts"
	case errors.Is(err, natsgo.ErrTimeout):
		return "nats_timeout", "serverhost did not respond"
	default:
		return "nats_request_failed", "failed to send restart request to serverhost"
	}
}

// request sends an empty request on subject and waits for the reply, which
// carries no data either.
func (d *ServerhostRestartDispatcher) request(ctx context.Context, subject string) error {
	parentCtx := normalizeContext(ctx)
	requestCtx, cancel := context.WithTimeout(parentCtx, d.requestTimeout)
	defer cancel()

	_, err := d.natsRequester.RequestWithContext(requestCtx, subject, nil)
	if isDispatcherRequestTimeout(parentCtx, requestCtx, err) {
		return natsgo.ErrTimeout
	}
	return err
}
