//go:build integration

package testsupport

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestConnectTestNATSRecoversFromEarlyEOF(t *testing.T) {
	upstream, err := url.Parse(testEnvironment.NATSURL())
	require.NoError(t, err)
	endpoint, attempts := startNATSStartupEndpoint(t, func(conn net.Conn, attempt int32) {
		if attempt == 1 {
			return // Accept TCP, then close before sending the NATS INFO message.
		}
		proxyNATSStartupConnection(t, conn, upstream.Host)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	conn, err := connectTestNATS(ctx, endpoint)
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	require.Equal(t, int32(2), attempts.Load())
	require.True(t, conn.IsConnected())
	// Canceling the setup context must not close the established test connection.
	cancel()
	require.NoError(t, conn.FlushTimeout(time.Second))
}

func TestConnectTestNATSStopsAtDeadline(t *testing.T) {
	endpoint, _ := startNATSStartupEndpoint(t, func(net.Conn, int32) {})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	conn, err := connectTestNATS(ctx, endpoint)
	if conn != nil {
		conn.Close()
		t.Fatal("startup unexpectedly returned a connection")
	}
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, io.EOF, "retain the last startup failure for diagnosis")
}

func TestConnectTestNATSRejectsCanceledSetup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	conn, err := connectTestNATS(ctx, testEnvironment.NATSURL())
	if conn != nil {
		conn.Close()
		t.Fatal("startup unexpectedly returned a connection")
	}
	require.ErrorIs(t, err, context.Canceled)
}

func TestConnectTestNATSBoundsStalledHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	endpoint, _ := startNATSStartupEndpoint(t, func(net.Conn, int32) {
		<-ctx.Done() // TCP is open, but the server never sends INFO.
	})

	conn, err := connectTestNATS(ctx, endpoint)
	if conn != nil {
		conn.Close()
		t.Fatal("startup unexpectedly returned a connection")
	}
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestConnectTestNATSDoesNotRetryProtocolErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		info string
		err  error
	}{
		{name: "invalid protocol", info: "PONG\r\n", err: nats.ErrNoInfoReceived},
		{name: "authentication rejected", info: "INFO {}\r\n", err: nats.ErrAuthorization},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, attempts := startNATSStartupEndpoint(t, func(conn net.Conn, _ int32) {
				_, _ = io.WriteString(conn, test.info)
				if test.name == "authentication rejected" {
					scanner := bufio.NewScanner(conn)
					for scanner.Scan() {
						if scanner.Text() == "PING" {
							_, _ = io.WriteString(conn, "-ERR 'Authorization Violation'\r\n")
							return
						}
					}
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			conn, err := connectTestNATS(ctx, endpoint)
			if conn != nil {
				conn.Close()
				t.Fatal("startup unexpectedly returned a connection")
			}
			require.ErrorIs(t, err, test.err)
			require.Equal(t, int32(1), attempts.Load())
		})
	}
}

func startNATSStartupEndpoint(t *testing.T, handle func(net.Conn, int32)) (string, *atomic.Int32) {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	attempts := new(atomic.Int32)
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			attempt := attempts.Add(1)
			workers.Go(func() {
				defer func() { _ = conn.Close() }()
				stop := context.AfterFunc(t.Context(), func() { _ = conn.Close() })
				defer stop()
				handle(conn, attempt)
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		workers.Wait()
	})
	return "nats://" + listener.Addr().String(), attempts
}

func proxyNATSStartupConnection(t *testing.T, downstream net.Conn, upstreamAddress string) {
	t.Helper()
	var dialer net.Dialer
	upstream, err := dialer.DialContext(t.Context(), "tcp", upstreamAddress)
	if err != nil {
		t.Errorf("connect to real NATS server: %v", err)
		return
	}
	defer func() { _ = upstream.Close() }()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, downstream)
		_ = upstream.Close()
		close(done)
	}()
	_, _ = io.Copy(downstream, upstream)
	_ = downstream.Close()
	<-done
}
