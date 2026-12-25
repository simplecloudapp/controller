//go:build integration

package cache

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	playerStoreValkeyImage    = "valkey/valkey:8.1.9-alpine"
	playerStoreValkeyPort     = "6379/tcp"
	playerStoreSetupTimeout   = time.Minute
	playerStoreCleanupTimeout = 20 * time.Second
	playerStoreFlushTimeout   = 5 * time.Second
)

func TestValkeyPlayerStoreConformance(t *testing.T) {
	setupCtx, cancelSetup := context.WithTimeout(t.Context(), playerStoreSetupTimeout)
	defer cancelSetup()

	container, err := testcontainers.GenericContainer(setupCtx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        playerStoreValkeyImage,
			ExposedPorts: []string{playerStoreValkeyPort},
			WaitingFor: wait.ForListeningPort(playerStoreValkeyPort).
				WithStartupTimeout(playerStoreSetupTimeout),
		},
		Started: true,
	})
	if err != nil {
		if container != nil {
			err = errors.Join(err, terminatePlayerStoreValkeyContainer(container))
		}
		require.NoError(t, err, "start Valkey container")
	}
	t.Cleanup(func() {
		require.NoError(t, terminatePlayerStoreValkeyContainer(container))
	})

	host, err := container.Host(setupCtx)
	require.NoError(t, err, "resolve Valkey container host")
	port, err := container.MappedPort(setupCtx, playerStoreValkeyPort)
	require.NoError(t, err, "resolve Valkey container port")

	client, err := NewValkeyClient(setupCtx, ValkeyClientConfig{
		URL: net.JoinHostPort(host, port.Port()),
	})
	require.NoError(t, err, "construct production Valkey client")
	t.Cleanup(client.Close)

	runPlayerStoreConformanceTests(t, func(t *testing.T) PlayerStore {
		flushCtx, cancelFlush := context.WithTimeout(t.Context(), playerStoreFlushTimeout)
		defer cancelFlush()
		require.NoError(t,
			client.Do(flushCtx, client.B().Flushdb().Sync().Build()).Error(),
			"flush Valkey before conformance subtest",
		)
		return NewValkeyPlayerStore(client)
	})
	runPlayerServerInterleavingTests(t, client)
}

func terminatePlayerStoreValkeyContainer(container testcontainers.Container) error {
	cleanupCtx, cancelCleanup := context.WithTimeout(
		context.Background(),
		playerStoreCleanupTimeout,
	)
	defer cancelCleanup()
	return container.Terminate(cleanupCtx)
}
