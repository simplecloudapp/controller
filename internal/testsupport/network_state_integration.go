//go:build integration

package testsupport

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// ReadLastChangeRevision reads the revision of the newest change recorded for
// an entity. entityKind is "server", "server_group" or "persistent_server".
// It fails when the change log holds no change of the entity, for example
// after a relay round deleted the relayed entries.
func ReadLastChangeRevision(ctx context.Context, database DBTX, entityKind, entityID string) (uint64, error) {
	var revision pgtype.Int8
	err := database.QueryRow(ctx,
		`SELECT max(revision) FROM network_state_changes WHERE entity_kind = $1 AND entity_id = $2`,
		entityKind, entityID,
	).Scan(&revision)
	if err != nil {
		return 0, fmt.Errorf("read last change revision of %s %s: %w", entityKind, entityID, err)
	}
	if !revision.Valid {
		return 0, fmt.Errorf("no change recorded for %s %s", entityKind, entityID)
	}
	return uint64(revision.Int64), nil
}
