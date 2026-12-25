package web

import (
	"context"

	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5/pgtype"
)

// mutatePersistentServerProperties stores mutate's result for the properties
// of the persistent server row this transaction locks, so concurrent merges
// and deletes cannot overwrite each other's changes. It returns the stored
// properties, decoded.
func (s *HTTPNetworkScopedRequest) mutatePersistentServerProperties(
	ctx context.Context,
	id pgtype.UUID,
	mutate func([]byte) ([]byte, error),
) (map[string]any, error) {
	var properties map[string]any
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		existing, err := queries.GetPersistentServerForUpdate(ctx, id)
		if err != nil {
			return scopedLookupOperationError(err, "Persistent server not found", "Failed to retrieve persistent server")
		}
		propertiesJSON, err := mutate(existing.Properties)
		if err != nil {
			return invalidOperationError("Invalid properties format")
		}
		properties, err = decodePropertiesBytes(propertiesJSON)
		if err != nil {
			return internalOperationError(err, "Failed to decode persistent server properties")
		}
		updatedRows, err := queries.UpdatePersistentServerProperties(ctx, id, propertiesJSON)
		if err != nil {
			return err
		}
		if updatedRows == 0 {
			return notFoundOperationError("Persistent server not found")
		}
		return nil
	})
	return properties, err
}
