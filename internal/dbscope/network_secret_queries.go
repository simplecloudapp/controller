package dbscope

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// ClaimNetworkEncryptionKey stores the network encryption key if none has been claimed.
func (s NetworkQueries) ClaimNetworkEncryptionKey(ctx context.Context, publicKeyPem, keyFingerprint string, generatedByServerhostID pgtype.UUID) (db.NetworkEncryptionKey, error) {
	return db.New(s.executor).ClaimNetworkEncryptionKey(ctx, db.ClaimNetworkEncryptionKeyParams{
		McNetworkID:             s.networkID,
		PublicKeyPem:            publicKeyPem,
		KeyFingerprint:          keyFingerprint,
		GeneratedByServerhostID: generatedByServerhostID,
	})
}

// GetNetworkEncryptionKey returns the encryption key claimed for this network.
func (s NetworkQueries) GetNetworkEncryptionKey(ctx context.Context) (db.NetworkEncryptionKey, error) {
	return db.New(s.executor).GetNetworkEncryptionKey(ctx, s.networkID)
}

// GetNetworkEncryptionKeyForShare returns the encryption key claimed for this
// network and keeps it from being deleted until the current transaction ends.
func (s NetworkQueries) GetNetworkEncryptionKeyForShare(ctx context.Context) (db.NetworkEncryptionKey, error) {
	return db.New(s.executor).GetNetworkEncryptionKeyForShare(ctx, s.networkID)
}

// DeleteNetworkEncryptionKey deletes the encryption key claimed for this
// network and returns it.
func (s NetworkQueries) DeleteNetworkEncryptionKey(ctx context.Context) (db.NetworkEncryptionKey, error) {
	return db.New(s.executor).DeleteNetworkEncryptionKey(ctx, s.networkID)
}

// NetworkHasSecrets reports whether this network stores any secret.
func (s NetworkQueries) NetworkHasSecrets(ctx context.Context) (bool, error) {
	return db.New(s.executor).NetworkHasSecrets(ctx, s.networkID)
}

// CreateNetworkSecret creates an encrypted secret in this network.
func (s NetworkQueries) CreateNetworkSecret(ctx context.Context, secretKey, encryptedValue string) (db.NetworkSecret, error) {
	return db.New(s.executor).CreateNetworkSecret(ctx, db.CreateNetworkSecretParams{
		McNetworkID:    s.networkID,
		SecretKey:      secretKey,
		EncryptedValue: encryptedValue,
	})
}

// GetNetworkSecretForUpdate returns and locks a secret in this network until
// the current transaction ends.
func (s NetworkQueries) GetNetworkSecretForUpdate(ctx context.Context, secretKey string) (db.NetworkSecret, error) {
	return db.New(s.executor).GetNetworkSecretByKeyForUpdate(ctx, db.GetNetworkSecretByKeyForUpdateParams{
		McNetworkID: s.networkID,
		SecretKey:   secretKey,
	})
}

// UpdateNetworkSecret updates an existing encrypted secret in this network.
func (s NetworkQueries) UpdateNetworkSecret(ctx context.Context, secretKey, encryptedValue string) (db.NetworkSecret, error) {
	return db.New(s.executor).UpdateNetworkSecret(ctx, db.UpdateNetworkSecretParams{
		McNetworkID:    s.networkID,
		SecretKey:      secretKey,
		EncryptedValue: encryptedValue,
	})
}

// ListNetworkSecretKeys returns secret metadata without encrypted values.
func (s NetworkQueries) ListNetworkSecretKeys(ctx context.Context) ([]db.ListNetworkSecretKeysRow, error) {
	return db.New(s.executor).ListNetworkSecretKeys(ctx, s.networkID)
}

// ListNetworkSecretsWithValues returns the encrypted secrets in this network.
func (s NetworkQueries) ListNetworkSecretsWithValues(ctx context.Context) ([]db.NetworkSecret, error) {
	return db.New(s.executor).ListNetworkSecretsWithValues(ctx, s.networkID)
}

// ListNetworkSecretsWithKeyFingerprint returns the encrypted secrets in this
// network together with the network key's fingerprint, read in one snapshot.
func (s NetworkQueries) ListNetworkSecretsWithKeyFingerprint(ctx context.Context) ([]db.ListNetworkSecretsWithKeyFingerprintRow, error) {
	return db.New(s.executor).ListNetworkSecretsWithKeyFingerprint(ctx, s.networkID)
}

// DeleteNetworkSecretByKey deletes a secret and returns its ID.
func (s NetworkQueries) DeleteNetworkSecretByKey(ctx context.Context, secretKey string) (pgtype.UUID, error) {
	return db.New(s.executor).DeleteNetworkSecretByKey(ctx, db.DeleteNetworkSecretByKeyParams{
		McNetworkID: s.networkID,
		SecretKey:   secretKey,
	})
}
