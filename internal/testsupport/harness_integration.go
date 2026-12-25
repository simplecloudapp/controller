//go:build integration

// Package testsupport provides real infrastructure for integration tests.
package testsupport

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	dockerclient "github.com/moby/moby/client"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/testcontainers/testcontainers-go"
	natscontainer "github.com/testcontainers/testcontainers-go/modules/nats"
	postgrescontainer "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	postgresImage   = "postgres:17-alpine"
	natsImage       = "nats:2-alpine"
	databaseName    = "controller_tests"
	templateDBName  = "controller_migrated_template"
	containerWait   = time.Minute
	resourceCleanup = 20 * time.Second
)

// DBTX lets a service start a transaction on a pool or a savepoint inside a test transaction.
type DBTX interface {
	Begin(context.Context) (pgx.Tx, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Environment owns one migrated PostgreSQL container and one real NATS
// container for a test binary. Start it once from TestMain.
type Environment struct {
	postgres *postgrescontainer.PostgresContainer
	nats     *natscontainer.NATSContainer
	database *Database
	natsConn *nats.Conn
	natsURL  string
	nextDB   atomic.Uint64
}

// Database is a connection pool backed by the migrated test schema.
type Database struct {
	pool *pgxpool.Pool
	url  string
}

// EnvironmentConfig controls optional real-infrastructure behavior.
type EnvironmentConfig struct {
	NATSUserPublicKey string
}

// Start creates the shared integration-test environment.
func Start(ctx context.Context) (*Environment, error) {
	return StartWithConfig(ctx, EnvironmentConfig{})
}

// StartWithConfig creates the shared integration-test environment with
// optional protocol authentication required by independently booted clients.
func StartWithConfig(ctx context.Context, config EnvironmentConfig) (*Environment, error) {
	if !flag.Parsed() {
		flag.Parse()
	}
	if testing.Short() {
		return nil, errors.New("integration harness disabled by -short; use make test-fast")
	}
	if err := requireDocker(ctx); err != nil {
		return nil, err
	}

	env := new(Environment)
	if err := env.startPostgres(ctx); err != nil {
		return nil, errors.Join(err, env.closeAfterStartFailure())
	}
	if err := env.startNATS(ctx, config.NATSUserPublicKey); err != nil {
		return nil, errors.Join(err, env.closeAfterStartFailure())
	}
	return env, nil
}

// DB returns the default database handle. Tests should normally isolate writes
// with Transaction.
func (e *Environment) DB() DBTX {
	return e.database.pool
}

// DB returns the cloned database's narrow query handle.
func (d *Database) DB() DBTX {
	return d.pool
}

// Pool returns the cloned database pool for integration tests that exercise
// code responsible for beginning and committing its own transactions.
func (d *Database) Pool() *pgxpool.Pool {
	return d.pool
}

// URL returns the connection string for independently booted test processes.
func (d *Database) URL() string {
	return d.url
}

// NATS returns the shared connection to the real NATS test container.
func (e *Environment) NATS() *nats.Conn {
	return e.natsConn
}

// NATSURL returns the connection string for independently booted test
// processes.
func (e *Environment) NATSURL() string {
	return e.natsURL
}

// Transaction runs fn in a transaction that is always rolled back.
func (e *Environment) Transaction(ctx context.Context, fn func(DBTX) error) (err error) {
	tx, err := e.database.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin test transaction: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), resourceCleanup)
		defer cancel()
		if rollbackErr := tx.Rollback(rollbackCtx); rollbackErr != nil &&
			!errors.Is(rollbackErr, pgx.ErrTxClosed) {
			err = errors.Join(err, fmt.Errorf("roll back test transaction: %w", rollbackErr))
		}
	}()

	return fn(tx)
}

// CloneDatabase creates an isolated database from the migrated template.
// Use this only for tests that need multiple independently committed
// connections, such as leader-election tests.
func (e *Environment) CloneDatabase(ctx context.Context) (*Database, func() error, error) {
	sequence := e.nextDB.Add(1)
	name := "controller_clone_" + strconv.Itoa(os.Getpid()) + "_" + strconv.FormatUint(sequence, 10)
	createSQL := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize() +
		" TEMPLATE " + pgx.Identifier{templateDBName}.Sanitize()
	if _, err := e.database.pool.Exec(ctx, createSQL); err != nil {
		return nil, nil, fmt.Errorf("clone migrated database: %w", err)
	}

	database, err := connectDatabase(ctx, e.postgres, name)
	if err != nil {
		_ = e.dropDatabase(context.Background(), name)
		return nil, nil, err
	}
	cleanup := func() error {
		database.pool.Close()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), resourceCleanup)
		defer cancel()
		return e.dropDatabase(cleanupCtx, name)
	}
	return database, cleanup, nil
}

// Close releases the shared NATS connection, database pool, and containers.
func (e *Environment) Close(ctx context.Context) error {
	if e.natsConn != nil && !e.natsConn.IsClosed() {
		e.natsConn.Close()
	}
	if e.database != nil {
		e.database.pool.Close()
	}

	var errs []error
	if e.nats != nil {
		if err := e.nats.Terminate(ctx); err != nil {
			errs = append(errs, fmt.Errorf("terminate NATS: %w", err))
		}
	}
	if e.postgres != nil {
		if err := e.postgres.Terminate(ctx); err != nil {
			errs = append(errs, fmt.Errorf("terminate PostgreSQL: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (e *Environment) startPostgres(ctx context.Context) error {
	container, err := postgrescontainer.Run(
		ctx,
		postgresImage,
		postgrescontainer.WithDatabase(databaseName),
		postgrescontainer.WithUsername("postgres"),
		postgrescontainer.WithPassword("postgres"),
		postgrescontainer.WithSQLDriver("pgx"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(containerWait),
		),
	)
	if err != nil {
		return fmt.Errorf("start PostgreSQL container: %w", err)
	}
	e.postgres = container

	databaseURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return fmt.Errorf("get PostgreSQL connection string: %w", err)
	}
	if err := migrate(ctx, databaseURL); err != nil {
		return err
	}
	if err := container.Snapshot(
		ctx,
		postgrescontainer.WithSnapshotName(templateDBName),
	); err != nil {
		return fmt.Errorf("snapshot migrated database: %w", err)
	}
	if err := container.Restore(
		ctx,
		postgrescontainer.WithSnapshotName(templateDBName),
	); err != nil {
		return fmt.Errorf("create shared database from migrated template: %w", err)
	}
	e.database, err = connectDatabase(ctx, container, databaseName)
	return err
}

func (e *Environment) startNATS(ctx context.Context, userPublicKey string) error {
	options, err := natsContainerOptions(userPublicKey)
	if err != nil {
		return err
	}
	container, err := natscontainer.Run(ctx, natsImage, options...)
	if err != nil {
		return fmt.Errorf("start NATS container: %w", err)
	}
	e.nats = container

	connectionURL, err := container.ConnectionString(ctx)
	if err != nil {
		return fmt.Errorf("get NATS connection string: %w", err)
	}
	e.natsURL = connectionURL
	e.natsConn, err = connectTestNATS(ctx, connectionURL)
	if err != nil {
		return fmt.Errorf("connect to NATS: %w", err)
	}
	return nil
}

func natsContainerOptions(userPublicKey string) ([]testcontainers.ContainerCustomizer, error) {
	if userPublicKey == "" {
		return nil, nil
	}
	if !nkeys.IsValidPublicUserKey(userPublicKey) {
		return nil, fmt.Errorf("invalid NATS user public key %q", userPublicKey)
	}
	config := fmt.Sprintf(`
listen: 0.0.0.0:4222
authorization {
  users: [
    { user: "integration", password: "integration" }
    { nkey: %q }
  ]
}
no_auth_user: "integration"
`, userPublicKey)
	return []testcontainers.ContainerCustomizer{
		natscontainer.WithConfigFile(strings.NewReader(config)),
	}, nil
}

func requireDocker(ctx context.Context) error {
	client, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err == nil {
		defer client.Close()
		_, err = client.Ping(ctx, dockerclient.PingOptions{})
	}
	if err != nil {
		return fmt.Errorf(
			"Docker unavailable — use make test-fast (cannot run the full tier): %w",
			err,
		)
	}
	return nil
}

func connectDatabase(
	ctx context.Context,
	container *postgrescontainer.PostgresContainer,
	name string,
) (*Database, error) {
	rawURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, fmt.Errorf("get PostgreSQL connection string: %w", err)
	}
	databaseURL, err := replaceDatabaseName(rawURL, name)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Database{pool: pool, url: databaseURL}, nil
}

func replaceDatabaseName(rawURL, name string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse PostgreSQL connection string: %w", err)
	}
	parsed.Path = "/" + name
	return parsed.String(), nil
}

func migrate(ctx context.Context, databaseURL string) error {
	dbmate, err := exec.LookPath("dbmate")
	if err != nil {
		return errors.New("dbmate is required for integration tests; install it and retry")
	}
	migrations, err := migrationsDirectory()
	if err != nil {
		return err
	}
	command := exec.CommandContext(
		ctx,
		dbmate,
		"--url", databaseURL,
		"--migrations-dir", migrations,
		"--no-dump-schema",
		"up",
	)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("apply migrations with dbmate: %w\n%s", err, output)
	}
	return nil
}

func migrationsDirectory() (string, error) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("locate integration harness source")
	}
	directory := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations"))
	info, err := os.Stat(directory)
	if err != nil {
		return "", fmt.Errorf("locate migrations: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("migration path %q is not a directory", directory)
	}
	return directory, nil
}

func (e *Environment) dropDatabase(ctx context.Context, name string) error {
	dropSQL := "DROP DATABASE IF EXISTS " + pgx.Identifier{name}.Sanitize() + " WITH (FORCE)"
	if _, err := e.database.pool.Exec(ctx, dropSQL); err != nil {
		return fmt.Errorf("drop cloned database: %w", err)
	}
	return nil
}

func (e *Environment) closeAfterStartFailure() error {
	ctx, cancel := context.WithTimeout(context.Background(), resourceCleanup)
	defer cancel()
	return e.Close(ctx)
}
