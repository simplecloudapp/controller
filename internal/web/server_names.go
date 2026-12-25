package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type serverNameResource struct {
	conflictMessage string
	// uniqueConstraint must match the index name created in
	// db/migrations/20260726120000_enforce_case_insensitive_server_names.sql.
	uniqueConstraint string
}

var (
	serverGroupNameResource = serverNameResource{
		conflictMessage:  "Server group with this name already exists",
		uniqueConstraint: "server_groups_mc_network_id_lower_name_key",
	}
	persistentServerNameResource = serverNameResource{
		conflictMessage:  "Persistent server with this name already exists",
		uniqueConstraint: "persistent_servers_mc_network_id_lower_name_key",
	}
)

type serverGroupNameLookup interface {
	GetServerGroupByName(ctx context.Context, name string) (db.ServerGroup, error)
}

func ensureServerGroupNameAvailable(
	ctx context.Context,
	queries serverGroupNameLookup,
	name string,
	currentID pgtype.UUID,
) error {
	if strings.EqualFold(name, "persistent") {
		return invalidOperationError("The server group name 'persistent' is reserved")
	}
	existing, err := queries.GetServerGroupByName(ctx, name)
	return ensureServerNameAvailable(existing.ID, err, currentID, serverGroupNameResource)
}

type persistentServerNameLookup interface {
	GetPersistentServerByName(ctx context.Context, name string) (db.PersistentServer, error)
}

func ensurePersistentServerNameAvailable(
	ctx context.Context,
	queries persistentServerNameLookup,
	name string,
	currentID pgtype.UUID,
) error {
	existing, err := queries.GetPersistentServerByName(ctx, name)
	return ensureServerNameAvailable(existing.ID, err, currentID, persistentServerNameResource)
}

func ensureServerNameAvailable(
	existingID pgtype.UUID,
	lookupErr error,
	currentID pgtype.UUID,
	resource serverNameResource,
) error {
	if isNoRows(lookupErr) {
		return nil
	}
	if lookupErr != nil {
		return internalOperationError(lookupErr, "Failed to validate server name")
	}
	if currentID.Valid && existingID == currentID {
		return nil
	}
	return conflictOperationError(resource.conflictMessage)
}

func (s *HTTPNetworkScopedRequest) respondWithServerNameConflict(
	writer http.ResponseWriter,
	err error,
	resource serverNameResource,
) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) ||
		pgErr.Code != uniqueViolationCode ||
		pgErr.ConstraintName != resource.uniqueConstraint {
		return false
	}
	respondWithError(writer, http.StatusConflict, resource.conflictMessage)
	return true
}
