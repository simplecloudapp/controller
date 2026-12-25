package main

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	controllerNats "controller-v2/internal/nats"
)

func TestInitSharedValkeyClientUsesOnlyExplicitModes(t *testing.T) {
	for _, name := range []string{
		"VALKEY_URL",
		"VALKEY_PASSWORD",
		"VALKEY_SENTINEL_MASTER_SET",
		"VALKEY_SENTINEL_ADDRESSES",
		"VALKEY_SENTINEL_PASSWORD",
	} {
		t.Setenv(name, "")
	}

	client, err := initSharedValkeyClient(t.Context())
	if err != nil {
		t.Fatalf("unconfigured initSharedValkeyClient() error = %v", err)
	}
	if client != nil {
		client.Close()
		t.Fatal("unconfigured initSharedValkeyClient() returned a client")
	}

	t.Setenv("VALKEY_URL", "redis://127.0.0.1:1")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	client, err = initSharedValkeyClient(ctx)
	if client != nil {
		client.Close()
		t.Fatal("configured initSharedValkeyClient() returned a client after connection failure")
	}
	if err == nil {
		t.Fatal("configured initSharedValkeyClient() error = nil, want connection failure")
	}
	if !strings.Contains(err.Error(), "connect configured Valkey") {
		t.Fatalf("configured initSharedValkeyClient() error = %q, want configuration context", err)
	}

	t.Setenv("VALKEY_URL", "")
	t.Setenv("VALKEY_PASSWORD", "orphaned-secret")
	client, err = initSharedValkeyClient(t.Context())
	if client != nil {
		client.Close()
		t.Fatal("partial Valkey configuration returned a client")
	}
	if err == nil {
		t.Fatal("partial Valkey configuration selected memory mode, want configuration failure")
	}
}

func TestInitSharedValkeyClientRejectsMalformedSentinelAddresses(t *testing.T) {
	for _, name := range []string{
		"VALKEY_URL",
		"VALKEY_PASSWORD",
		"VALKEY_SENTINEL_MASTER_SET",
		"VALKEY_SENTINEL_PASSWORD",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("VALKEY_SENTINEL_ADDRESSES", " , ")

	client, err := initSharedValkeyClient(t.Context())
	if client != nil {
		client.Close()
		t.Fatal("malformed Sentinel configuration returned a client")
	}
	if err == nil {
		t.Fatal("malformed Sentinel configuration selected memory mode, want validation failure")
	}
}

func TestStartControllerLoopReportsCompletion(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	done := startControllerLoop(t.Context(), natsConsumerModeEnabled, controllerLoopFunc(func(context.Context) {
		close(started)
		<-release
	}))

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("controller loop did not start")
	}
	select {
	case <-done:
		t.Fatal("controller loop reported completion while still running")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("controller loop did not report completion")
	}
}

type controllerLoopFunc func(context.Context)

func (f controllerLoopFunc) RunLoop(ctx context.Context) { f(ctx) }

func TestLoadNATSConsumerMode(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		want    natsConsumerMode
		wantErr bool
	}{
		{
			name: "default enabled",
			want: natsConsumerModeEnabled,
		},
		{
			name: "enabled",
			env:  "enabled",
			want: natsConsumerModeEnabled,
		},
		{
			name: "disabled",
			env:  "disabled",
			want: natsConsumerModeDisabled,
		},
		{
			name: "normalizes whitespace and case",
			env:  " DISABLED ",
			want: natsConsumerModeDisabled,
		},
		{
			name:    "rejects invalid mode",
			env:     "analytics-only",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NATS_CONSUMER_MODE", tt.env)

			got, err := loadNATSConsumerMode()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("loadNATSConsumerMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadControllerID(t *testing.T) {
	t.Setenv("CONTROLLER_ID", " smoke-controller ")

	got, err := loadControllerID()
	if err != nil {
		t.Fatal(err)
	}
	if got != "smoke-controller" {
		t.Errorf("controller ID = %q; want %q", got, "smoke-controller")
	}
}

func TestLoadLoopConfigRejectsInvalidOverrides(t *testing.T) {
	t.Setenv("CONTROLLER_LOOP_INTERVAL", "-1s")
	t.Setenv("CONTROLLER_LEADER_EVERY_TICKS", "zero")

	if _, err := loadLoopConfig(); err == nil {
		t.Fatal("invalid loop overrides returned nil error")
	}
}

func TestLoadTargetedVersionSyncEnabled(t *testing.T) {
	enabled, err := loadTargetedVersionSyncEnabled()
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("targeted version sync default = disabled; want enabled")
	}

	t.Setenv("TARGETED_VERSION_SYNC_ENABLED", "false")
	enabled, err = loadTargetedVersionSyncEnabled()
	if err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("targeted version sync override = enabled; want disabled")
	}
}

func TestLoadRuntimeConfigOrFatal(t *testing.T) {
	t.Setenv("NATS_CONSUMER_MODE", "disabled")
	t.Setenv("NATS_INBOX_MODE", "strict")
	t.Setenv("CONTROLLER_LOOP_INTERVAL", "250ms")
	t.Setenv("CONTROLLER_LEADER_EVERY_TICKS", "3")
	t.Setenv("TARGETED_VERSION_SYNC_ENABLED", "false")
	t.Setenv("AUDIT_RETENTION_DAYS", "30")
	t.Setenv("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")

	config := loadRuntimeConfigOrFatal()
	if config.inboxMode != controllerNats.InboxModeStrict {
		t.Errorf("NATS inbox mode = %q; want %q", config.inboxMode, controllerNats.InboxModeStrict)
	}

	if config.natsConsumerMode != natsConsumerModeDisabled {
		t.Errorf("NATS consumer mode = %q; want %q", config.natsConsumerMode, natsConsumerModeDisabled)
	}
	if config.loopConfig.TickInterval != 250*time.Millisecond {
		t.Errorf("tick interval = %s; want 250ms", config.loopConfig.TickInterval)
	}
	if config.loopConfig.LeaderEveryTicks != 3 {
		t.Errorf("leader cadence = %d; want 3", config.loopConfig.LeaderEveryTicks)
	}
	if config.targetedVersionSyncEnabled {
		t.Error("targeted version sync = enabled; want disabled")
	}
	if config.environmentVariableCipher == nil {
		t.Fatal("environment-variable cipher is nil")
	}
	if config.auditRetentionDays != 30 {
		t.Errorf("audit retention = %d days; want 30", config.auditRetentionDays)
	}
}

type auditRetentionCutoffRecorder struct {
	cutoffs []time.Time
}

func (r *auditRetentionCutoffRecorder) DeleteAuditEventsOlderThan(
	_ context.Context,
	arg db.DeleteAuditEventsOlderThanParams,
) (int64, error) {
	r.cutoffs = append(r.cutoffs, arg.Cutoff.Time)
	return 0, nil
}

type auditRetentionFixedClock time.Time

func (c auditRetentionFixedClock) Now() time.Time { return time.Time(c) }

func TestAuditRetentionJobDeletesWithTheConfiguredDays(t *testing.T) {
	now := time.Date(2026, time.October, 9, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		env  string
		days int
	}{
		{env: "", days: 90},
		{env: "30", days: 30},
		{env: "0", days: 90},
	} {
		t.Run(test.env, func(t *testing.T) {
			t.Setenv("NATS_CONSUMER_MODE", "")
			t.Setenv("NATS_INBOX_MODE", "")
			t.Setenv("CONTROLLER_LOOP_INTERVAL", "")
			t.Setenv("CONTROLLER_LEADER_EVERY_TICKS", "")
			t.Setenv("TARGETED_VERSION_SYNC_ENABLED", "")
			t.Setenv("AUDIT_RETENTION_DAYS", test.env)
			t.Setenv("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")

			queries := &auditRetentionCutoffRecorder{}
			job := newAuditRetentionJob(loadRuntimeConfigOrFatal(), queries, auditRetentionFixedClock(now))
			if _, err := job.RunIfDue(t.Context()); err != nil {
				t.Fatalf("RunIfDue() error = %v", err)
			}
			want := now.AddDate(0, 0, -test.days)
			if len(queries.cutoffs) == 0 || !queries.cutoffs[0].Equal(want) {
				t.Errorf("retention cutoffs = %v; want first cutoff %v", queries.cutoffs, want)
			}
		})
	}
}

func TestLoadEnvironmentVariableCipherRejectsMissingAndMalformedKeys(t *testing.T) {
	for _, value := range []string{"", "not-base64", "c2hvcnQ="} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY", value)
			if _, err := loadEnvironmentVariableCipher(); err == nil {
				t.Fatal("loadEnvironmentVariableCipher() error = nil")
			}
		})
	}
}

func TestNewTargetedVersionSyncJob(t *testing.T) {
	if job := newTargetedVersionSyncJob(false, nil); job != nil {
		t.Fatal("disabled targeted version sync created a job")
	}
	if job := newTargetedVersionSyncJob(true, nil); job == nil {
		t.Fatal("enabled targeted version sync did not create a job")
	}
}

func TestInitJWTVerifierDisablesJWTWithoutAuthServerURL(t *testing.T) {
	t.Setenv("AUTH_SERVER_URL", "")

	verifier := initJWTVerifier()
	authenticator := auth.NewNetworkCredentialAuthenticator(nil, nil, verifier)

	if authenticator.HasJWTVerifier() {
		t.Fatal("HasJWTVerifier() = true without AUTH_SERVER_URL, want false")
	}
}

func TestSetupDatabaseFreesTheSlotOfAConnectionAttemptThatGetsNoAnswer(t *testing.T) {
	const callerDeadline = 100 * time.Millisecond
	const slack = time.Second
	address, accepted := startServerThatNeverAnswers(t)

	t.Setenv("DATABASE_URL", "postgres://controller@"+address+"/controller?sslmode=disable&pool_max_conns=1")
	pool, _, err := setupDatabase(t.Context())
	if err != nil {
		t.Fatalf("setupDatabase() error = %v", err)
	}
	defer pool.Close()

	firstCtx, cancelFirst := context.WithTimeout(t.Context(), callerDeadline)
	defer cancelFirst()
	if err := pool.Ping(firstCtx); err == nil {
		t.Fatal("Ping() against a server that never answers succeeded")
	}
	waitForConnection(t, accepted, slack, "the first connection attempt never reached the server")

	secondCtx, cancelSecond := context.WithTimeout(t.Context(), databaseConnectTimeout+2*slack)
	defer cancelSecond()
	go func() { _ = pool.Ping(secondCtx) }()
	waitForConnection(t, accepted, databaseConnectTimeout+slack,
		"no second connection attempt: the unanswered first attempt still holds the only pool slot")
}

func startServerThatNeverAnswers(t *testing.T) (address string, accepted <-chan struct{}) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	// Accepted connections stay open until cleanup: closing one would end the
	// client's attempt and free its slot before the connect timeout.
	var mu sync.Mutex
	var openConnections []net.Conn
	acceptedSignals := make(chan struct{}, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			openConnections = append(openConnections, conn)
			mu.Unlock()
			acceptedSignals <- struct{}{}
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range openConnections {
			_ = conn.Close()
		}
	})
	return listener.Addr().String(), acceptedSignals
}

func waitForConnection(t *testing.T, accepted <-chan struct{}, timeout time.Duration, failure string) {
	t.Helper()
	select {
	case <-accepted:
	case <-time.After(timeout):
		t.Fatal(failure)
	}
}

func TestCloseWhenAllDoneWaitsForEveryChannel(t *testing.T) {
	for first, name := range []string{"loop stops first", "relay stops first"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				done := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
				allDone := closeWhenAllDone(done[0], done[1])

				close(done[first])
				synctest.Wait()
				select {
				case <-allDone:
					t.Fatal("shutdown continued with one worker still running")
				default:
				}

				close(done[1-first])
				synctest.Wait()
				select {
				case <-allDone:
				default:
					t.Fatal("shutdown did not continue after both workers stopped")
				}
			})
		})
	}
}
