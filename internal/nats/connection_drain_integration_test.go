//go:build integration

package nats

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionManagerDrain(t *testing.T) {
	container := startConnectionLifecycleNATS(t)
	connectionURL := connectionLifecycleNATSURL(t, container)

	t.Run("waits for queued handlers and flushes their responses", func(t *testing.T) {
		manager := newConnectionLifecycleManager(t, connectionURL, "drain-manager")
		publisher := connectConnectionLifecycleNATS(t, connectionURL, "drain-publisher")
		t.Cleanup(publisher.Close)
		inbox := natsgo.NewInbox()
		replies, err := publisher.SubscribeSync(inbox)
		require.NoError(t, err)
		require.NoError(t, publisher.FlushTimeout(connectionLifecycleOperationTimeout))

		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		const messageCount = 4
		handled := make(chan error, messageCount)
		subscription, err := manager.QueueSubscribe("drain.requests", "controllers", func(message *natsgo.Msg) {
			if string(message.Data) == "0" {
				close(started)
				<-release
			}
			handled <- manager.Publish(message.Reply, message.Data)
		})
		require.NoError(t, err)
		require.NoError(t, manager.nc.FlushTimeout(connectionLifecycleOperationTimeout))
		for index := range messageCount {
			require.NoError(t, publisher.PublishRequest("drain.requests", inbox, []byte(fmt.Sprint(index))))
		}
		require.NoError(t, publisher.FlushTimeout(connectionLifecycleOperationTimeout))
		awaitConnectionLifecycleSignal(t, started, "blocked handler")
		waitForConnectionLifecycleCondition(t, "all messages queued in the client", func() bool {
			pending, _, pendingErr := subscription.Pending()
			return pendingErr == nil && pending == messageCount
		})

		done := make(chan error, 1)
		go func() { done <- manager.Drain() }()
		// The handler stays blocked across this observation, so successful drain
		// completion is impossible even if the broker has received every request.
		select {
		case err := <-done:
			t.Fatalf("Drain returned while a handler was blocked: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		release <- struct{}{}
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(connectionLifecycleOperationTimeout):
			t.Fatal("Drain did not finish after releasing the handler")
		}
		require.True(t, manager.nc.IsClosed(), "Drain must return after closure")
		for index := range messageCount {
			select {
			case err := <-handled:
				require.NoError(t, err, "handler response publish")
			default:
				t.Fatal("Drain returned before all handlers finished")
			}
			reply, err := replies.NextMsg(connectionLifecycleOperationTimeout)
			require.NoError(t, err, "flushed handler reply %d", index)
			assert.Equal(t, fmt.Sprint(index), string(reply.Data))
		}
		manager.subscriptionsMutex.RLock()
		assert.Empty(t, manager.subscriptions)
		manager.subscriptionsMutex.RUnlock()
	})

	t.Run("force closes on manager deadline", func(t *testing.T) {
		manager := newConnectionLifecycleManager(t, connectionURL, "drain-deadline")
		blockConnectionDrainHandler(t, manager)

		started := time.Now()
		err := manager.drainWithTimeout(100 * time.Millisecond)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(started), 2*time.Second)
		connection := manager.nc
		require.False(t, connection.IsConnected(), "deadline must disconnect the transport")
		// nats.go v1.47.0 can move CLOSED back to DRAINING_PUBS when its
		// drain goroutine resumes after our forced Close, then close again.
		// Keep the handler blocked while waiting for that status to settle:
		// omitting the forced Close would exceed this bound.
		require.Eventually(t, connection.IsClosed, 2*time.Second, time.Millisecond,
			"forced close must settle before the client's normal drain timeout")
	})

	t.Run("reports asynchronous drain errors and preserves callbacks", func(t *testing.T) {
		connection, err := natsgo.Connect(connectionURL, natsgo.DrainTimeout(50*time.Millisecond))
		require.NoError(t, err)
		manager := NewConnectionManager(connection)
		t.Cleanup(manager.Close)
		blockConnectionDrainHandler(t, manager)
		errorsObserved := make(chan error, 1)
		closed := make(chan struct{})
		errorHandler := func(_ *natsgo.Conn, _ *natsgo.Subscription, err error) {
			errorsObserved <- err
		}
		closedHandler := func(_ *natsgo.Conn) { close(closed) }
		connection.SetErrorHandler(errorHandler)
		connection.SetClosedHandler(closedHandler)

		err = manager.Drain()

		require.ErrorIs(t, err, natsgo.ErrDrainTimeout)
		assert.True(t, connection.IsClosed())
		select {
		case err := <-errorsObserved:
			require.ErrorIs(t, err, natsgo.ErrDrainTimeout)
		case <-time.After(connectionLifecycleOperationTimeout):
			t.Fatal("original error handler was not called")
		}
		awaitConnectionLifecycleSignal(t, closed, "original closed handler")
		assert.Equal(t, reflect.ValueOf(errorHandler).Pointer(), reflect.ValueOf(connection.ErrorHandler()).Pointer())
		assert.Equal(t, reflect.ValueOf(closedHandler).Pointer(), reflect.ValueOf(connection.ClosedHandler()).Pointer())
		// The application defers Close as a fallback after its explicit drain.
		// This must be harmless and must not invoke the closed callback twice.
		manager.Close()
	})

	t.Run("ignores historical connection errors", func(t *testing.T) {
		manager := newConnectionLifecycleManager(t, connectionURL, "drain-historical-error")
		connection := manager.nc
		errorsObserved := make(chan error, 3)
		connection.SetErrorHandler(func(_ *natsgo.Conn, _ *natsgo.Subscription, err error) {
			errorsObserved <- err
		})
		subject := natsgo.NewInbox()
		subscription, err := connection.QueueSubscribeSync(subject, "controllers")
		require.NoError(t, err)
		require.NoError(t, subscription.SetPendingLimits(1, 1024))
		for range 3 {
			require.NoError(t, connection.Publish(subject, []byte("overflow")))
		}
		require.NoError(t, connection.FlushTimeout(connectionLifecycleOperationTimeout))
		select {
		case err := <-errorsObserved:
			require.ErrorIs(t, err, natsgo.ErrSlowConsumer)
		case <-time.After(connectionLifecycleOperationTimeout):
			t.Fatal("slow consumer error was not delivered")
		}
		require.NoError(t, subscription.Unsubscribe())
		require.ErrorIs(t, connection.LastError(), natsgo.ErrSlowConsumer)

		require.NoError(t, manager.Drain())
		require.True(t, connection.IsClosed())
	})

	t.Run("serializes concurrent drain calls", func(t *testing.T) {
		manager := newConnectionLifecycleManager(t, connectionURL, "drain-concurrent")
		release := blockConnectionDrainHandler(t, manager)
		const callers = 4
		start := make(chan struct{})
		done := make(chan error, callers)
		for range callers {
			go func() {
				<-start
				done <- manager.Drain()
			}()
		}
		close(start)
		waitForConnectionLifecycleCondition(t, "connection drain to start", manager.nc.IsDraining)
		select {
		case err := <-done:
			t.Fatalf("Drain returned with the handler still blocked: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		release()
		successes := 0
		for range callers {
			select {
			case err := <-done:
				if err == nil {
					successes++
				} else {
					require.ErrorIs(t, err, natsgo.ErrConnectionClosed)
				}
			case <-time.After(connectionLifecycleOperationTimeout):
				t.Fatal("concurrent drain did not finish")
			}
		}
		require.Equal(t, 1, successes, "only the first call drains the connection")
		require.True(t, manager.nc.IsClosed())
	})

	t.Run("reports transport closure during drain", func(t *testing.T) {
		manager := newConnectionLifecycleManager(t, connectionURL, "drain-transport-error")
		blockConnectionDrainHandler(t, manager)
		done := make(chan error, 1)
		go func() { done <- manager.Drain() }()
		waitForConnectionLifecycleCondition(t, "connection drain to start", manager.nc.IsDraining)

		stopConnectionLifecycleNATS(t, container)

		select {
		case err := <-done:
			require.Error(t, err, "broker loss must not be reported as a successful drain")
		case <-time.After(connectionLifecycleOperationTimeout):
			t.Fatal("Drain did not finish after transport closure")
		}
	})
}

func blockConnectionDrainHandler(t *testing.T, manager *ConnectionManager) func() {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	releaseHandler := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() {
		releaseHandler()
		awaitConnectionLifecycleSignal(t, finished, "released handler")
	})
	subject := natsgo.NewInbox()
	_, err := manager.QueueSubscribe(subject, "controllers", func(_ *natsgo.Msg) {
		close(started)
		<-release
		close(finished)
	})
	require.NoError(t, err)
	require.NoError(t, manager.Publish(subject, []byte("block")))
	require.NoError(t, manager.nc.FlushTimeout(connectionLifecycleOperationTimeout))
	awaitConnectionLifecycleSignal(t, started, "blocked handler")
	return releaseHandler
}
