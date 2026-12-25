//go:build integration

package communicator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"controller-v2/internal/logger"
	"controller-v2/internal/nats"
	"controller-v2/internal/testsupport"
)

var (
	integrationEnvironment *testsupport.Environment
	integrationManager     *nats.ConnectionManager
	integrationLogs        = newIntegrationLogSink()
)

func TestMain(m *testing.M) {
	os.Exit(runIntegrationTests(m))
}

func runIntegrationTests(m *testing.M) int {
	logger.InitializeWithWriter("debug", integrationLogs)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	integrationEnvironment = environment
	integrationManager = nats.NewConnectionManager(environment.NATS())

	code := m.Run()

	// The manager owns its health-check goroutine and closes the shared
	// connection before the harness tears down the NATS container.
	integrationManager.Close()
	if !environment.NATS().IsClosed() {
		fmt.Fprintln(os.Stderr, "integration NATS manager did not close its connection")
		code = 1
	}

	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	closeCancel()
	return code
}

type integrationLogSink struct {
	entries chan []byte
}

func newIntegrationLogSink() *integrationLogSink {
	return &integrationLogSink{entries: make(chan []byte, 4096)}
}

func (s *integrationLogSink) Write(data []byte) (int, error) {
	s.entries <- bytes.Clone(data)
	return len(data), nil
}

type stopDispatchLog struct {
	Message   string `json:"msg"`
	NetworkID string `json:"network_id"`
	ServerID  string `json:"server_id"`
	Outcome   string `json:"outcome"`
	ErrorType string `json:"error_type"`
	Timeout   bool   `json:"timeout"`
}

func waitForStopDispatchLog(
	ctx context.Context,
	networkID string,
	serverID string,
) (stopDispatchLog, error) {
	for {
		select {
		case <-ctx.Done():
			return stopDispatchLog{}, fmt.Errorf(
				"wait for stop dispatch log for %s/%s: %w",
				networkID,
				serverID,
				ctx.Err(),
			)
		case data := <-integrationLogs.entries:
			for _, line := range bytes.Split(data, []byte{'\n'}) {
				if len(line) == 0 {
					continue
				}
				var entry stopDispatchLog
				if err := json.Unmarshal(line, &entry); err != nil {
					return stopDispatchLog{}, fmt.Errorf("decode integration log: %w", err)
				}
				if entry.Message == "server_stop_request" &&
					entry.NetworkID == networkID &&
					entry.ServerID == serverID {
					return entry, nil
				}
			}
		}
	}
}
