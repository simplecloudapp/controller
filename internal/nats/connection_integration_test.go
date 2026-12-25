//go:build integration

package nats

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dockercontainer "github.com/moby/moby/api/types/container"
	dockernetwork "github.com/moby/moby/api/types/network"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	natscontainer "github.com/testcontainers/testcontainers-go/modules/nats"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	connectionLifecycleImage             = "nats:2-alpine"
	connectionLifecycleClientPort        = "4222/tcp"
	connectionLifecycleSetupTimeout      = time.Minute
	connectionLifecycleDisconnectTimeout = 20 * time.Second
	connectionLifecycleOperationTimeout  = 10 * time.Second
	connectionLifecycleConnectTimeout    = time.Second
	connectionLifecyclePingInterval      = time.Second
	connectionLifecycleReconnectWait     = 25 * time.Millisecond
	connectionLifecycleSubject           = "connection-manager.lifecycle"
	connectionLifecycleQueue             = "controller-lifecycle"
)

func TestConnectionManagerQueueSubscriptionsSurviveReconnectAndDrain(t *testing.T) {
	container := startConnectionLifecycleNATS(t)
	connectionURL := connectionLifecycleNATSURL(t, container)

	publisher := connectConnectionLifecycleNATS(t, connectionURL, "publisher")
	t.Cleanup(publisher.Close)

	firstManager := newConnectionLifecycleManager(t, connectionURL, "first-manager")
	secondManager := newConnectionLifecycleManager(t, connectionURL, "second-manager")

	firstCallbacks := registerConnectionLifecycleCallbacks(firstManager)
	secondCallbacks := registerConnectionLifecycleCallbacks(secondManager)

	recorder := newConnectionLifecycleRecorder()
	firstOriginalSubscription, err := firstManager.QueueSubscribe(
		connectionLifecycleSubject,
		connectionLifecycleQueue,
		recorder.handler("first-manager"),
	)
	require.NoError(t, err)
	secondOriginalSubscription, err := secondManager.QueueSubscribe(
		connectionLifecycleSubject,
		connectionLifecycleQueue,
		recorder.handler("second-manager"),
	)
	require.NoError(t, err)
	flushConnectionLifecycleSubscribers(t, firstManager, secondManager)

	beforeReconnect := publishConnectionLifecycleBatch(t, publisher, "before-reconnect", 12)
	synchronizeConnectionLifecycleDelivery(t, publisher, firstManager, secondManager)
	assertConnectionLifecycleBatchDeliveredOnce(t, recorder, beforeReconnect)

	_, firstConnectedAt, _ := firstManager.getConnectionState()
	_, secondConnectedAt, _ := secondManager.getConnectionState()

	stopConnectionLifecycleNATS(t, container)
	awaitConnectionLifecycleDisconnectSignal(t, firstCallbacks.disconnected, "first manager disconnect callback")
	awaitConnectionLifecycleDisconnectSignal(t, secondCallbacks.disconnected, "second manager disconnect callback")
	waitForConnectionLifecycleCondition(t, "both managers to report disconnected", func() bool {
		return !firstManager.IsConnected() && !secondManager.IsConnected()
	})

	_, _, firstLastDisconnect := firstManager.getConnectionState()
	_, _, secondLastDisconnect := secondManager.getConnectionState()
	assert.False(t, firstLastDisconnect.IsZero())
	assert.False(t, secondLastDisconnect.IsZero())

	resumeConnectionLifecycleNATS(t, container)
	restartedConnectionURL := connectionLifecycleNATSURL(t, container)
	require.Equal(t, connectionURL, restartedConnectionURL)
	waitForConnectionLifecycleCondition(t, "publisher and managers to reconnect", func() bool {
		return publisher.IsConnected() && firstManager.IsConnected() && secondManager.IsConnected()
	})
	awaitConnectionLifecycleSignal(t, firstCallbacks.reconnected, "first manager reconnect callback")
	awaitConnectionLifecycleSignal(t, secondCallbacks.reconnected, "second manager reconnect callback")
	flushConnectionLifecycleSubscribers(t, firstManager, secondManager)
	waitForConnectionLifecycleCondition(t, "original subscriptions to finish draining", func() bool {
		return !firstOriginalSubscription.IsValid() && !secondOriginalSubscription.IsValid()
	})
	requireConnectionLifecycleSubscriptionReplaced(t, firstManager, firstOriginalSubscription, "first manager")
	requireConnectionLifecycleSubscriptionReplaced(t, secondManager, secondOriginalSubscription, "second manager")

	_, firstReconnectedAt, _ := firstManager.getConnectionState()
	_, secondReconnectedAt, _ := secondManager.getConnectionState()
	assert.True(t, firstReconnectedAt.After(firstConnectedAt))
	assert.True(t, secondReconnectedAt.After(secondConnectedAt))
	// A Docker restart can produce multiple legitimate NATS transport cycles; each signal must occur at least once.
	assert.Positive(t, firstManager.GetReconnectCount(), "first manager reconnect count")
	assert.Positive(t, secondManager.GetReconnectCount(), "second manager reconnect count")
	assert.Positive(t, firstCallbacks.disconnectCount.Load(), "first manager disconnect callback count")
	assert.Positive(t, firstCallbacks.reconnectCount.Load(), "first manager reconnect callback count")
	assert.Positive(t, secondCallbacks.disconnectCount.Load(), "second manager disconnect callback count")
	assert.Positive(t, secondCallbacks.reconnectCount.Load(), "second manager reconnect callback count")

	afterReconnect := publishConnectionLifecycleBatch(t, publisher, "after-reconnect", 12)
	synchronizeConnectionLifecycleDelivery(t, publisher, firstManager, secondManager)
	assertConnectionLifecycleBatchDeliveredOnce(t, recorder, afterReconnect)

	firstDeliveriesBeforeDrain := recorder.consumerTotal("first-manager")
	drainConnectionLifecycleManager(t, firstManager)
	assert.EqualError(t, firstManager.Publish(connectionLifecycleSubject, []byte("closed-manager")), "NATS connection not connected")

	afterFirstDrain := publishConnectionLifecycleBatch(t, publisher, "after-first-drain", 12)
	synchronizeConnectionLifecycleDelivery(t, publisher, secondManager)
	assertConnectionLifecycleBatchDeliveredOnce(t, recorder, afterFirstDrain)
	assert.Equal(t, firstDeliveriesBeforeDrain, recorder.consumerTotal("first-manager"))

	secondDeliveriesBeforeDrain := recorder.consumerTotal("second-manager")
	drainConnectionLifecycleManager(t, secondManager)

	afterBothDrain := publishConnectionLifecycleBatch(t, publisher, "after-both-drain", 12)
	require.NoError(t, publisher.FlushTimeout(connectionLifecycleOperationTimeout))
	assertConnectionLifecycleBatchNotDelivered(t, recorder, afterBothDrain)
	assert.Equal(t, firstDeliveriesBeforeDrain, recorder.consumerTotal("first-manager"))
	assert.Equal(t, secondDeliveriesBeforeDrain, recorder.consumerTotal("second-manager"))
}

type connectionLifecycleCallbacks struct {
	disconnected    chan struct{}
	reconnected     chan struct{}
	disconnectCount atomic.Int64
	reconnectCount  atomic.Int64
}

func registerConnectionLifecycleCallbacks(manager *ConnectionManager) *connectionLifecycleCallbacks {
	callbacks := &connectionLifecycleCallbacks{
		disconnected: make(chan struct{}, 1),
		reconnected:  make(chan struct{}, 1),
	}

	manager.RegisterDisconnectCallback(func() {
		callbacks.disconnectCount.Add(1)
		select {
		case callbacks.disconnected <- struct{}{}:
		default:
		}
	})
	manager.RegisterReconnectCallback(func() {
		callbacks.reconnectCount.Add(1)
		select {
		case callbacks.reconnected <- struct{}{}:
		default:
		}
	})

	return callbacks
}

type connectionLifecycleRecorder struct {
	mutex      sync.Mutex
	byPayload  map[string]int
	byConsumer map[string]int
}

func newConnectionLifecycleRecorder() *connectionLifecycleRecorder {
	return &connectionLifecycleRecorder{
		byPayload:  make(map[string]int),
		byConsumer: make(map[string]int),
	}
}

func (recorder *connectionLifecycleRecorder) handler(consumer string) natsgo.MsgHandler {
	return func(message *natsgo.Msg) {
		recorder.mutex.Lock()
		defer recorder.mutex.Unlock()

		recorder.byPayload[string(message.Data)]++
		recorder.byConsumer[consumer]++
	}
}

func (recorder *connectionLifecycleRecorder) payloadCount(payload string) int {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	return recorder.byPayload[payload]
}

func (recorder *connectionLifecycleRecorder) consumerTotal(consumer string) int {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	return recorder.byConsumer[consumer]
}

func requireConnectionLifecycleSubscriptionReplaced(
	t *testing.T,
	manager *ConnectionManager,
	original *natsgo.Subscription,
	description string,
) {
	t.Helper()

	manager.subscriptionsMutex.RLock()
	info := manager.subscriptions[manager.subscriptionKey(connectionLifecycleSubject, connectionLifecycleQueue)]
	var replacement *natsgo.Subscription
	if info != nil {
		replacement = info.subscription
	}
	manager.subscriptionsMutex.RUnlock()

	require.NotNil(t, replacement, "%s has no tracked replacement subscription", description)
	require.NotSame(t, original, replacement, "%s still tracks its original subscription", description)
	require.True(t, replacement.IsValid(), "%s replacement subscription is not valid", description)
	require.Equal(t, connectionLifecycleSubject, replacement.Subject, "%s replacement subject", description)
	require.Equal(t, connectionLifecycleQueue, replacement.Queue, "%s replacement queue", description)
}

func startConnectionLifecycleNATS(t *testing.T) *natscontainer.NATSContainer {
	t.Helper()

	hostPort := reserveConnectionLifecyclePort(t)
	clientPort := dockernetwork.MustParsePort(connectionLifecycleClientPort)
	ctx, cancel := context.WithTimeout(context.Background(), connectionLifecycleSetupTimeout)
	defer cancel()

	container, err := natscontainer.Run(
		ctx,
		connectionLifecycleImage,
		testcontainers.CustomizeRequestOption(func(request *testcontainers.GenericContainerRequest) error {
			request.ExposedPorts = []string{connectionLifecycleClientPort}
			return nil
		}),
		testcontainers.WithHostConfigModifier(func(hostConfig *dockercontainer.HostConfig) {
			// Keep the URL stable across Stop/Start. A zero HostIP binds on all host interfaces so
			// Testcontainers can reach the port through the Docker daemon address.
			hostConfig.PortBindings = dockernetwork.PortMap{
				clientPort: {{HostPort: hostPort}},
			}
		}),
		testcontainers.WithWaitStrategyAndDeadline(
			connectionLifecycleSetupTimeout,
			wait.ForListeningPort(connectionLifecycleClientPort).
				WithStartupTimeout(connectionLifecycleSetupTimeout),
		),
	)
	if container != nil {
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), connectionLifecycleOperationTimeout)
			defer cleanupCancel()

			assert.NoError(t, container.Terminate(cleanupCtx))
		})
	}
	require.NoError(t, err)

	return container
}

func reserveConnectionLifecyclePort(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	return strconv.Itoa(port)
}

func connectionLifecycleNATSURL(t *testing.T, container *natscontainer.NATSContainer) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), connectionLifecycleOperationTimeout)
	defer cancel()

	connectionURL, err := container.ConnectionString(ctx)
	require.NoError(t, err)
	return connectionURL
}

func stopConnectionLifecycleNATS(t *testing.T, container *natscontainer.NATSContainer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), connectionLifecycleOperationTimeout)
	defer cancel()

	stopTimeout := connectionLifecycleOperationTimeout
	require.NoError(t, container.Stop(ctx, &stopTimeout))
}

func resumeConnectionLifecycleNATS(t *testing.T, container *natscontainer.NATSContainer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), connectionLifecycleOperationTimeout)
	defer cancel()

	require.NoError(t, container.Start(ctx))
}

func connectConnectionLifecycleNATS(t *testing.T, connectionURL, name string) *natsgo.Conn {
	t.Helper()

	connection, err := natsgo.Connect(
		connectionURL,
		natsgo.Name(name),
		// Keep failed handshakes and stale connections within the test's
		// observation deadline, including reconnects during Docker shutdown.
		natsgo.Timeout(connectionLifecycleConnectTimeout),
		natsgo.PingInterval(connectionLifecyclePingInterval),
		natsgo.ReconnectWait(connectionLifecycleReconnectWait),
		natsgo.MaxReconnects(-1),
	)
	require.NoError(t, err)

	return connection
}

func newConnectionLifecycleManager(t *testing.T, connectionURL, name string) *ConnectionManager {
	t.Helper()

	manager := NewConnectionManager(connectConnectionLifecycleNATS(t, connectionURL, name))
	t.Cleanup(manager.Close)

	return manager
}

func flushConnectionLifecycleSubscribers(t *testing.T, managers ...*ConnectionManager) {
	t.Helper()

	for _, manager := range managers {
		require.NoError(t, manager.nc.FlushTimeout(connectionLifecycleOperationTimeout))
	}
}

func publishConnectionLifecycleBatch(t *testing.T, publisher *natsgo.Conn, prefix string, count int) []string {
	t.Helper()

	payloads := make([]string, 0, count)
	for index := 0; index < count; index++ {
		payload := fmt.Sprintf("%s-%d", prefix, index)
		payloads = append(payloads, payload)
		require.NoError(t, publisher.Publish(connectionLifecycleSubject, []byte(payload)))
	}

	return payloads
}

func synchronizeConnectionLifecycleDelivery(
	t *testing.T,
	publisher *natsgo.Conn,
	managers ...*ConnectionManager,
) {
	t.Helper()

	require.NoError(t, publisher.FlushTimeout(connectionLifecycleOperationTimeout))
	for _, manager := range managers {
		connection := manager.nc
		require.NoError(t, connection.FlushTimeout(connectionLifecycleOperationTimeout))

		barrierComplete := make(chan struct{})
		require.NoError(t, connection.Barrier(func() {
			close(barrierComplete)
		}))
		awaitConnectionLifecycleSignal(t, barrierComplete, "subscription callback barrier")
	}
}

func assertConnectionLifecycleBatchDeliveredOnce(
	t *testing.T,
	recorder *connectionLifecycleRecorder,
	payloads []string,
) {
	t.Helper()

	for _, payload := range payloads {
		assert.Equal(t, 1, recorder.payloadCount(payload), "payload %q delivery count", payload)
	}
}

func assertConnectionLifecycleBatchNotDelivered(
	t *testing.T,
	recorder *connectionLifecycleRecorder,
	payloads []string,
) {
	t.Helper()

	for _, payload := range payloads {
		assert.Zero(t, recorder.payloadCount(payload), "payload %q was delivered after drain", payload)
	}
}

func drainConnectionLifecycleManager(t *testing.T, manager *ConnectionManager) {
	t.Helper()

	drainComplete := make(chan error, 1)
	go func() {
		drainComplete <- manager.Drain()
	}()

	select {
	case err := <-drainComplete:
		require.NoError(t, err)
	case <-time.After(connectionLifecycleOperationTimeout):
		t.Fatal("timed out waiting for connection manager drain")
	}

	manager.subscriptionsMutex.RLock()
	subscriptionCount := len(manager.subscriptions)
	manager.subscriptionsMutex.RUnlock()
	assert.Zero(t, subscriptionCount)

	assert.True(t, manager.nc.IsClosed(), "Drain must return after the connection closes")
}

func awaitConnectionLifecycleSignal(
	t *testing.T,
	signal <-chan struct{},
	description string,
) {
	t.Helper()
	awaitConnectionLifecycleSignalWithTimeout(t, signal, connectionLifecycleOperationTimeout, description)
}

func awaitConnectionLifecycleDisconnectSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	awaitConnectionLifecycleSignalWithTimeout(t, signal, connectionLifecycleDisconnectTimeout, description)
}

func awaitConnectionLifecycleSignalWithTimeout(
	t *testing.T,
	signal <-chan struct{},
	timeout time.Duration,
	description string,
) {
	t.Helper()

	select {
	case <-signal:
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func waitForConnectionLifecycleCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()

	timer := time.NewTimer(connectionLifecycleOperationTimeout)
	defer timer.Stop()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		if condition() {
			return
		}

		select {
		case <-ticker.C:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}
