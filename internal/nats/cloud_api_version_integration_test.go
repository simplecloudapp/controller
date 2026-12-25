//go:build integration

package nats

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/stretchr/testify/require"
)

func TestSaveCloudAPIVersionWritesTheColumn(t *testing.T) {
	const (
		networkID = "0f000000-0000-4000-8000-000000000001"
		groupID   = "0f000000-0000-4000-8000-000000000301"
		serverID  = "0f000000-0000-4000-8000-000000000201"
	)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	environment, err := testsupport.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, environment.Close(context.Background())) })
	database := environment.DB()
	_, err = database.Exec(ctx, `
		INSERT INTO mc_networks (id, name) VALUES ('`+networkID+`', 'cloud-api-version');
		INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image)
		VALUES ('`+groupID+`', '`+networkID+`', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest');
		INSERT INTO servers (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state)
		VALUES ('`+serverID+`', '`+networkID+`', '`+groupID+`', 1, 512, 1024, 20, 'AVAILABLE');`)
	require.NoError(t, err)
	service := NewAuthService(nil, "", nil, nil, networkscope.NewFactory(database, nil), InboxModeCompatibility)

	service.saveCloudAPIVersion(ctx, networkID, "cloud-api/0.1.0-platform.67/"+serverID)

	var savedVersion string
	err = database.QueryRow(ctx, `SELECT cloud_api_version FROM servers WHERE id = $1`, serverID).Scan(&savedVersion)
	require.NoError(t, err)
	require.Equal(t, "0.1.0-platform.67", savedVersion)
}
