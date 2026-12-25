-- name: CreateNetworkEnvironmentVariable :one
INSERT INTO network_environment_variables (mc_network_id, variable_key, encrypted_value)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetNetworkEnvironmentVariableByKeyForUpdate :one
SELECT * FROM network_environment_variables
WHERE mc_network_id = $1
  AND variable_key = $2
FOR UPDATE;

-- name: UpdateNetworkEnvironmentVariable :one
UPDATE network_environment_variables
SET encrypted_value = $3,
    updated_at = NOW()
WHERE mc_network_id = $1
  AND variable_key = $2
RETURNING *;

-- name: ListNetworkEnvironmentVariables :many
SELECT * FROM network_environment_variables
WHERE mc_network_id = $1
ORDER BY variable_key;

-- name: DeleteNetworkEnvironmentVariableByKey :one
DELETE FROM network_environment_variables
WHERE mc_network_id = $1 AND variable_key = $2
RETURNING id;
