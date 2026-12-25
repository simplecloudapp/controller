package app

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"controller-v2/internal/logger"
)

// Leave runs alongside HTTP shutdown. If it times out, the leader removes
// this controller after its last heartbeat expires.
const leaveClusterTimeout = 5 * time.Second

type natsDrainer interface {
	Drain() error
}

type clusterLeaver interface {
	LeaveCluster(ctx context.Context) error
}

// WaitForShutdown cancels and joins controller work, leaves the cluster, waits
// for HTTP requests to finish, and then drains NATS.
func WaitForShutdown(
	cancel context.CancelFunc,
	workDone <-chan struct{},
	httpDone <-chan struct{},
	leaver clusterLeaver,
	natsManager natsDrainer,
) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)
	waitForShutdown(cancel, workDone, httpDone, leaver, natsManager, sigChan)
}

func waitForShutdown(
	cancel context.CancelFunc,
	workDone <-chan struct{},
	httpDone <-chan struct{},
	leaver clusterLeaver,
	natsManager natsDrainer,
	sigChan <-chan os.Signal,
) {
	<-sigChan
	logger.Info("Received shutdown signal, stopping...")
	cancel()
	// A heartbeat after the leave would register the controller again, so the
	// loop that sends it must have stopped first. The drain comes after the
	// leave because it flushes the leave's announcement to the broker.
	<-workDone

	leaveCtx, cancelLeave := context.WithTimeout(context.Background(), leaveClusterTimeout)
	if err := leaver.LeaveCluster(leaveCtx); err != nil {
		logger.ErrorWithError("Failed to leave the cluster during shutdown", err)
	}
	cancelLeave()

	// HTTP handlers publish to NATS and use stores that close after the drain.
	<-httpDone

	if natsManager != nil {
		if err := natsManager.Drain(); err != nil {
			logger.ErrorWithError("Failed to drain NATS connection during shutdown", err)
		}
	}
}
