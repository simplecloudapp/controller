package dbscope

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// CreateNetworkEnvironmentVariable stores an encrypted environment-variable value in this network.
func (s NetworkQueries) CreateNetworkEnvironmentVariable(ctx context.Context, variableKey, encryptedValue string) (db.NetworkEnvironmentVariable, error) {
	return db.New(s.executor).CreateNetworkEnvironmentVariable(ctx, db.CreateNetworkEnvironmentVariableParams{
		McNetworkID:    s.networkID,
		VariableKey:    variableKey,
		EncryptedValue: encryptedValue,
	})
}

// GetNetworkEnvironmentVariableForUpdate returns and locks an environment
// variable in this network until the current transaction ends.
func (s NetworkQueries) GetNetworkEnvironmentVariableForUpdate(ctx context.Context, variableKey string) (db.NetworkEnvironmentVariable, error) {
	return db.New(s.executor).GetNetworkEnvironmentVariableByKeyForUpdate(ctx, db.GetNetworkEnvironmentVariableByKeyForUpdateParams{
		McNetworkID: s.networkID,
		VariableKey: variableKey,
	})
}

// UpdateNetworkEnvironmentVariable replaces an encrypted environment-variable value in this network.
func (s NetworkQueries) UpdateNetworkEnvironmentVariable(ctx context.Context, variableKey, encryptedValue string) (db.NetworkEnvironmentVariable, error) {
	return db.New(s.executor).UpdateNetworkEnvironmentVariable(ctx, db.UpdateNetworkEnvironmentVariableParams{
		McNetworkID:    s.networkID,
		VariableKey:    variableKey,
		EncryptedValue: encryptedValue,
	})
}

// ListNetworkEnvironmentVariables returns encrypted environment variables in this network.
func (s NetworkQueries) ListNetworkEnvironmentVariables(ctx context.Context) ([]db.NetworkEnvironmentVariable, error) {
	return db.New(s.executor).ListNetworkEnvironmentVariables(ctx, s.networkID)
}

// DeleteNetworkEnvironmentVariableByKey deletes an environment variable and returns its ID.
func (s NetworkQueries) DeleteNetworkEnvironmentVariableByKey(ctx context.Context, variableKey string) (pgtype.UUID, error) {
	return db.New(s.executor).DeleteNetworkEnvironmentVariableByKey(ctx, db.DeleteNetworkEnvironmentVariableByKeyParams{
		McNetworkID: s.networkID,
		VariableKey: variableKey,
	})
}
