-- name: ClaimNetworkEncryptionKey :one
INSERT INTO network_encryption_keys (mc_network_id, public_key_pem, key_fingerprint, generated_by_serverhost_id)
VALUES ($1, $2, $3, $4)
ON CONFLICT (mc_network_id) DO NOTHING
RETURNING *;

-- name: GetNetworkEncryptionKey :one
SELECT * FROM network_encryption_keys
WHERE mc_network_id = $1
LIMIT 1;

-- name: GetNetworkEncryptionKeyForShare :one
SELECT * FROM network_encryption_keys
WHERE mc_network_id = $1
FOR SHARE;

-- name: DeleteNetworkEncryptionKey :one
DELETE FROM network_encryption_keys
WHERE mc_network_id = $1
RETURNING *;

-- name: NetworkHasSecrets :one
SELECT EXISTS (
    SELECT 1 FROM network_secrets
    WHERE mc_network_id = $1
);

-- name: CreateNetworkSecret :one
INSERT INTO network_secrets (mc_network_id, secret_key, encrypted_value)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetNetworkSecretByKeyForUpdate :one
SELECT * FROM network_secrets
WHERE mc_network_id = $1
  AND secret_key = $2
FOR UPDATE;

-- name: UpdateNetworkSecret :one
UPDATE network_secrets
SET encrypted_value = $3,
    updated_at = NOW()
WHERE mc_network_id = $1
  AND secret_key = $2
RETURNING *;

-- name: ListNetworkSecretKeys :many
SELECT id, mc_network_id, secret_key, created_at, updated_at
FROM network_secrets
WHERE mc_network_id = $1
ORDER BY secret_key;

-- name: ListNetworkSecretsWithValues :many
SELECT * FROM network_secrets
WHERE mc_network_id = $1
ORDER BY secret_key;

-- name: ListNetworkSecretsWithKeyFingerprint :many
-- Reads the key fingerprint and the secrets in one statement, so they come
-- from one snapshot even if the key is replaced meanwhile. Always returns a
-- row; key_fingerprint is NULL without a key and secret_key without secrets.
SELECT
    k.key_fingerprint,
    s.secret_key,
    s.encrypted_value
FROM (SELECT sqlc.arg(mc_network_id)::uuid AS mc_network_id) AS network
LEFT JOIN network_encryption_keys k ON k.mc_network_id = network.mc_network_id
LEFT JOIN network_secrets s ON s.mc_network_id = network.mc_network_id
ORDER BY s.secret_key;

-- name: DeleteNetworkSecretByKey :one
DELETE FROM network_secrets
WHERE mc_network_id = $1 AND secret_key = $2
RETURNING id;
