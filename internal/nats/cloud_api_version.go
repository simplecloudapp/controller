package nats

import (
	"context"
	"strings"
	"time"

	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const (
	cloudAPIClientPrefix       = "cloud-api"
	saveCloudAPIVersionTimeout = 10 * time.Second
)

// cloudAPIClient is the cloud-api plugin of one server, as its NATS connection names it.
type cloudAPIClient struct {
	version  string
	serverID pgtype.UUID
}

func (s *AuthService) saveCloudAPIVersion(ctx context.Context, networkID, clientName string) {
	client, isServer := parseCloudAPIClientName(clientName)
	if !isServer {
		return
	}

	scope, err := s.networkScopeFactory.ForNetwork(networkID)
	if err != nil {
		logger.ErrorWithError("Failed to scope the cloud-api version to its network", err)
		return
	}

	// Without a limit, saves that wait for a dead database keep every connection of the pool.
	ctx, cancel := context.WithTimeout(ctx, saveCloudAPIVersionTimeout)
	defer cancel()
	err = scope.Queries().UpdateServerCloudAPIVersion(ctx, client.serverID, client.version)
	if err != nil {
		logger.Error("Failed to save the cloud-api version of a server",
			zap.String("network_id", networkID),
			zap.String("server_id", client.serverID.String()),
			zap.Error(err),
		)
	}
}

// parseCloudAPIClientName reads "cloud-api/<version>/<server ID>". The server ID
// is empty when cloud-api runs outside a SimpleCloud server.
func parseCloudAPIClientName(clientName string) (cloudAPIClient, bool) {
	parts := strings.Split(clientName, "/")
	if len(parts) != 3 || parts[0] != cloudAPIClientPrefix {
		return cloudAPIClient{}, false
	}

	var serverID pgtype.UUID
	err := serverID.Scan(parts[2])
	if err != nil {
		return cloudAPIClient{}, false
	}
	return cloudAPIClient{version: parts[1], serverID: serverID}, true
}
