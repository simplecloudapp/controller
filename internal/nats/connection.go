package nats

import (
	"context"
	"controller-v2/internal/logger"
	"errors"
	"fmt"
	"sync"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

type (
	// SubscriptionHandler processes messages delivered to a NATS subscription.
	SubscriptionHandler = natsgo.MsgHandler
	// ReconnectCallback runs after the connection has been re-established.
	ReconnectCallback func()
	// DisconnectCallback runs after the connection has been interrupted.
	DisconnectCallback func()
)

// SubscriptionInfo describes a subscription managed across reconnects. Its
// Handler is already reply-guarded, so resubscribing keeps the guard.
type SubscriptionInfo struct {
	Subject      string
	Handler      SubscriptionHandler
	QueueGroup   string
	subscription *natsgo.Subscription
}

// ConnectionManager manages NATS operations, subscriptions, and connection state.
type ConnectionManager struct {
	// nc only subscribes handlers that QueueSubscribe has reply-guarded. The
	// exceptions are request inboxes, which the controller never answers, and
	// the auth service, which only the broker can publish to.
	nc *natsgo.Conn

	subscriptions      map[string]*SubscriptionInfo
	subscriptionsMutex sync.RWMutex

	reconnectCallbacks      []ReconnectCallback
	reconnectCallbacksMutex sync.RWMutex

	disconnectCallbacks      []DisconnectCallback
	disconnectCallbacksMutex sync.RWMutex

	stateMutex     sync.RWMutex
	reconnectCount int64
	connectedAt    time.Time
	lastDisconnect time.Time

	drainMutex sync.Mutex

	healthCheckCancel context.CancelFunc
	healthCheckWg     sync.WaitGroup
}

// NewConnectionManager creates a manager for an established NATS connection.
func NewConnectionManager(nc *natsgo.Conn) *ConnectionManager {
	ctx, cancel := context.WithCancel(context.Background())

	manager := &ConnectionManager{
		nc:                nc,
		subscriptions:     make(map[string]*SubscriptionInfo),
		connectedAt:       time.Now(),
		healthCheckCancel: cancel,
	}

	manager.setupEventHandlers()
	manager.startHealthCheck(ctx)

	return manager
}

func (m *ConnectionManager) setupEventHandlers() {
	m.nc.SetDisconnectErrHandler(func(nc *natsgo.Conn, _ error) {
		m.setLastDisconnect(time.Now())
		logger.Warn("NATS connection disconnected",
			zap.String("server", nc.ConnectedServerName()))
		m.callDisconnectCallbacks()
	})

	m.nc.SetReconnectHandler(func(nc *natsgo.Conn) {
		reconnectCount := m.markReconnect(time.Now())
		logger.Info("NATS connection reconnected",
			zap.String("server", nc.ConnectedServerName()),
			zap.Int64("reconnect_count", reconnectCount))

		m.resubscribeAll()
		m.callReconnectCallbacks()
	})

	m.nc.SetErrorHandler(func(nc *natsgo.Conn, _ *natsgo.Subscription, err error) {
		logger.Error("NATS connection error",
			zap.String("server", nc.ConnectedServerName()),
			zap.Error(err))
	})

	m.nc.SetClosedHandler(func(nc *natsgo.Conn) {
		logger.Info("NATS connection closed",
			zap.String("server", nc.ConnectedServerName()))
	})
}

func (m *ConnectionManager) resubscribeAll() {
	m.subscriptionsMutex.Lock()
	defer m.subscriptionsMutex.Unlock()

	logger.Info("Resubscribing to all subjects",
		zap.Int("subscription_count", len(m.subscriptions)))

	for _, info := range m.subscriptions {
		if info.subscription != nil {
			_ = info.subscription.Drain()
			info.subscription = nil
		}

		sub, err := m.nc.QueueSubscribe(info.Subject, info.QueueGroup, info.Handler)
		if err != nil {
			logger.Error("Failed to resubscribe",
				zap.String("subject", info.Subject),
				zap.Error(err))
			continue
		}

		info.subscription = sub
		logger.Info("Successfully resubscribed",
			zap.String("subject", info.Subject))
	}
}

// QueueSubscribe creates and tracks a queue-group subscription for the subject.
// Messages whose reply subject is outside the sender's network inbox never
// reach handler. The subject's first token must be the network ID, as in
// "*.server.*.status", because the guard takes the sender's network from it.
func (m *ConnectionManager) QueueSubscribe(subject, queue string, handler SubscriptionHandler) (*natsgo.Subscription, error) {
	m.subscriptionsMutex.Lock()
	defer m.subscriptionsMutex.Unlock()

	guardedHandler := newReplyGuardedHandler(queue, handler)
	sub, err := m.nc.QueueSubscribe(subject, queue, guardedHandler)
	if err != nil {
		return nil, fmt.Errorf("failed to subscribe to %s: %w", subject, err)
	}

	key := m.subscriptionKey(subject, queue)
	m.subscriptions[key] = &SubscriptionInfo{
		Subject:      subject,
		Handler:      guardedHandler,
		QueueGroup:   queue,
		subscription: sub,
	}

	logger.Info("Subscribed to NATS subject",
		zap.String("subject", subject),
		zap.String("queue", queue))

	return sub, nil
}

// Subscribe creates and tracks a subscription without a queue group, so every
// controller receives each message on subject. handler gets the same reply
// guard as in QueueSubscribe. The guard passes every message without a reply
// subject and reads the network ID from subject only to check a reply subject.
// So subject need not start with a network ID when no network credential can
// publish on it: then only controllers send there, and no network can set the
// reply subject.
func (m *ConnectionManager) Subscribe(subject string, handler SubscriptionHandler) (*natsgo.Subscription, error) {
	return m.QueueSubscribe(subject, "", handler)
}

func (m *ConnectionManager) subscriptionKey(subject, queue string) string {
	return subject + ":" + queue
}

// Publish sends data to a subject when the connection is active.
func (m *ConnectionManager) Publish(subject string, data []byte) error {
	return m.PublishWithHeader(subject, nil, data)
}

// PublishWithHeader sends data with header to a subject when the connection
// is active. A nil header sends a message without headers.
func (m *ConnectionManager) PublishWithHeader(subject string, header natsgo.Header, data []byte) error {
	if !m.nc.IsConnected() {
		return fmt.Errorf("NATS connection not connected")
	}
	return m.nc.PublishMsg(&natsgo.Msg{Subject: subject, Header: header, Data: data})
}

// IsConnected reports whether the underlying NATS connection is active.
func (m *ConnectionManager) IsConnected() bool {
	return m.nc.IsConnected()
}

// ConnectedServerName returns the name of the currently connected NATS server.
func (m *ConnectionManager) ConnectedServerName() string {
	return m.nc.ConnectedServerName()
}

// GetReconnectCount returns the number of successful reconnections.
func (m *ConnectionManager) GetReconnectCount() int64 {
	reconnectCount, _, _ := m.getConnectionState()
	return reconnectCount
}

// GetUptime returns the duration since the connection was established or restored.
func (m *ConnectionManager) GetUptime() time.Duration {
	_, connectedAt, _ := m.getConnectionState()
	return time.Since(connectedAt)
}

func (m *ConnectionManager) startHealthCheck(ctx context.Context) {
	m.healthCheckWg.Add(1)
	go func() {
		defer m.healthCheckWg.Done()

		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.logHealthStatus()
			}
		}
	}()
}

func (m *ConnectionManager) logHealthStatus() {
	reconnectCount, connectedAt, lastDisconnect := m.getConnectionState()

	if !m.nc.IsConnected() {
		logger.Warn("NATS connection health check: not connected",
			zap.Duration("disconnected_since", time.Since(lastDisconnect)))
		return
	}

	logger.Debug("NATS connection health check: healthy",
		zap.String("server", m.nc.ConnectedServerName()),
		zap.Duration("uptime", time.Since(connectedAt)),
		zap.Int64("reconnect_count", reconnectCount))
}

func (m *ConnectionManager) setLastDisconnect(disconnectedAt time.Time) {
	m.stateMutex.Lock()
	defer m.stateMutex.Unlock()
	m.lastDisconnect = disconnectedAt
}

func (m *ConnectionManager) markReconnect(connectedAt time.Time) int64 {
	m.stateMutex.Lock()
	defer m.stateMutex.Unlock()
	m.reconnectCount++
	m.connectedAt = connectedAt
	return m.reconnectCount
}

func (m *ConnectionManager) getConnectionState() (int64, time.Time, time.Time) {
	m.stateMutex.RLock()
	defer m.stateMutex.RUnlock()
	return m.reconnectCount, m.connectedAt, m.lastDisconnect
}

// RegisterReconnectCallback adds a callback to run after each reconnection.
func (m *ConnectionManager) RegisterReconnectCallback(callback ReconnectCallback) {
	m.reconnectCallbacksMutex.Lock()
	defer m.reconnectCallbacksMutex.Unlock()
	m.reconnectCallbacks = append(m.reconnectCallbacks, callback)
}

func (m *ConnectionManager) callReconnectCallbacks() {
	m.reconnectCallbacksMutex.RLock()
	callbacks := make([]ReconnectCallback, len(m.reconnectCallbacks))
	copy(callbacks, m.reconnectCallbacks)
	m.reconnectCallbacksMutex.RUnlock()

	for _, callback := range callbacks {
		callback()
	}
}

// RegisterDisconnectCallback adds a callback to run after each disconnection.
func (m *ConnectionManager) RegisterDisconnectCallback(callback DisconnectCallback) {
	m.disconnectCallbacksMutex.Lock()
	defer m.disconnectCallbacksMutex.Unlock()
	m.disconnectCallbacks = append(m.disconnectCallbacks, callback)
}

func (m *ConnectionManager) callDisconnectCallbacks() {
	m.disconnectCallbacksMutex.RLock()
	callbacks := make([]DisconnectCallback, len(m.disconnectCallbacks))
	copy(callbacks, m.disconnectCallbacks)
	m.disconnectCallbacksMutex.RUnlock()

	for _, callback := range callbacks {
		callback()
	}
}

// Drain stops health checks, finishes queued handlers, and flushes their publishes
// before returning. A timeout forces the connection closed and returns an error.
func (m *ConnectionManager) Drain() error {
	logger.Info("Draining NATS connection...")

	m.healthCheckCancel()
	m.healthCheckWg.Wait()

	err := m.drainWithTimeout(10 * time.Second)
	m.subscriptionsMutex.Lock()
	clear(m.subscriptions)
	m.subscriptionsMutex.Unlock()
	return err
}

func (m *ConnectionManager) drainWithTimeout(timeout time.Duration) error {
	// Serialize callback installation when shutdown is requested more than once.
	m.drainMutex.Lock()
	defer m.drainMutex.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	previousLastError := m.nc.LastError()
	previousErrorHandler := m.nc.ErrorHandler()
	previousClosedHandler := m.nc.ClosedHandler()
	defer m.nc.SetErrorHandler(previousErrorHandler)
	defer m.nc.SetClosedHandler(previousClosedHandler)

	done := make(chan error, 1)
	// NATS dispatches error and closed callbacks serially, with drain errors
	// preceding closure. Send the accumulated error through done for synchronization.
	var drainErr error
	m.nc.SetErrorHandler(func(nc *natsgo.Conn, subscription *natsgo.Subscription, err error) {
		drainErr = errors.Join(drainErr, err)
		if previousErrorHandler != nil {
			previousErrorHandler(nc, subscription, err)
		}
	})
	m.nc.SetClosedHandler(func(nc *natsgo.Conn) {
		// Transport failures can close the connection without an async error callback.
		if err := nc.LastError(); drainErr == nil && !errors.Is(err, previousLastError) {
			drainErr = err
		}
		done <- drainErr
		if previousClosedHandler != nil {
			previousClosedHandler(nc)
		}
	})

	// Connection drain itself drains subscriptions; unsubscribing first would
	// discard queued messages. Its return only acknowledges that drain started.
	if err := m.nc.Drain(); err != nil {
		return fmt.Errorf("failed to drain NATS connection: %w", err)
	}

	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("failed to drain NATS connection: %w", err)
		}
		logger.Info("NATS connection drained successfully")
		return nil
	case <-ctx.Done():
		logger.Warn("NATS drain timeout, closing connection")
		m.nc.Close()
		return ctx.Err()
	}
}

// Close stops health checks and closes the underlying connection immediately.
func (m *ConnectionManager) Close() {
	m.healthCheckCancel()
	m.healthCheckWg.Wait()
	m.nc.Close()
}
