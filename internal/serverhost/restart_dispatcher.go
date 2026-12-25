package serverhost

import "context"

// RestartDispatcher asks serverhosts to restart themselves.
type RestartDispatcher interface {
	// DispatchRestarts returns, in serverhostIDs order, whether each
	// serverhost acknowledged the request.
	DispatchRestarts(ctx context.Context, networkID string, serverhostIDs []string) []RestartOutcome
}

// RestartOutcome is how one serverhost answered a restart request.
type RestartOutcome struct {
	Acknowledged bool
	// ErrorMessage says why the serverhost did not acknowledge; it is empty
	// when it did.
	ErrorMessage string
}
