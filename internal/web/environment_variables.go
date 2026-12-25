package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var environmentVariableKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

const (
	maxEnvironmentVariableValueBytes        = 16 * 1024
	environmentVariableKeyValidationMessage = "Environment variable key must match ^[A-Za-z_][A-Za-z0-9_]{0,63}$"
	networkEnvironmentVariableKeyConstraint = "uq_network_environment_variables_network_key"
)

// EnvironmentVariableCipher encrypts readable API values before persistence
// and decrypts persisted values before returning them.
type EnvironmentVariableCipher interface {
	Encrypt(networkID, key, value string) (string, error)
	Decrypt(networkID, key, encryptedValue string) (string, error)
}

// handleCreateEnvironmentVariable godoc
// @Summary Create an environment variable
// @Description Creates a readable network environment variable. Its value is encrypted by the controller before it is stored.
// @Tags environment-variables
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.WriteEnvironmentVariableRequest true "Environment variable key and plaintext value"
// @Success 201 {object} models.CreateEnvironmentVariableResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_environment_variable
// @Router /v0/environment-variables [post]
func (s *HTTPNetworkScopedRequest) handleCreateEnvironmentVariable(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeAndValidateEnvironmentVariable(w, r)
	if !ok {
		return
	}

	encryptedValue, err := s.encryptEnvironmentVariable(req.Key, *req.Value)
	if err != nil {
		respondWithInternalError(w, err, "Failed to encrypt environment variable")
		return
	}
	variable, err := s.executeEnvironmentVariableCreate(r.Context(), req.Key, encryptedValue)
	if err != nil {
		if isNetworkEnvironmentVariableKeyUniqueViolation(err) {
			respondWithError(w, http.StatusConflict, "Environment variable already exists")
			return
		}
		respondWithInternalError(w, err, "Failed to create environment variable")
		return
	}

	respondWithJSON(w, http.StatusCreated, models.CreateEnvironmentVariableResponse{
		EnvironmentVariableID: variable.ID.String(),
		Key:                   variable.VariableKey,
		Value:                 *req.Value,
		Message:               "Environment variable created successfully",
	})
}

// handleUpdateEnvironmentVariable godoc
// @Summary Update an environment variable
// @Description Replaces a readable network environment variable. Its value is encrypted by the controller before it is stored.
// @Tags environment-variables
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.WriteEnvironmentVariableRequest true "Environment variable key and plaintext value"
// @Success 200 {object} models.UpdateEnvironmentVariableResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_environment_variable
// @Router /v0/environment-variables [put]
func (s *HTTPNetworkScopedRequest) handleUpdateEnvironmentVariable(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeAndValidateEnvironmentVariable(w, r)
	if !ok {
		return
	}

	encryptedValue, err := s.encryptEnvironmentVariable(req.Key, *req.Value)
	if err != nil {
		respondWithInternalError(w, err, "Failed to encrypt environment variable")
		return
	}
	variable, err := s.executeEnvironmentVariableUpdate(r.Context(), req.Key, *req.Value, encryptedValue)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Environment variable not found")
			return
		}
		respondWithInternalError(w, err, "Failed to update environment variable")
		return
	}

	respondWithJSON(w, http.StatusOK, models.UpdateEnvironmentVariableResponse{
		EnvironmentVariableID: variable.ID.String(),
		Key:                   variable.VariableKey,
		Value:                 *req.Value,
		Message:               "Environment variable updated successfully",
	})
}

// executeEnvironmentVariableCreate stores a new encrypted environment variable.
func (s *HTTPNetworkScopedRequest) executeEnvironmentVariableCreate(
	ctx context.Context,
	key, encryptedValue string,
) (db.NetworkEnvironmentVariable, error) {
	var variable db.NetworkEnvironmentVariable
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		created, err := txQueries.CreateNetworkEnvironmentVariable(ctx, key, encryptedValue)
		if err != nil {
			return err
		}
		variable = created
		return s.recordEnvironmentVariableAuditEvent(ctx, txQueries, audit.ActionEnvironmentVariablesCreate, keyedValueCreated(key))
	})
	return variable, err
}

// executeEnvironmentVariableUpdate replaces an existing environment variable's
// value with value, stored as encryptedValue.
func (s *HTTPNetworkScopedRequest) executeEnvironmentVariableUpdate(
	ctx context.Context,
	key, value, encryptedValue string,
) (db.NetworkEnvironmentVariable, error) {
	var variable db.NetworkEnvironmentVariable
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against the value replaced.
		stored, err := txQueries.GetNetworkEnvironmentVariableForUpdate(ctx, key)
		if err != nil {
			return err
		}
		updated, err := txQueries.UpdateNetworkEnvironmentVariable(ctx, key, encryptedValue)
		if err != nil {
			return err
		}
		variable = updated
		return s.recordEnvironmentVariableUpdateAuditEvent(ctx, txQueries, stored, value)
	})
	return variable, err
}

// executeEnvironmentVariableDelete deletes an environment variable by key.
func (s *HTTPNetworkScopedRequest) executeEnvironmentVariableDelete(ctx context.Context, key string) error {
	return s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		if _, err := txQueries.DeleteNetworkEnvironmentVariableByKey(ctx, key); err != nil {
			return err
		}
		return s.recordEnvironmentVariableAuditEvent(ctx, txQueries, audit.ActionEnvironmentVariablesDelete, keyedValueDeleted(key))
	})
}

func (s *HTTPNetworkScopedRequest) decodeAndValidateEnvironmentVariable(w http.ResponseWriter, r *http.Request) (models.WriteEnvironmentVariableRequest, bool) {
	var req models.WriteEnvironmentVariableRequest
	if !readJSONBody(w, r, &req) {
		return models.WriteEnvironmentVariableRequest{}, false
	}
	if !validEnvironmentVariableKey(req.Key) {
		respondWithError(w, http.StatusBadRequest, environmentVariableKeyValidationMessage)
		return models.WriteEnvironmentVariableRequest{}, false
	}
	if req.Value == nil {
		respondWithError(w, http.StatusBadRequest, "Environment variable value is required")
		return models.WriteEnvironmentVariableRequest{}, false
	}
	if len(*req.Value) > maxEnvironmentVariableValueBytes {
		respondWithError(w, http.StatusBadRequest, fmt.Sprintf("Environment variable value exceeds the maximum size of %d bytes", maxEnvironmentVariableValueBytes))
		return models.WriteEnvironmentVariableRequest{}, false
	}
	return req, true
}

func validEnvironmentVariableKey(key string) bool {
	return environmentVariableKeyPattern.MatchString(key)
}

func (s *HTTPNetworkScopedRequest) encryptEnvironmentVariable(key, value string) (string, error) {
	if s.environmentVariableCipher == nil {
		return "", errors.New("environment-variable encryption is not configured")
	}
	return s.environmentVariableCipher.Encrypt(s.networkID, key, value)
}

func isNetworkEnvironmentVariableKeyUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == uniqueViolationCode &&
		pgErr.ConstraintName == networkEnvironmentVariableKeyConstraint
}

// handleListEnvironmentVariables godoc
// @Summary List environment variables
// @Description Lists network environment variables with readable values. Values are decrypted by the controller after loading encrypted database rows.
// @Tags environment-variables
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListEnvironmentVariablesResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_environment_variables
// @Router /v0/environment-variables [get]
func (s *HTTPNetworkScopedRequest) handleListEnvironmentVariables(w http.ResponseWriter, r *http.Request) {
	rows, err := s.queries.ListNetworkEnvironmentVariables(r.Context())
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_environment_variables_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to list environment variables")
		return
	}

	variables, err := decryptEnvironmentVariables(s.environmentVariableCipher, s.networkID, rows)
	if err != nil {
		respondWithInternalError(w, err, "Failed to decrypt environment variables")
		return
	}
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ResultCount = new(len(variables))
	}

	respondWithJSON(w, http.StatusOK, models.ListEnvironmentVariablesResponse{
		EnvironmentVariables: variables,
		Count:                len(variables),
	})
}

func decryptEnvironmentVariables(cipher EnvironmentVariableCipher, networkID string, rows []db.NetworkEnvironmentVariable) ([]models.EnvironmentVariable, error) {
	if cipher == nil {
		return nil, errors.New("environment-variable encryption is not configured")
	}
	variables := make([]models.EnvironmentVariable, len(rows))
	for i, row := range rows {
		value, err := cipher.Decrypt(networkID, row.VariableKey, row.EncryptedValue)
		if err != nil {
			return nil, fmt.Errorf("decrypt environment variable %q: %w", row.VariableKey, err)
		}
		variables[i] = models.EnvironmentVariable{
			EnvironmentVariableID: row.ID.String(),
			Key:                   row.VariableKey,
			Value:                 value,
			CreatedAt:             formatTimestamptz(row.CreatedAt),
			UpdatedAt:             formatTimestamptz(row.UpdatedAt),
		}
	}
	return variables, nil
}

// handleDeleteEnvironmentVariable godoc
// @Summary Delete an environment variable
// @Description Deletes a network environment variable by its key.
// @Tags environment-variables
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param key query string true "Environment variable key"
// @Success 200 {object} models.DeleteEnvironmentVariableResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_environment_variable
// @Router /v0/environment-variables [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteEnvironmentVariable(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if key == "" {
		respondWithError(w, http.StatusBadRequest, "key query parameter is required")
		return
	}
	if !validEnvironmentVariableKey(key) {
		respondWithError(w, http.StatusBadRequest, environmentVariableKeyValidationMessage)
		return
	}

	if err := s.executeEnvironmentVariableDelete(r.Context(), key); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Environment variable not found")
			return
		}
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("delete_environment_variable_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to delete environment variable")
		return
	}

	respondWithJSON(w, http.StatusOK, models.DeleteEnvironmentVariableResponse{
		Key:     key,
		Message: "Environment variable deleted successfully",
	})
}
