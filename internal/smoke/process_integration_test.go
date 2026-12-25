//go:build integration && smoke

package smoke

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"controller-v2/internal/testsupport"
)

const controllerStopTimeout = 10 * time.Second

type controllerProcess struct {
	id      string
	baseURL string
	command *exec.Cmd
	output  *processOutput

	mu       sync.Mutex
	signaled bool
	waitErr  error
	waitDone chan struct{}
}

func startController(
	t *testing.T,
	database *testsupport.Database,
	controllerID string,
) *controllerProcess {
	t.Helper()
	port := reservePort(t)
	output := newProcessOutput()
	command := exec.Command(suite.binary)
	command.Dir = t.TempDir()
	command.Stdout = output
	command.Stderr = output
	command.Env = controllerEnvironment(database.URL(), strconv.Itoa(port))
	if err := os.WriteFile(
		command.Dir+"/.env",
		[]byte("CONTROLLER_ID="+controllerID+"\n"),
		0o600,
	); err != nil {
		t.Fatalf("write controller %q dotenv: %v", controllerID, err)
	}

	process := &controllerProcess{
		id:       controllerID,
		baseURL:  "http://127.0.0.1:" + strconv.Itoa(port),
		command:  command,
		output:   output,
		waitDone: make(chan struct{}),
	}
	if err := command.Start(); err != nil {
		t.Fatalf("start production controller %q: %v", controllerID, err)
	}
	go process.wait()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), controllerStopTimeout)
		defer cancel()
		if err := process.Stop(ctx); err != nil {
			t.Errorf("stop controller %q: %v\nlogs:\n%s", controllerID, err, output.String())
		}
	})
	return process
}

func (p *controllerProcess) wait() {
	err := p.command.Wait()
	p.mu.Lock()
	p.waitErr = err
	p.mu.Unlock()
	close(p.waitDone)
}

func (p *controllerProcess) Stop(ctx context.Context) error {
	p.mu.Lock()
	if !p.signaled {
		p.signaled = true
		if err := p.command.Process.Signal(syscall.SIGTERM); err != nil &&
			!errors.Is(err, os.ErrProcessDone) {
			p.mu.Unlock()
			return fmt.Errorf("signal process: %w", err)
		}
	}
	p.mu.Unlock()

	select {
	case <-ctx.Done():
		_ = p.command.Process.Kill()
		return fmt.Errorf("wait for graceful exit: %w", ctx.Err())
	case <-p.waitDone:
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.waitErr != nil {
			return fmt.Errorf("controller exited unsuccessfully: %w", p.waitErr)
		}
		return nil
	}
}

func (p *controllerProcess) waitForLogCount(
	ctx context.Context,
	count int,
	fragments ...string,
) error {
	return p.output.WaitForCount(ctx, count, fragments...)
}

func (p *controllerProcess) logCount(fragments ...string) int {
	return p.output.Count(fragments...)
}

func (p *controllerProcess) exitError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

func reservePort(t testing.TB) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve ephemeral HTTP port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release ephemeral HTTP port: %v", err)
	}
	return port
}

func controllerEnvironment(databaseURL, httpPort string) []string {
	overrides := map[string]string{
		"AUTH_SERVER_URL":                     "",
		"CLICKHOUSE_DSN":                      "",
		"CONTROLLER_LEADER_EVERY_TICKS":       "1",
		"CONTROLLER_LOOP_INTERVAL":            "250ms",
		"DATABASE_URL":                        databaseURL,
		"ENVIRONMENT_VARIABLE_ENCRYPTION_KEY": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"HTTP_PORT":                           httpPort,
		"NATS_CONSUMER_MODE":                  "enabled",
		"NATS_ISSUER_PRIVATE_KEY":             suite.issuerSeed,
		"NATS_URL":                            suite.environment.NATSURL(),
		"NATS_USER_NKEY_FILE":                 suite.userSeedFile,
		"OTEL_EXPORTER_OTLP_ENDPOINT":         "",
		"PPROF_ENABLED":                       "false",
		"TARGETED_VERSION_SYNC_ENABLED":       "false",
		"VALKEY_SENTINEL_ADDRESSES":           "",
		"VALKEY_SENTINEL_MASTER_SET":          "",
		"VALKEY_URL":                          "",
		"WIDEEVENT_SUCCESS_SAMPLE_DISABLED":   "true",
	}
	return removeEnvironmentVariable(
		mergeEnvironment(os.Environ(), overrides),
		"CONTROLLER_ID",
	)
}

func removeEnvironmentVariable(environment []string, removedKey string) []string {
	filtered := make([]string, 0, len(environment))
	for _, entry := range environment {
		key, _, found := strings.Cut(entry, "=")
		if found && key == removedKey {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func mergeEnvironment(current []string, overrides map[string]string) []string {
	filtered := make([]string, 0, len(current)+len(overrides))
	for _, entry := range current {
		key, _, found := strings.Cut(entry, "=")
		if _, replaced := overrides[key]; found && replaced {
			continue
		}
		filtered = append(filtered, entry)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		filtered = append(filtered, key+"="+overrides[key])
	}
	return filtered
}

type processOutput struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	changed chan struct{}
}

func newProcessOutput() *processOutput {
	return &processOutput{changed: make(chan struct{})}
}

func (o *processOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n, err := o.buffer.Write(data)
	close(o.changed)
	o.changed = make(chan struct{})
	return n, err
}

func (o *processOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.String()
}

func (o *processOutput) Count(fragments ...string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return countMatchingLines(o.buffer.String(), fragments)
}

func (o *processOutput) WaitForCount(
	ctx context.Context,
	count int,
	fragments ...string,
) error {
	for {
		o.mu.Lock()
		got := countMatchingLines(o.buffer.String(), fragments)
		changed := o.changed
		snapshot := o.buffer.String()
		o.mu.Unlock()
		if got >= count {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf(
				"wait for %d log line(s) containing %q: got %d: %w\nlogs:\n%s",
				count, fragments, got, ctx.Err(), snapshot,
			)
		case <-changed:
		}
	}
}

func countMatchingLines(output string, fragments []string) int {
	count := 0
	for _, line := range strings.Split(output, "\n") {
		matches := true
		for _, fragment := range fragments {
			if !strings.Contains(line, fragment) {
				matches = false
				break
			}
		}
		if matches {
			count++
		}
	}
	return count
}
