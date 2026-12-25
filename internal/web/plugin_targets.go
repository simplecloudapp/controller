package web

import (
	"context"
	"controller-v2/internal/db"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

func (s *HTTPNetworkScopedRequest) parsePluginInstallationTargets(
	ctx context.Context,
	writer http.ResponseWriter,
	serverGroupIDs []string,
	persistentServerIDs []string,
	requireTargets bool,
) ([]pluginInstallationTarget, bool) {
	targets := make([]pluginInstallationTarget, 0, len(serverGroupIDs)+len(persistentServerIDs))
	seen := map[string]struct{}{}

	for _, rawID := range serverGroupIDs {
		target, ok := s.parseServerGroupPluginTarget(ctx, writer, rawID)
		if !ok {
			return nil, false
		}
		if _, exists := seen[target.key()]; exists {
			continue
		}
		seen[target.key()] = struct{}{}
		targets = append(targets, target)
	}

	for _, rawID := range persistentServerIDs {
		target, ok := s.parsePersistentServerPluginTarget(ctx, writer, rawID)
		if !ok {
			return nil, false
		}
		if _, exists := seen[target.key()]; exists {
			continue
		}
		seen[target.key()] = struct{}{}
		targets = append(targets, target)
	}

	if requireTargets && len(targets) == 0 {
		respondWithError(writer, http.StatusBadRequest, "At least one server_group_id or persistent_server_id must be provided")
		return nil, false
	}

	return targets, true
}

func (s *HTTPNetworkScopedRequest) parseServerGroupPluginTarget(
	ctx context.Context,
	writer http.ResponseWriter,
	rawID string,
) (pluginInstallationTarget, bool) {
	serverGroupID := pgtype.UUID{}
	if err := serverGroupID.Scan(rawID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid server group ID format")
		return pluginInstallationTarget{}, false
	}
	if _, ok := s.loadServerGroupForNetwork(ctx, writer, serverGroupID); !ok {
		return pluginInstallationTarget{}, false
	}
	return serverGroupPluginTarget(serverGroupID), true
}

func (s *HTTPNetworkScopedRequest) parsePersistentServerPluginTarget(
	ctx context.Context,
	writer http.ResponseWriter,
	rawID string,
) (pluginInstallationTarget, bool) {
	persistentServerID := pgtype.UUID{}
	if err := persistentServerID.Scan(rawID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid persistent server ID format")
		return pluginInstallationTarget{}, false
	}
	if _, ok := s.loadPersistentServerForNetwork(ctx, writer, persistentServerID); !ok {
		return pluginInstallationTarget{}, false
	}
	return persistentServerPluginTarget(persistentServerID), true
}

func pluginTargetSet(targets []pluginInstallationTarget) map[string]struct{} {
	if len(targets) == 0 {
		return nil
	}
	result := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		result[target.key()] = struct{}{}
	}
	return result
}

func pluginCollectionAssignmentRefFromNetworkRow(row db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow) (pluginCollectionAssignmentRef, error) {
	if row.ServerGroupID.Valid && !row.PersistentServerID.Valid {
		return pluginCollectionAssignmentRef{
			id:                 row.ID,
			pluginCollectionID: row.PluginCollectionID,
			collectionName:     row.PluginCollectionName,
			target:             serverGroupPluginTarget(row.ServerGroupID),
		}, nil
	}
	if row.PersistentServerID.Valid && !row.ServerGroupID.Valid {
		return pluginCollectionAssignmentRef{
			id:                 row.ID,
			pluginCollectionID: row.PluginCollectionID,
			collectionName:     row.PluginCollectionName,
			target:             persistentServerPluginTarget(row.PersistentServerID),
		}, nil
	}
	return pluginCollectionAssignmentRef{}, invalidOperationError("Plugin collection assignment has invalid target state")
}
