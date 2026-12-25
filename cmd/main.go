// Package main runs the SimpleCloud controller process.
package main

import (
	"context"
	"controller-v2/internal/app"
	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/clock"
	"controller-v2/internal/communicator"
	"controller-v2/internal/controller"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/election"
	"controller-v2/internal/environmentvariables"
	"controller-v2/internal/events"
	"controller-v2/internal/idgen"
	"controller-v2/internal/leader"
	"controller-v2/internal/logger"
	"controller-v2/internal/metrics"
	controllerNats "controller-v2/internal/nats"
	"controller-v2/internal/network/assigner"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/player"
	"controller-v2/internal/presence"
	"controller-v2/internal/reconciliation"
	"controller-v2/internal/server"
	"controller-v2/internal/serverhost"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/web"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"
	"strconv"
	"strings"
	"time"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	natsgo "github.com/nats-io/nats.go"
	"github.com/valkey-io/valkey-go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"gopkg.in/natefinch/lumberjack.v2"
)

type natsConsumerMode string

const (
	natsConsumerModeEnabled  natsConsumerMode = "enabled"
	natsConsumerModeDisabled natsConsumerMode = "disabled"
)

type runtimeConfig struct {
	natsConsumerMode           natsConsumerMode
	inboxMode                  controllerNats.InboxMode
	loopConfig                 app.LoopConfig
	targetedVersionSyncEnabled bool
	environmentVariableCipher  *environmentvariables.Cipher
	auditRetentionDays         int
}

type natsConsumerDependencies struct {
	inboxMode            controllerNats.InboxMode
	networkScopeFactory  networkscope.Factory
	natsManager          *controllerNats.ConnectionManager
	metricsStore         cache.MetricsStore
	metadataStore        cache.MetadataStore
	batchWriter          *clickhouse.BatchWriter
	eventPublisher       *events.EventPublisher
	telemetry            telemetry.Telemetry
	playerNatsHandler    *player.NatsHandler
	networkAuthenticator *auth.NetworkCredentialAuthenticator
	queries              *db.Queries
	loop                 *app.Loop
}

type controllerRuntimeDependencies struct {
	controllerID              string
	config                    runtimeConfig
	sharedValkeyClient        valkey.Client
	natsManager               *controllerNats.ConnectionManager
	metricsStore              cache.MetricsStore
	metadataStore             cache.MetadataStore
	serverStatusSnapshotCache cache.Store
	batchWriter               *clickhouse.BatchWriter
	logsRepository            *clickhouse.LogsRepository
	metricsBackend            metrics.Backend
	telemetry                 telemetry.Telemetry
}

type controllerCoreServices struct {
	dbPool                      *pgxpool.Pool
	queries                     *db.Queries
	networkScopeFactory         networkscope.Factory
	networkAuthenticator        *auth.NetworkCredentialAuthenticator
	eventPublisher              *events.EventPublisher
	controllerManager           *controller.Manager
	leaderElection              *election.LeaderElection
	controllerAssigner          *assigner.ControllerAssigner
	stopRequestDispatcher       *communicator.StopRequestDispatcher
	manualWorkflowDispatcher    *communicator.ManualWorkflowDispatcher
	serverhostRestartDispatcher *communicator.ServerhostRestartDispatcher
	serverHostCommunicator      *communicator.NatsServerHostCommunicator
	serverDeleter               *server.Deleter
}

type playerRuntimeServices struct {
	service            *player.Service
	natsHandler        *player.NatsHandler
	presenceReconciler *presence.Executor
}

func (m natsConsumerMode) Enabled() bool {
	return m == natsConsumerModeEnabled
}

func loadNATSConsumerMode() (natsConsumerMode, error) {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("NATS_CONSUMER_MODE")))
	if value == "" {
		return natsConsumerModeEnabled, nil
	}

	switch natsConsumerMode(value) {
	case natsConsumerModeEnabled:
		return natsConsumerModeEnabled, nil
	case natsConsumerModeDisabled:
		return natsConsumerModeDisabled, nil
	default:
		return "", fmt.Errorf("NATS_CONSUMER_MODE must be %q or %q, got %q", natsConsumerModeEnabled, natsConsumerModeDisabled, value)
	}
}

func main() {
	// Load .env before initializing services (use fmt.Printf for errors)
	if err := godotenv.Load(); err != nil {
		fmt.Printf("Warning: Error loading .env file: %v\n", err)
	}

	// Resolve the controller identity before initializing the logger.
	controllerID, err := loadControllerID()
	if err != nil {
		fmt.Printf("Failed to get hostname: %v\n", err)
		os.Exit(1)
	}

	startPprofServer()
	runController(controllerID)
}

func startPprofServer() {
	if os.Getenv("PPROF_ENABLED") == "true" {
		go func() {
			addr := os.Getenv("PPROF_ADDR")
			if addr == "" {
				addr = "localhost:6060"
			}
			fmt.Printf("pprof profiling enabled on %s\n", addr)
			log.Println(http.ListenAndServe(addr, nil))
		}()
	}
}

func runController(controllerID string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Initialize ClickHouse
	// Uses fmt.Printf for errors since logger isn't ready yet
	clickhouseClient, batchWriter, logsRepository, metricsBackend := initClickHouse(ctx)
	if clickhouseClient != nil {
		defer closeAndLog(clickhouseClient.Close, "Failed to close ClickHouse client", logger.ErrorWithError)
	}
	if batchWriter != nil {
		defer closeAndLog(batchWriter.Close, "Failed to close ClickHouse batch writer", logger.ErrorWithError)
	}

	// Initialize logger with all writers (stdout + rotating file)
	logFile := &lumberjack.Logger{
		Filename:   "./controller.log",
		MaxSize:    25, // megabytes
		MaxBackups: 2,
		MaxAge:     3, // days
		Compress:   true,
	}
	defer closeAndLog(logFile.Close, "Failed to close controller log file", logger.ErrorWithError)

	logger.InitializeWithMultipleWriters("info", os.Stdout, logFile)

	logger.SetRateLimitInterval("leadership_maintenance", 5*time.Minute)
	logger.SetRateLimitInterval("leadership_retry", 5*time.Minute)
	logger.SetRateLimitInterval("controller_loop", 5*time.Minute)

	// Set controller ID on logger now that it's initialized
	logger.SetControllerID(controllerID)

	runtimeConfig := loadRuntimeConfigOrFatal()
	logger.Info("NATS consumer mode configured",
		zap.String("mode", string(runtimeConfig.natsConsumerMode)))

	telemetryProvider, telemetryInstance := initTelemetryOrFatal(ctx)
	defer telemetryProvider.Cleanup()

	sharedValkeyClient, err := initSharedValkeyClient(ctx)
	if err != nil {
		logger.FatalWithError("Configured Valkey is unavailable", err)
	}
	if sharedValkeyClient != nil {
		defer sharedValkeyClient.Close()
	}

	metricsStore := initMetrics(ctx, sharedValkeyClient)
	defer closeAndLog(metricsStore.Close, "Failed to close metrics store", logger.ErrorWithError)

	metadataStore := initMetadataStore(ctx, sharedValkeyClient)
	defer closeAndLog(metadataStore.Close, "Failed to close metadata store", logger.ErrorWithError)

	serverStatusSnapshotCache := initServerStatusSnapshotCache(ctx, sharedValkeyClient)
	if serverStatusSnapshotCache != nil {
		defer closeAndLog(serverStatusSnapshotCache.Close, "Failed to close server status snapshot cache", logger.ErrorWithError)
	}

	natsManager, err := createNatsConnection()
	if err != nil {
		logger.FatalWithError("Failed to create NATS connection", err)
	}
	// Normal shutdown drains before dependent stores close; Close is the fallback
	// for other returns and is harmless after a completed drain.
	defer natsManager.Close()

	runControllerRuntime(ctx, cancel, controllerRuntimeDependencies{
		controllerID:              controllerID,
		config:                    runtimeConfig,
		sharedValkeyClient:        sharedValkeyClient,
		natsManager:               natsManager,
		metricsStore:              metricsStore,
		metadataStore:             metadataStore,
		serverStatusSnapshotCache: serverStatusSnapshotCache,
		batchWriter:               batchWriter,
		logsRepository:            logsRepository,
		metricsBackend:            metricsBackend,
		telemetry:                 telemetryInstance,
	})
}

func runControllerRuntime(
	ctx context.Context,
	cancel context.CancelFunc,
	dependencies controllerRuntimeDependencies,
) {
	coreServices := initControllerCoreServices(ctx, dependencies)

	reconciliationExecutor := newReconciliationExecutor(dependencies, coreServices)

	responseCache := initResponseCache(ctx, dependencies.sharedValkeyClient)
	defer closeAndLog(responseCache.Close, "Failed to close response cache", logger.ErrorWithError)

	playerStore := initPlayerStore(dependencies.sharedValkeyClient)
	defer closeAndLog(playerStore.Close, "Failed to close player store", logger.ErrorWithError)
	playerServices := initPlayerRuntimeServices(dependencies, coreServices, playerStore)

	loop := newControllerLoop(dependencies, coreServices, reconciliationExecutor, playerServices)
	activateController(ctx, cancel, dependencies, coreServices, playerServices, responseCache, loop)
}

func initControllerCoreServices(
	ctx context.Context,
	dependencies controllerRuntimeDependencies,
) controllerCoreServices {
	dbPool, queries, err := setupDatabase(ctx)
	if err != nil {
		logger.FatalWithError("Database setup failed", err)
	}
	authCache := initAuthCache(ctx, dependencies.sharedValkeyClient)
	jwtVerifier := initJWTVerifier()
	networkAuthenticator := auth.NewNetworkCredentialAuthenticator(queries, authCache, jwtVerifier)
	networkScopeFactory := networkscope.NewFactory(dbPool, dependencies.serverStatusSnapshotCache)
	eventPublisher := events.NewEventPublisher(
		dependencies.natsManager,
		dependencies.metricsStore,
		networkstate.NewPrimaryCommitReporter(dbPool, dependencies.natsManager),
	)
	controllerManager := controller.NewManager(queries, dependencies.controllerID)
	leaderElection := election.NewLeaderElection(queries, dependencies.controllerID)
	controllerAssigner := assigner.NewControllerAssigner(queries, queries, dependencies.controllerID)

	inFlightTracker := communicator.NewInFlightTracker(10)
	stopRequestDispatcher := communicator.NewStopRequestDispatcher(dependencies.natsManager, inFlightTracker)
	manualWorkflowDispatcher := communicator.NewManualWorkflowDispatcher(dependencies.natsManager, inFlightTracker)
	serverhostRestartDispatcher := communicator.NewServerhostRestartDispatcher(dependencies.natsManager)
	serverHostCommunicator := communicator.NewNatsServerHostCommunicator(
		dependencies.natsManager,
		eventPublisher,
		inFlightTracker,
		stopRequestDispatcher,
	)
	serverHostCommunicator.StartCleanup()

	serverDeleter := server.NewDeleter(
		queries,
		dependencies.metricsStore,
		dependencies.metadataStore,
		server.WithServerStatusSnapshotCache(dependencies.serverStatusSnapshotCache),
		server.WithEventPublisher(eventPublisher),
	)
	dependencies.natsManager.RegisterDisconnectCallback(serverDeleter.OnNATSDisconnected)
	dependencies.natsManager.RegisterReconnectCallback(serverDeleter.OnNATSConnected)

	return controllerCoreServices{
		dbPool:                      dbPool,
		queries:                     queries,
		networkScopeFactory:         networkScopeFactory,
		networkAuthenticator:        networkAuthenticator,
		eventPublisher:              eventPublisher,
		controllerManager:           controllerManager,
		leaderElection:              leaderElection,
		controllerAssigner:          controllerAssigner,
		stopRequestDispatcher:       stopRequestDispatcher,
		manualWorkflowDispatcher:    manualWorkflowDispatcher,
		serverhostRestartDispatcher: serverhostRestartDispatcher,
		serverHostCommunicator:      serverHostCommunicator,
		serverDeleter:               serverDeleter,
	}
}

func newReconciliationExecutor(
	dependencies controllerRuntimeDependencies,
	coreServices controllerCoreServices,
) *reconciliation.Executor {
	queries := coreServices.queries
	return reconciliation.NewExecutor(
		dependencies.controllerID,
		coreServices.serverHostCommunicator,
		reconciliation.DatabaseDependencies{
			NetworkData:              queries,
			ControllerNetworks:       queries,
			ServerRegistration:       queries,
			RollingRestartCompleter:  queries,
			FailedManualStartCleaner: queries,
			ManualStartResolver:      queries,
		},
		coreServices.networkScopeFactory,
		dependencies.metricsStore,
		dependencies.telemetry,
		coreServices.serverDeleter,
	)
}

func initPlayerRuntimeServices(
	dependencies controllerRuntimeDependencies,
	coreServices controllerCoreServices,
	playerStore cache.PlayerStore,
) playerRuntimeServices {
	queries := coreServices.queries
	playerLists := dbscope.NewPlayerListQueries(coreServices.dbPool)
	playerService := player.NewService(player.DatabaseDependencies{
		ProfileHistory:   queries,
		Registration:     queries,
		Lookup:           queries,
		Counts:           playerLists,
		Lists:            playerLists,
		ClientSettings:   queries,
		SessionHistory:   queries,
		ActiveSessions:   queries,
		SessionLifecycle: queries,
		PropertyReader:   queries,
		PropertyWriter:   queries,
		Stats:            queries,
		Transactions:     coreServices.dbPool,
	}, playerStore, coreServices.eventPublisher)

	return playerRuntimeServices{
		service:     playerService,
		natsHandler: player.NewNatsHandler(dependencies.natsManager, playerService, coreServices.eventPublisher),
		presenceReconciler: presence.NewExecutor(
			dependencies.controllerID,
			queries,
			coreServices.networkScopeFactory,
			dependencies.metadataStore,
			playerStore,
			playerService,
			dependencies.natsManager,
		),
	}
}

func newControllerLoop(
	dependencies controllerRuntimeDependencies,
	coreServices controllerCoreServices,
	reconciliationExecutor *reconciliation.Executor,
	playerServices playerRuntimeServices,
) *app.Loop {
	targetedVersionSyncJob := newTargetedVersionSyncJob(
		dependencies.config.targetedVersionSyncEnabled,
		coreServices.queries,
	)
	auditRetentionJob := newAuditRetentionJob(dependencies.config, coreServices.queries, clock.System{})
	scheduledRestarts := server.NewScheduledRestarts(
		coreServices.queries,
		coreServices.networkScopeFactory,
		server.NewStopService(
			coreServices.stopRequestDispatcher,
			dependencies.metadataStore,
			coreServices.eventPublisher,
		),
		dependencies.metricsStore,
		clock.System{},
	)
	leaderTick := leader.NewTick(
		coreServices.controllerAssigner,
		coreServices.controllerManager,
		targetedVersionSyncJob,
		auditRetentionJob,
		scheduledRestarts,
	)
	return app.NewLoop(
		reconciliationExecutor,
		playerServices.presenceReconciler,
		coreServices.leaderElection,
		leaderTick,
		dependencies.telemetry,
		dependencies.config.loopConfig,
	)
}

func activateController(
	ctx context.Context,
	cancel context.CancelFunc,
	dependencies controllerRuntimeDependencies,
	coreServices controllerCoreServices,
	playerServices playerRuntimeServices,
	responseCache cache.Store,
	loop *app.Loop,
) {
	// The NATS drain still delivers messages after shutdown cancels ctx, so
	// the inbound handlers keep their own context until the drain has ended.
	handlerCtx, stopHandlers := context.WithCancel(context.WithoutCancel(ctx))
	defer stopHandlers()
	registerAndStartNATSConsumers(
		handlerCtx,
		ctx,
		dependencies.config.natsConsumerMode,
		natsConsumerDependencies{
			inboxMode:            dependencies.config.inboxMode,
			networkScopeFactory:  coreServices.networkScopeFactory,
			natsManager:          dependencies.natsManager,
			metricsStore:         dependencies.metricsStore,
			metadataStore:        dependencies.metadataStore,
			batchWriter:          dependencies.batchWriter,
			eventPublisher:       coreServices.eventPublisher,
			telemetry:            dependencies.telemetry,
			playerNatsHandler:    playerServices.natsHandler,
			networkAuthenticator: coreServices.networkAuthenticator,
			queries:              coreServices.queries,
			loop:                 loop,
		},
	)
	httpDone := startWebServer(
		ctx,
		coreServices.dbPool,
		coreServices.queries,
		coreServices.networkScopeFactory,
		dependencies.natsManager,
		dependencies.metricsStore,
		dependencies.metadataStore,
		dependencies.logsRepository,
		dependencies.metricsBackend,
		responseCache,
		playerServices.service,
		coreServices.eventPublisher,
		coreServices.stopRequestDispatcher,
		coreServices.manualWorkflowDispatcher,
		coreServices.serverhostRestartDispatcher,
		coreServices.networkAuthenticator,
		dependencies.sharedValkeyClient,
		dependencies.config.environmentVariableCipher,
	)

	loopDone := startControllerLoop(ctx, dependencies.config.natsConsumerMode, loop)
	relayDone := startNetworkStateRelay(ctx, dependencies, coreServices)
	workDone := closeWhenAllDone(loopDone, relayDone)
	clusterLeaver := controller.NewClusterLeaver(coreServices.dbPool, dependencies.natsManager, dependencies.controllerID)
	app.WaitForShutdown(cancel, workDone, httpDone, clusterLeaver, dependencies.natsManager)
}

func closeAndLog(closeFunc func() error, failureMessage string, reportError func(string, error)) {
	if err := closeFunc(); err != nil {
		reportError(failureMessage, err)
	}
}

func loadRuntimeConfigOrFatal() runtimeConfig {
	natsMode, err := loadNATSConsumerMode()
	if err != nil {
		logger.FatalWithError("Invalid NATS consumer mode", err)
	}
	inboxMode, err := controllerNats.ParseInboxMode(os.Getenv("NATS_INBOX_MODE"))
	if err != nil {
		logger.FatalWithError("Invalid NATS inbox mode", err)
	}
	loopConfig, err := loadLoopConfig()
	if err != nil {
		logger.FatalWithError("Invalid controller loop configuration", err)
	}
	targetedVersionSyncEnabled, err := loadTargetedVersionSyncEnabled()
	if err != nil {
		logger.FatalWithError("Invalid targeted version sync configuration", err)
	}
	environmentVariableCipher, err := loadEnvironmentVariableCipher()
	if err != nil {
		logger.FatalWithError("Invalid environment-variable encryption configuration", err)
	}
	return runtimeConfig{
		natsConsumerMode:           natsMode,
		inboxMode:                  inboxMode,
		loopConfig:                 loopConfig,
		targetedVersionSyncEnabled: targetedVersionSyncEnabled,
		environmentVariableCipher:  environmentVariableCipher,
		auditRetentionDays:         loadAuditRetentionDays(),
	}
}

// loadAuditRetentionDays never fails startup: an invalid value is logged and
// replaced by the default.
func loadAuditRetentionDays() int {
	days, err := audit.ParseRetentionDays(os.Getenv("AUDIT_RETENTION_DAYS"))
	if err != nil {
		logger.Warn("Invalid audit retention configuration; using the default",
			zap.Error(err),
			zap.Int("retention_days", days),
		)
	}
	return days
}

func loadEnvironmentVariableCipher() (*environmentvariables.Cipher, error) {
	encodedKey := strings.TrimSpace(os.Getenv("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY"))
	if encodedKey == "" {
		return nil, errors.New("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY is required")
	}
	cipher, err := environmentvariables.NewCipher(encodedKey)
	if err != nil {
		return nil, fmt.Errorf("ENVIRONMENT_VARIABLE_ENCRYPTION_KEY: %w", err)
	}
	return cipher, nil
}

func initTelemetryOrFatal(ctx context.Context) (*telemetry.Provider, telemetry.Telemetry) {
	telemetryProvider, err := telemetry.NewProvider(ctx)
	if err != nil {
		logger.FatalWithError("Failed to initialize telemetry provider", err)
	}

	if telemetryProvider.Enabled() {
		logger.Info("OpenTelemetry telemetry enabled")
	} else {
		logger.Info("OpenTelemetry telemetry disabled (OTEL_EXPORTER_OTLP_ENDPOINT not set)")
	}

	telemetryInstance, err := telemetry.NewTelemetry(telemetryProvider)
	if err != nil {
		logger.FatalWithError("Failed to create telemetry instance", err)
	}
	return telemetryProvider, telemetryInstance
}

type auditRetentionQueries interface {
	DeleteAuditEventsOlderThan(ctx context.Context, arg db.DeleteAuditEventsOlderThanParams) (int64, error)
}

type auditRetentionClock interface {
	Now() time.Time
}

func newAuditRetentionJob(
	config runtimeConfig,
	queries auditRetentionQueries,
	clock auditRetentionClock,
) *audit.RetentionJob {
	return audit.NewRetentionJob(queries, clock, audit.NewRetentionPolicy(config.auditRetentionDays))
}

func newTargetedVersionSyncJob(enabled bool, queries *db.Queries) leader.MaintenanceJob {
	if !enabled {
		return nil
	}
	return serverhost.NewTargetedVersionSyncJob(queries)
}

func registerAndStartNATSConsumers(
	handlerCtx context.Context,
	authCtx context.Context,
	mode natsConsumerMode,
	dependencies natsConsumerDependencies,
) {
	if !mode.Enabled() {
		logger.Info("Skipping inbound NATS consumers; NATS consumer mode disabled")
		logger.Info("Skipping NATS auth service; NATS consumers disabled")
		return
	}

	if err := registerNATSConsumers(
		handlerCtx,
		dependencies.networkScopeFactory,
		dependencies.natsManager,
		dependencies.metricsStore,
		dependencies.metadataStore,
		dependencies.batchWriter,
		dependencies.eventPublisher,
		dependencies.telemetry,
		dependencies.playerNatsHandler,
		dependencies.loop,
	); err != nil {
		logger.FatalWithError("Failed to register NATS consumers", err)
	}
	startAuthService(
		authCtx,
		dependencies.natsManager,
		dependencies.networkAuthenticator,
		dependencies.queries,
		dependencies.networkScopeFactory,
		dependencies.inboxMode,
	)
}

type controllerLoop interface {
	RunLoop(ctx context.Context)
}

func startControllerLoop(ctx context.Context, mode natsConsumerMode, loop controllerLoop) <-chan struct{} {
	done := make(chan struct{})
	if mode.Enabled() {
		go func() {
			defer close(done)
			loop.RunLoop(ctx)
		}()
		logger.InfoWithField("Application started", "status", "election and assignment loop running")
		return done
	}

	close(done)
	logger.Info("Skipping controller reconciliation loop; NATS consumers disabled")
	logger.InfoWithField("Application started", "status", "http server running with inbound NATS consumers disabled")
	return done
}

// startNetworkStateRelay relays the networks this controller owns. Owners are
// assigned only to controllers that run the loop, so the relay runs with it.
func startNetworkStateRelay(
	ctx context.Context,
	dependencies controllerRuntimeDependencies,
	coreServices controllerCoreServices,
) <-chan struct{} {
	done := make(chan struct{})
	if !dependencies.config.natsConsumerMode.Enabled() {
		close(done)
		return done
	}

	// Buffered so that announcements that arrive during a round start the
	// next round at once; what does not fit is dropped, and the timed round
	// covers it.
	announcedNetworkIDs := make(chan pgtype.UUID, 64)
	relay := networkstate.NewRelay(
		coreServices.dbPool,
		dependencies.natsManager,
		dependencies.metricsStore,
		clock.System{}.Now,
		dependencies.controllerID,
	)
	if err := networkstate.SubscribeToChangeAnnouncements(dependencies.natsManager, announcedNetworkIDs); err != nil {
		logger.Warn("network state change announcements not subscribed; the relay runs on its timer only",
			zap.Error(err))
	}
	go func() {
		defer close(done)
		relay.Run(ctx, announcedNetworkIDs)
	}()
	return done
}

// closeWhenAllDone starts a goroutine that closes the returned channel once
// every one of channels is closed.
func closeWhenAllDone(channels ...<-chan struct{}) <-chan struct{} {
	allDone := make(chan struct{})
	go func() {
		defer close(allDone)
		for _, done := range channels {
			<-done
		}
	}()
	return allDone
}

func loadControllerID() (string, error) {
	if controllerID := strings.TrimSpace(os.Getenv("CONTROLLER_ID")); controllerID != "" {
		return controllerID, nil
	}
	return os.Hostname()
}

func loadLoopConfig() (app.LoopConfig, error) {
	tickInterval, err := positiveDurationEnv("CONTROLLER_LOOP_INTERVAL")
	if err != nil {
		return app.LoopConfig{}, err
	}
	leaderEveryTicks, err := positiveIntEnv("CONTROLLER_LEADER_EVERY_TICKS")
	if err != nil {
		return app.LoopConfig{}, err
	}
	return app.LoopConfig{
		TickInterval:     tickInterval,
		LeaderEveryTicks: leaderEveryTicks,
	}, nil
}

func positiveDurationEnv(name string) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration, got %q", name, value)
	}
	return duration, nil
}

func positiveIntEnv(name string) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", name, value)
	}
	return number, nil
}

func loadTargetedVersionSyncEnabled() (bool, error) {
	value := strings.TrimSpace(os.Getenv("TARGETED_VERSION_SYNC_ENABLED"))
	if value == "" {
		return true, nil
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf(
			"TARGETED_VERSION_SYNC_ENABLED must be true or false, got %q",
			value,
		)
	}
	return enabled, nil
}

func initSharedValkeyClient(ctx context.Context) (valkey.Client, error) {
	rawSentinelAddresses := os.Getenv("VALKEY_SENTINEL_ADDRESSES")
	config := cache.ValkeyClientConfig{
		URL:               os.Getenv("VALKEY_URL"),
		Password:          os.Getenv("VALKEY_PASSWORD"),
		SentinelMasterSet: os.Getenv("VALKEY_SENTINEL_MASTER_SET"),
		SentinelAddresses: splitAndTrimCSV(rawSentinelAddresses),
		SentinelPassword:  os.Getenv("VALKEY_SENTINEL_PASSWORD"),
	}
	if rawSentinelAddresses != "" && len(config.SentinelAddresses) == 0 {
		return nil, fmt.Errorf("VALKEY_SENTINEL_ADDRESSES must contain at least one address")
	}

	if !hasValkeyConfiguration(config) {
		logger.Info("Valkey disabled; using in-memory cache stores")
		return nil, nil
	}

	client, err := cache.NewValkeyClient(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("connect configured Valkey: %w", err)
	}

	if config.SentinelMasterSet != "" {
		logger.Info("Shared Valkey client initialized with Sentinel support",
			zap.String("master_set", config.SentinelMasterSet),
			zap.Int("sentinel_count", len(config.SentinelAddresses)))
	} else {
		logger.Info("Shared Valkey client initialized")
	}

	return client, nil
}

func hasValkeyConfiguration(config cache.ValkeyClientConfig) bool {
	return config.URL != "" ||
		config.Password != "" ||
		config.SentinelMasterSet != "" ||
		len(config.SentinelAddresses) > 0 ||
		config.SentinelPassword != ""
}

func initMetrics(ctx context.Context, sharedClient valkey.Client) cache.MetricsStore {
	cacheConfig := cache.Config{
		ValkeyClient: sharedClient,
		DefaultTTL:   cache.DefaultMetricsRetention,
	}

	return cache.MustNewMetricsStore(ctx, cacheConfig)
}

func initMetadataStore(ctx context.Context, sharedClient valkey.Client) cache.MetadataStore {
	cacheConfig := cache.Config{
		ValkeyClient: sharedClient,
		DefaultTTL:   5 * time.Minute,
	}

	return cache.MustNewMetadataStore(ctx, cacheConfig)
}

func initResponseCache(ctx context.Context, sharedClient valkey.Client) cache.Store {
	cacheConfig := cache.Config{
		ValkeyClient: sharedClient,
		DefaultTTL:   5 * time.Second,
	}

	return cache.MustNewStore(ctx, cacheConfig)
}

func initServerStatusSnapshotCache(ctx context.Context, sharedClient valkey.Client) cache.Store {
	if sharedClient == nil {
		return nil
	}

	cacheConfig := cache.Config{
		ValkeyClient: sharedClient,
		DefaultTTL:   30 * time.Second,
	}

	return cache.MustNewStore(ctx, cacheConfig)
}

func initAuthCache(ctx context.Context, sharedClient valkey.Client) *cache.AuthCache {
	// Deleting a password also removes its entry. If that fails, the password
	// remains usable until the entry expires. We accept this five-minute window to
	// avoid a database lookup on every authentication.
	cacheConfig := cache.Config{
		ValkeyClient: sharedClient,
		DefaultTTL:   5 * time.Minute, // Cache valid credentials for 5 minutes
	}

	store, err := cache.NewStore(ctx, cacheConfig)
	if err != nil {
		logger.Warn("Failed to create auth cache store, auth caching disabled", zap.Error(err))
		return nil
	}

	logger.Info("Auth cache initialized")
	return cache.NewAuthCache(store, 5*time.Minute)
}

func initPlayerStore(sharedClient valkey.Client) cache.PlayerStore {
	if sharedClient == nil {
		logger.Info("Player store using in-memory cache (Valkey not configured)")
		return cache.NewMemoryPlayerStore()
	}

	logger.Info("Player store using Valkey cache")
	return cache.NewValkeyPlayerStore(sharedClient)
}

func splitAndTrimCSV(value string) []string {
	if value == "" {
		return nil
	}

	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		result = append(result, trimmed)
	}
	return result
}

func registerCleanupCompleteHandler(ctx context.Context, networkScopeFactory networkscope.Factory, natsManager *controllerNats.ConnectionManager, publisher *events.EventPublisher) error {
	cleanupCompleteHandler := server.NewCleanupCompleteHandler(networkScopeFactory, publisher)
	_, err := natsManager.QueueSubscribe("*.server.*.cleanup-complete", "controller-cleanup-complete-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.server.*.cleanup-complete", "controller-cleanup-complete-handlers", "cleanup_complete",
			func(handlerCtx context.Context, msg *natsgo.Msg) error {
				var cleanupCompleteEvent controllerv2.InternalServerCleanupCompleteEvent
				if err := proto.Unmarshal(msg.Data, &cleanupCompleteEvent); err != nil {
					return fmt.Errorf("unmarshal cleanup complete event: %w", err)
				}

				networkID, subjectServerID, err := parseServerEventSubject(msg.Subject, "cleanup-complete")
				if err != nil {
					return err
				}
				if subjectServerID != cleanupCompleteEvent.ServerId {
					return fmt.Errorf("subject server ID %s does not match payload server ID %s", subjectServerID, cleanupCompleteEvent.ServerId)
				}

				// Add business context to wide event (extract network ID from subject: network.server.id.cleanup-complete)
				if event := wideevent.FromContext(handlerCtx); event != nil {
					event.MessageType = "InternalServerCleanupCompleteEvent"
					event.ServerID = cleanupCompleteEvent.ServerId
					event.NetworkID = networkID
				}

				return cleanupCompleteHandler.Handle(handlerCtx, &cleanupCompleteEvent, networkID)
			}))
	if err != nil {
		return fmt.Errorf("failed to subscribe to cleanup complete events: %w", err)
	}
	return nil
}

func registerNATSConsumers(
	ctx context.Context,
	networkScopeFactory networkscope.Factory,
	natsManager *controllerNats.ConnectionManager,
	metricsStore cache.MetricsStore,
	metadataStore cache.MetadataStore,
	batchWriter *clickhouse.BatchWriter,
	publisher *events.EventPublisher,
	telemetry telemetry.Telemetry,
	playerNatsHandler *player.NatsHandler,
	loop *app.Loop,
) error {
	keepAliveSubscriber := serverhost.NewKeepAliveSubscriber(natsManager, networkScopeFactory)
	if err := keepAliveSubscriber.Subscribe(ctx); err != nil {
		return fmt.Errorf("subscribe serverhost keep-alive: %w", err)
	}

	if err := registerStatusHandler(ctx, networkScopeFactory, natsManager, metricsStore, metadataStore, publisher, telemetry); err != nil {
		return fmt.Errorf("register status handler: %w", err)
	}

	if err := registerHeapUsageHandler(ctx, networkScopeFactory, natsManager, metricsStore); err != nil {
		return fmt.Errorf("register heap usage handler: %w", err)
	}

	if err := registerLogsHandler(ctx, networkScopeFactory, natsManager, batchWriter, metadataStore); err != nil {
		return fmt.Errorf("register logs handler: %w", err)
	}

	if err := registerStoppedHandler(ctx, networkScopeFactory, natsManager, publisher, metadataStore); err != nil {
		return fmt.Errorf("register stopped handler: %w", err)
	}

	if err := registerStartingHandler(ctx, networkScopeFactory, natsManager, publisher, metadataStore); err != nil {
		return fmt.Errorf("register starting handler: %w", err)
	}

	if err := registerCleanupCompleteHandler(ctx, networkScopeFactory, natsManager, publisher); err != nil {
		return fmt.Errorf("register cleanup complete handler: %w", err)
	}

	// Register global player handlers (subscribes to all networks, filters by controller responsibility).
	if err := playerNatsHandler.RegisterGlobalHandlers(ctx); err != nil {
		return fmt.Errorf("register player handlers: %w", err)
	}

	if err := controller.SubscribeToClusterLeaveAnnouncements(natsManager, loop); err != nil {
		return fmt.Errorf("subscribe to cluster leave announcements: %w", err)
	}

	return nil
}

func registerStoppedHandler(ctx context.Context, networkScopeFactory networkscope.Factory, natsManager *controllerNats.ConnectionManager, publisher *events.EventPublisher, metadataStore cache.MetadataStore) error {
	stoppedHandler := server.NewStoppedHandler(networkScopeFactory, publisher, metadataStore)
	_, err := natsManager.QueueSubscribe("*.server.*.stopped", "controller-stopped-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.server.*.stopped", "controller-stopped-handlers", "server_stopped",
			func(handlerCtx context.Context, msg *natsgo.Msg) error {
				var stoppedEvent controllerv2.InternalServerStoppedEvent
				if err := proto.Unmarshal(msg.Data, &stoppedEvent); err != nil {
					return fmt.Errorf("unmarshal stopped event: %w", err)
				}

				networkID, subjectServerID, err := parseServerEventSubject(msg.Subject, "stopped")
				if err != nil {
					return err
				}
				if subjectServerID != stoppedEvent.ServerId {
					return fmt.Errorf("subject server ID %s does not match payload server ID %s", subjectServerID, stoppedEvent.ServerId)
				}

				// Add business context to wide event (extract network ID from subject: network.server.id.stopped)
				if event := wideevent.FromContext(handlerCtx); event != nil {
					event.MessageType = "InternalServerStoppedEvent"
					event.ServerID = stoppedEvent.ServerId
					event.NetworkID = networkID
				}

				return stoppedHandler.Handle(handlerCtx, &stoppedEvent, networkID)
			}))
	if err != nil {
		return fmt.Errorf("failed to subscribe to server stopped events: %w", err)
	}
	return nil
}

func registerStartingHandler(ctx context.Context, networkScopeFactory networkscope.Factory, natsManager *controllerNats.ConnectionManager, publisher *events.EventPublisher, metadataStore cache.MetadataStore) error {
	startingHandler := server.NewStartingHandler(networkScopeFactory, publisher, metadataStore)
	_, err := natsManager.QueueSubscribe("*.server.*.starting", "controller-starting-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.server.*.starting", "controller-starting-handlers", "server_starting",
			func(handlerCtx context.Context, msg *natsgo.Msg) error {
				var startingEvent controllerv2.InternalServerStartingEvent
				if err := proto.Unmarshal(msg.Data, &startingEvent); err != nil {
					return fmt.Errorf("unmarshal starting event: %w", err)
				}

				networkID, subjectServerID, err := parseServerEventSubject(msg.Subject, "starting")
				if err != nil {
					return err
				}
				if subjectServerID != startingEvent.ServerId {
					return fmt.Errorf("subject server ID %s does not match payload server ID %s", subjectServerID, startingEvent.ServerId)
				}

				// Add business context to wide event (extract network ID from subject: network.server.id.starting)
				if event := wideevent.FromContext(handlerCtx); event != nil {
					event.MessageType = "InternalServerStartingEvent"
					event.ServerID = startingEvent.ServerId
					event.NetworkID = networkID
				}

				return startingHandler.Handle(handlerCtx, &startingEvent, networkID)
			}))
	if err != nil {
		return fmt.Errorf("failed to subscribe to server starting events: %w", err)
	}
	return nil
}

func registerStatusHandler(
	ctx context.Context,
	networkScopeFactory networkscope.Factory,
	natsManager *controllerNats.ConnectionManager,
	store cache.MetricsStore,
	metadataStore cache.MetadataStore,
	publisher *events.EventPublisher,
	telemetry telemetry.Telemetry,
) error {
	statusHandler := server.NewStatusHandler(networkScopeFactory, store, metadataStore, publisher, telemetry)
	_, err := natsManager.QueueSubscribe("*.server.*.status", "controller-status-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.server.*.status", "controller-status-handlers", "server_status",
			func(handlerCtx context.Context, msg *natsgo.Msg) error {
				var serverStatusEvent controllerv2.ServerStatusEvent
				if err := proto.Unmarshal(msg.Data, &serverStatusEvent); err != nil {
					return fmt.Errorf("unmarshal status event: %w", err)
				}

				// Add business context to wide event (extract network ID from subject: network.server.id.status)
				if event := wideevent.FromContext(handlerCtx); event != nil {
					event.MessageType = "ServerStatusEvent"
					event.ServerID = serverStatusEvent.ServerId
					if networkID, _, err := parseServerEventSubject(msg.Subject, "status"); err == nil {
						event.NetworkID = networkID
					}
				}

				return statusHandler.Handle(handlerCtx, &serverStatusEvent, msg)
			}))
	if err != nil {
		return fmt.Errorf("failed to subscribe to server status: %w", err)
	}
	return nil
}

func registerHeapUsageHandler(
	ctx context.Context,
	networkScopeFactory networkscope.Factory,
	natsManager *controllerNats.ConnectionManager,
	store cache.MetricsStore,
) error {
	heapUsageHandler := server.NewHeapUsageHandler(networkScopeFactory, store)
	_, err := natsManager.QueueSubscribe("*.server.*.heap-usage", "controller-heap-usage-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.server.*.heap-usage", "controller-heap-usage-handlers", "server_heap_usage",
			func(handlerCtx context.Context, msg *natsgo.Msg) error {
				networkID, serverID, err := parseServerEventSubject(msg.Subject, "heap-usage")
				if err != nil {
					return err
				}

				if event := wideevent.FromContext(handlerCtx); event != nil {
					event.MessageType = "ServerHeapUsage"
					event.ServerID = serverID
					event.NetworkID = networkID
				}

				return heapUsageHandler.Handle(handlerCtx, networkID, serverID, msg.Data)
			}))
	if err != nil {
		return fmt.Errorf("failed to subscribe to server heap usage: %w", err)
	}
	return nil
}

func registerLogsHandler(ctx context.Context, networkScopeFactory networkscope.Factory, natsManager *controllerNats.ConnectionManager, batchWriter *clickhouse.BatchWriter, metadataStore cache.MetadataStore) error {
	if batchWriter == nil {
		logger.Info("Skipping server log subscription; ClickHouse disabled")
		return nil
	}

	logsHandler := server.NewLogsHandler(networkScopeFactory, batchWriter, metadataStore)
	return logsHandler.SubscribeToLogs(ctx, natsManager, "*")
}

func startAuthService(
	ctx context.Context,
	natsManager *controllerNats.ConnectionManager,
	networkAuthenticator *auth.NetworkCredentialAuthenticator,
	queries *db.Queries,
	networkScopeFactory networkscope.Factory,
	inboxMode controllerNats.InboxMode,
) {
	issuerPKey, isPresent := os.LookupEnv("NATS_ISSUER_PRIVATE_KEY")
	if !isPresent || issuerPKey == "" {
		logger.Fatal("NATS_ISSUER_PRIVATE_KEY environment variable is not set or empty")
	}

	authService := controllerNats.NewAuthService(natsManager, issuerPKey, networkAuthenticator, queries, networkScopeFactory, inboxMode)

	go authService.Start(ctx)
}

func startWebServer(
	ctx context.Context,
	dbPool *pgxpool.Pool,
	queries *db.Queries,
	networkScopeFactory networkscope.Factory,
	natsManager *controllerNats.ConnectionManager,
	metricsStore cache.MetricsStore,
	metadataStore cache.MetadataStore,
	logsRepository *clickhouse.LogsRepository,
	metricsBackend metrics.Backend,
	responseCache cache.Store,
	playerService *player.Service,
	publisher *events.EventPublisher,
	stopDispatcher server.StopRequestDispatcher,
	manualWorkflowDispatcher server.ManualWorkflowDispatcher,
	serverhostRestartDispatcher serverhost.RestartDispatcher,
	networkAuthenticator *auth.NetworkCredentialAuthenticator,
	sharedValkeyClient valkey.Client,
	environmentVariableCipher *environmentvariables.Cipher,
) <-chan struct{} {
	serverOptions := []web.HTTPServerOption{
		web.WithClock(clock.System{}),
		web.WithIDGenerator(idgen.NewCrypto()),
		web.WithEnvironmentVariableCipher(environmentVariableCipher),
	}
	if sharedValkeyClient != nil {
		serverOptions = append(
			serverOptions,
			web.WithReadinessCheck("valkey", valkeyReadinessCheck(sharedValkeyClient)),
		)
	}

	httpServer := web.NewHTTPServer(
		dbPool,
		web.HTTPServerDatabaseDependencies{
			NetworkReader:  queries,
			PasswordReader: queries,
		},
		networkScopeFactory,
		natsManager,
		metricsStore,
		metadataStore,
		logsRepository,
		metricsBackend,
		responseCache,
		networkAuthenticator,
		playerService,
		publisher,
		stopDispatcher,
		manualWorkflowDispatcher,
		serverhostRestartDispatcher,
		serverOptions...,
	)
	httpPort := getHTTPPort()
	logger.InfoWithField("HTTP server port configured", "port", httpPort)
	httpDone := make(chan struct{})
	go func() {
		defer close(httpDone)
		err := httpServer.Start(ctx, httpPort)
		if err == nil {
			return
		}
		if ctx.Err() == nil {
			logger.FatalWithError("Error starting HTTP server", err)
		}
		logger.ErrorWithError("HTTP server shutdown failed", err)
	}()
	return httpDone
}

func valkeyReadinessCheck(client valkey.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		return client.Do(ctx, client.B().Ping().Build()).Error()
	}
}

func getHTTPPort() string {
	if port := strings.TrimSpace(os.Getenv("HTTP_PORT")); port != "" {
		return port
	}
	return "1337"
}

// initJWTVerifier returns nil when AUTH_SERVER_URL is unset, which disables JWT
// authentication. It returns the interface rather than *auth.JWTVerifier so that
// this nil stays a nil interface; a nil pointer in the interface counts as enabled.
func initJWTVerifier() auth.JWTTokenVerifier {
	authServerURL := strings.TrimSpace(os.Getenv("AUTH_SERVER_URL"))
	if authServerURL == "" {
		logger.Info("AUTH_SERVER_URL not set, JWT authentication disabled")
		return nil
	}
	allowedURLs := []string{authServerURL}
	if configuredURLs := strings.TrimSpace(os.Getenv("AUTH_JWT_ALLOWED_URLS")); configuredURLs != "" {
		allowedURLs = strings.Split(configuredURLs, ",")
	}

	verifier, err := auth.NewJWTVerifier(authServerURL, allowedURLs)
	if err != nil {
		logger.FatalWithError("Invalid JWT authentication configuration", err)
	}
	logger.Info("JWT authentication enabled",
		zap.String("auth_server", authServerURL),
		zap.Strings("allowed_urls", allowedURLs))
	return verifier
}

func parseServerEventSubject(subject string, action string) (networkID string, serverID string, err error) {
	parts := strings.Split(subject, ".")
	if len(parts) != 4 || parts[1] != "server" || parts[3] != action || parts[0] == "" || parts[2] == "" {
		return "", "", fmt.Errorf("invalid subject format for %s: %s", action, subject)
	}

	return parts[0], parts[2], nil
}

func initClickHouse(ctx context.Context) (*clickhouse.Client, *clickhouse.BatchWriter, *clickhouse.LogsRepository, metrics.Backend) {
	cfg := clickhouse.LoadConfig()
	client, err := clickhouse.NewClient(ctx, cfg)
	if err != nil {
		// Use fmt.Printf since logger isn't ready yet
		fmt.Printf("Failed to initialize ClickHouse client: %v\n", err)
		return nil, nil, nil, nil
	}

	if client == nil || !client.Enabled() {
		fmt.Printf("ClickHouse logging disabled (CLICKHOUSE_DSN not set)\n")
		return nil, nil, nil, nil
	}

	fmt.Printf("ClickHouse logging enabled\n")

	batchWriter := clickhouse.NewBatchWriter(client)
	logsRepository := clickhouse.NewLogsRepository(client)
	metricsBackend := metrics.NewClickHouseOTELBackend(client.Conn(), cfg)

	return client, batchWriter, logsRepository, metricsBackend
}

// A connection attempt holds its pool slot until the attempt itself ends, even
// after the request that started it gave up. pgxpool's default limit for an
// attempt is two minutes, so a few unanswered attempts block every slot for
// that long. Five seconds is far above a normal connect, and a stuck attempt
// to one address gives up its slot after that.
const databaseConnectTimeout = 5 * time.Second

func setupDatabase(ctx context.Context) (*pgxpool.Pool, *db.Queries, error) {
	config, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		return nil, nil, err
	}
	config.ConnConfig.ConnectTimeout = databaseConnectTimeout
	dbpool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, nil, err
	}

	return dbpool, db.New(dbpool), nil
}

func createNatsConnection() (*controllerNats.ConnectionManager, error) {
	natsURL, isPresent := os.LookupEnv("NATS_URL")
	if !isPresent || natsURL == "" {
		logger.Fatal("NATS_URL environment variable is not set or empty")
	}

	natsUserNKeyFile, isPresent := os.LookupEnv("NATS_USER_NKEY_FILE")
	if !isPresent || natsUserNKeyFile == "" {
		logger.Fatal("NATS_USER_NKEY_FILE environment variable is not set or empty")
	}

	return controllerNats.Connect(natsURL, natsUserNKeyFile)
}
