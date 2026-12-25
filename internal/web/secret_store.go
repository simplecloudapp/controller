package web

import (
	"context"
	"crypto/rsa"
	"errors"
	"net/http"
	"regexp"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/secrets"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Secret keys become {{ secrets.<key> }} template paths on serverhosts, so
// dots (path separators) are not allowed.
var secretKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)

const maxSecretValueBytes = 16 * 1024

const secretKeyValidationMessage = "Secret key must match ^[A-Za-z_][A-Za-z0-9_-]{0,63}$"

const networkSecretKeyUniqueConstraint = "uq_network_secrets_network_key"

// handleCreateEncryptedSecret godoc
// @Summary Create a client-encrypted network secret
// @Description Creates a secret from a v1 envelope encrypted by the client with the network's current public key. The controller validates the envelope structure and key fingerprint but cannot decrypt or authenticate the ciphertext.
// @Tags secrets
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.WriteEncryptedSecretRequest true "Secret key, encrypted value, and encryption-key fingerprint"
// @Success 201 {object} models.CreateEncryptedSecretResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_encrypted_secret
// @Router /v0/secrets/encrypted [post]
func (s *HTTPNetworkScopedRequest) handleCreateEncryptedSecret(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeAndValidateEncryptedSecret(w, r)
	if !ok {
		return
	}

	secret, err := s.executeSecretCreate(r.Context(), req.Key, req.EncryptedValue, req.KeyFingerprint)
	if err != nil {
		if isNetworkSecretKeyUniqueViolation(err) {
			respondWithError(w, http.StatusConflict, "Secret already exists")
			return
		}
		if errors.Is(err, errSecretEncryptionKeyChanged) {
			respondWithError(w, http.StatusConflict, "Encryption key fingerprint does not match the current network key")
			return
		}
		respondWithInternalError(w, err, "Failed to create secret")
		return
	}

	respondWithJSON(w, http.StatusCreated, models.CreateEncryptedSecretResponse{
		SecretID: secret.ID.String(),
		Key:      secret.SecretKey,
		Message:  "Secret created successfully",
	})
}

func isNetworkSecretKeyUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == uniqueViolationCode &&
		pgErr.ConstraintName == networkSecretKeyUniqueConstraint
}

// handleUpdateEncryptedSecret godoc
// @Summary Update a client-encrypted network secret
// @Description Replaces an existing secret with a v1 envelope encrypted by the client with the network's current public key. The controller validates the envelope structure and key fingerprint but cannot decrypt or authenticate the ciphertext.
// @Tags secrets
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.WriteEncryptedSecretRequest true "Secret key, encrypted value, and encryption-key fingerprint"
// @Success 200 {object} models.UpdateEncryptedSecretResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_encrypted_secret
// @Router /v0/secrets/encrypted [put]
func (s *HTTPNetworkScopedRequest) handleUpdateEncryptedSecret(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeAndValidateEncryptedSecret(w, r)
	if !ok {
		return
	}

	secret, err := s.executeSecretUpdate(r.Context(), req.Key, req.EncryptedValue, req.KeyFingerprint)
	if err != nil {
		if isNoRows(err) {
			respondWithError(w, http.StatusNotFound, "Secret not found")
			return
		}
		if errors.Is(err, errSecretEncryptionKeyChanged) {
			respondWithError(w, http.StatusConflict, "Encryption key fingerprint does not match the current network key")
			return
		}
		respondWithInternalError(w, err, "Failed to update secret")
		return
	}

	respondWithJSON(w, http.StatusOK, models.UpdateEncryptedSecretResponse{
		SecretID: secret.ID.String(),
		Key:      secret.SecretKey,
		Message:  "Secret updated successfully",
	})
}

// errSecretEncryptionKeyChanged reports that the network key a secret was
// encrypted with is no longer the network's key.
var errSecretEncryptionKeyChanged = errors.New("network encryption key changed")

// executeSecretCreate stores a new client-encrypted secret, encrypted with the
// key with fingerprint keyFingerprint. The key stays share-locked until the
// secret is stored, so it cannot be deleted in between.
func (s *HTTPNetworkScopedRequest) executeSecretCreate(ctx context.Context, key, encryptedValue, keyFingerprint string) (db.NetworkSecret, error) {
	var secret db.NetworkSecret
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		if err := shareLockSecretEncryptionKey(ctx, txQueries, keyFingerprint); err != nil {
			return err
		}
		created, err := txQueries.CreateNetworkSecret(ctx, key, encryptedValue)
		if err != nil {
			return err
		}
		secret = created
		return s.recordSecretAuditEvent(ctx, txQueries, audit.ActionSecretsCreate, keyedValueCreated(key))
	})
	return secret, err
}

// shareLockSecretEncryptionKey share-locks the network key until the
// transaction ends, so it cannot be deleted meanwhile, and returns
// errSecretEncryptionKeyChanged unless its fingerprint is keyFingerprint.
func shareLockSecretEncryptionKey(ctx context.Context, txQueries dbscope.NetworkQueries, keyFingerprint string) error {
	encryptionKey, err := txQueries.GetNetworkEncryptionKeyForShare(ctx)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && encryptionKey.KeyFingerprint != keyFingerprint) {
		return errSecretEncryptionKeyChanged
	}
	return err
}

// executeSecretUpdate replaces an existing secret's encrypted value with one
// encrypted with the key with fingerprint keyFingerprint. The key stays
// share-locked until the secret is stored, so it cannot be deleted in between.
func (s *HTTPNetworkScopedRequest) executeSecretUpdate(ctx context.Context, key, encryptedValue, keyFingerprint string) (db.NetworkSecret, error) {
	var secret db.NetworkSecret
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		if err := shareLockSecretEncryptionKey(ctx, txQueries, keyFingerprint); err != nil {
			return err
		}
		// Lock the row so the audit event compares against the value replaced.
		stored, err := txQueries.GetNetworkSecretForUpdate(ctx, key)
		if err != nil {
			return err
		}
		updated, err := txQueries.UpdateNetworkSecret(ctx, key, encryptedValue)
		if err != nil {
			return err
		}
		secret = updated
		return s.recordSecretAuditEvent(ctx, txQueries, audit.ActionSecretsUpdate, secretUpdateWrite(stored, encryptedValue))
	})
	return secret, err
}

// executeSecretDelete deletes a secret by key.
func (s *HTTPNetworkScopedRequest) executeSecretDelete(ctx context.Context, key string) error {
	return s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		if _, err := txQueries.DeleteNetworkSecretByKey(ctx, key); err != nil {
			return err
		}
		return s.recordSecretAuditEvent(ctx, txQueries, audit.ActionSecretsDelete, keyedValueDeleted(key))
	})
}

func (s *HTTPNetworkScopedRequest) decodeAndValidateEncryptedSecret(w http.ResponseWriter, r *http.Request) (models.WriteEncryptedSecretRequest, bool) {
	var req models.WriteEncryptedSecretRequest
	if !readJSONBody(w, r, &req) {
		return models.WriteEncryptedSecretRequest{}, false
	}

	if !s.validateSecretKey(w, req.Key) {
		return models.WriteEncryptedSecretRequest{}, false
	}
	if req.EncryptedValue == "" {
		respondWithError(w, http.StatusBadRequest, "Encrypted secret value is required")
		return models.WriteEncryptedSecretRequest{}, false
	}
	if req.KeyFingerprint == "" {
		respondWithError(w, http.StatusBadRequest, "Encryption key fingerprint is required")
		return models.WriteEncryptedSecretRequest{}, false
	}

	encryptionKey, publicKey, ok := s.loadSecretEncryptionKey(w, r)
	if !ok {
		return models.WriteEncryptedSecretRequest{}, false
	}
	if req.KeyFingerprint != encryptionKey.KeyFingerprint {
		respondWithError(w, http.StatusConflict, "Encryption key fingerprint does not match the current network key")
		return models.WriteEncryptedSecretRequest{}, false
	}

	if err := secrets.ValidateEnvelope(publicKey, req.EncryptedValue, maxSecretValueBytes); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid encrypted secret value: "+err.Error())
		return models.WriteEncryptedSecretRequest{}, false
	}

	return req, true
}

func validSecretKey(key string) bool {
	return secretKeyPattern.MatchString(key)
}

func (s *HTTPNetworkScopedRequest) validateSecretKey(w http.ResponseWriter, key string) bool {
	if validSecretKey(key) {
		return true
	}
	respondWithError(w, http.StatusBadRequest, secretKeyValidationMessage)
	return false
}

func (s *HTTPNetworkScopedRequest) loadSecretEncryptionKey(w http.ResponseWriter, r *http.Request) (db.NetworkEncryptionKey, *rsa.PublicKey, bool) {
	encryptionKey, err := s.queries.GetNetworkEncryptionKey(r.Context())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondWithError(w, http.StatusConflict, "No encryption key is registered for this network yet. Start a serverhost to generate one.")
			return db.NetworkEncryptionKey{}, nil, false
		}
		respondWithInternalError(w, err, "Failed to load network encryption key")
		return db.NetworkEncryptionKey{}, nil, false
	}

	publicKey, err := secrets.ParsePublicKeyPEM(encryptionKey.PublicKeyPem)
	if err != nil {
		respondWithInternalError(w, err, "Stored network encryption key is invalid")
		return db.NetworkEncryptionKey{}, nil, false
	}

	return encryptionKey, publicKey, true
}

// handleListSecrets godoc
// @Summary List stored network secrets
// @Description List the keys of all stored network secrets. Secret values are never returned.
// @Tags secrets
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListSecretsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_secrets
// @Router /v0/secrets [get]
func (s *HTTPNetworkScopedRequest) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	secretRows, err := s.queries.ListNetworkSecretKeys(r.Context())
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_secrets_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to list secrets")
		return
	}

	summaries := make([]models.SecretSummary, len(secretRows))
	for i, row := range secretRows {
		summaries[i] = models.SecretSummary{
			SecretID:  row.ID.String(),
			Key:       row.SecretKey,
			CreatedAt: formatTimestamptz(row.CreatedAt),
			UpdatedAt: formatTimestamptz(row.UpdatedAt),
		}
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ResultCount = new(len(summaries))
	}

	respondWithJSON(w, http.StatusOK, models.ListSecretsResponse{
		Secrets: summaries,
		Count:   len(summaries),
	})
}

// handleDeleteSecret godoc
// @Summary Delete a stored network secret
// @Description Delete a stored network secret by its key
// @Tags secrets
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param key query string true "Secret key"
// @Success 200 {object} models.DeleteSecretResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_secret
// @Router /v0/secrets [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if key == "" {
		respondWithError(w, http.StatusBadRequest, "key query parameter is required")
		return
	}
	if !s.validateSecretKey(w, key) {
		return
	}

	if err := s.executeSecretDelete(r.Context(), key); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Secret not found")
			return
		}
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("delete_secret_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to delete secret")
		return
	}

	respondWithJSON(w, http.StatusOK, models.DeleteSecretResponse{
		Key:     key,
		Message: "Secret deleted successfully",
	})
}

// handleListEncryptedSecrets godoc
// @Summary List stored network secrets with encrypted values
// @Description List all stored network secrets including their encrypted values. Intended for serverhosts, which decrypt the values with the shared private key. Values are ciphertext; the controller cannot decrypt them.
// @Tags secrets
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListEncryptedSecretsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_encrypted_secrets
// @Router /v0/secrets/encrypted [get]
func (s *HTTPNetworkScopedRequest) handleListEncryptedSecrets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.queries.ListNetworkSecretsWithKeyFingerprint(r.Context())
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_encrypted_secrets_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to list secrets")
		return
	}

	keyFingerprint, encryptedSecrets := encryptedSecretListing(rows)

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ResultCount = new(len(encryptedSecrets))
	}

	respondWithJSON(w, http.StatusOK, models.ListEncryptedSecretsResponse{
		Secrets:        encryptedSecrets,
		KeyFingerprint: keyFingerprint,
		Count:          len(encryptedSecrets),
	})
}

// encryptedSecretListing returns the key fingerprint, empty without a key, and
// the secrets that rows from ListNetworkSecretsWithKeyFingerprint hold.
func encryptedSecretListing(rows []db.ListNetworkSecretsWithKeyFingerprintRow) (string, []models.EncryptedSecret) {
	keyFingerprint := ""
	encryptedSecrets := make([]models.EncryptedSecret, 0, len(rows))
	for _, row := range rows {
		keyFingerprint = row.KeyFingerprint.String
		if !row.SecretKey.Valid {
			continue
		}
		encryptedSecrets = append(encryptedSecrets, models.EncryptedSecret{
			Key:            row.SecretKey.String,
			EncryptedValue: row.EncryptedValue.String,
		})
	}
	return keyFingerprint, encryptedSecrets
}

// handleGetEncryptionKey godoc
// @Summary Get the network shared public key
// @Description Get the public half of the network's shared encryption key, registered by the first serverhost of the network
// @Tags secrets
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.EncryptionKeyResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_encryption_key
// @Router /v0/secrets/encryption-key [get]
func (s *HTTPNetworkScopedRequest) handleGetEncryptionKey(w http.ResponseWriter, r *http.Request) {
	encryptionKey, err := s.queries.GetNetworkEncryptionKey(r.Context())
	if err != nil {
		s.respondScopedLookupError(w, err, "No encryption key is registered for this network", "Failed to load network encryption key")
		return
	}

	respondWithJSON(w, http.StatusOK, encryptionKeyResponse(encryptionKey))
}

// handleRegisterEncryptionKey godoc
// @Summary Register the network shared public key
// @Description Register a shared public key for this network. The first registration wins atomically; if a key already exists, accepted is false and the canonical key is returned so the serverhost can sync the matching private key from its peers instead.
// @Tags secrets
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.RegisterEncryptionKeyRequest true "PEM encoded RSA public key"
// @Success 200 {object} models.RegisterEncryptionKeyResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID register_encryption_key
// @Router /v0/secrets/encryption-key [post]
func (s *HTTPNetworkScopedRequest) handleRegisterEncryptionKey(w http.ResponseWriter, r *http.Request) {
	var req models.RegisterEncryptionKeyRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	publicKey, err := secrets.ParsePublicKeyPEM(req.PublicKeyPem)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid public key: "+err.Error())
		return
	}

	keyFingerprint, err := secrets.Fingerprint(publicKey)
	if err != nil {
		respondWithInternalError(w, err, "Failed to fingerprint public key")
		return
	}

	var serverhostUUID pgtype.UUID
	var serverhost *db.Serverhost
	if req.ServerhostID != "" {
		if err := serverhostUUID.Scan(req.ServerhostID); err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid serverhost ID format")
			return
		}
		loaded, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
		if !ok {
			return
		}
		serverhost = loaded
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.ServerhostID = req.ServerhostID
		}
	}

	existingKey, stored, err := s.claimOrLoadEncryptionKey(r.Context(), req.PublicKeyPem, keyFingerprint, serverhost)
	if err != nil {
		respondWithInternalError(w, err, "Failed to register encryption key")
		return
	}
	if stored {
		respondWithJSON(w, http.StatusOK, models.RegisterEncryptionKeyResponse{
			Accepted:       true,
			PublicKeyPem:   existingKey.PublicKeyPem,
			KeyFingerprint: existingKey.KeyFingerprint,
			Message:        "Encryption key registered successfully",
		})
		return
	}

	// Another serverhost won the claim — return the canonical key.

	accepted := existingKey.KeyFingerprint == keyFingerprint
	message := "This network already has an encryption key. Sync the shared private key from a peer serverhost."
	if accepted {
		message = "Encryption key is already registered"
	}

	respondWithJSON(w, http.StatusOK, models.RegisterEncryptionKeyResponse{
		Accepted:       accepted,
		PublicKeyPem:   existingKey.PublicKeyPem,
		KeyFingerprint: existingKey.KeyFingerprint,
		Message:        message,
	})
}

// encryptionKeyClaimAttempts bounds how often a registration claims the key
// again because the key that beat its claim was deleted before it was read.
const encryptionKeyClaimAttempts = 3

// claimOrLoadEncryptionKey stores the network's encryption key unless one is
// already registered, and returns the network's key and whether it stored it.
func (s *HTTPNetworkScopedRequest) claimOrLoadEncryptionKey(
	ctx context.Context,
	publicKeyPEM, keyFingerprint string,
	serverhost *db.Serverhost,
) (db.NetworkEncryptionKey, bool, error) {
	for attempt := 1; ; attempt++ {
		claimed, err := s.executeEncryptionKeyClaim(ctx, publicKeyPEM, keyFingerprint, serverhost)
		if !errors.Is(err, pgx.ErrNoRows) {
			return claimed, err == nil, err
		}
		existing, err := s.queries.GetNetworkEncryptionKey(ctx)
		if !errors.Is(err, pgx.ErrNoRows) || attempt == encryptionKeyClaimAttempts {
			return existing, false, err
		}
	}
}

// executeEncryptionKeyClaim stores the network's encryption key, generated by
// serverhost if not nil, unless one is already registered, in which case it
// returns pgx.ErrNoRows. Only a stored key records an audit event.
func (s *HTTPNetworkScopedRequest) executeEncryptionKeyClaim(
	ctx context.Context,
	publicKeyPEM, keyFingerprint string,
	serverhost *db.Serverhost,
) (db.NetworkEncryptionKey, error) {
	var serverhostID pgtype.UUID
	if serverhost != nil {
		serverhostID = serverhost.ID
	}
	var key db.NetworkEncryptionKey
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		claimed, err := txQueries.ClaimNetworkEncryptionKey(ctx, publicKeyPEM, keyFingerprint, serverhostID)
		if err != nil {
			return err
		}
		key = claimed
		return s.recordEncryptionKeyAuditEvent(ctx, txQueries, serverhost)
	})
	return key, err
}

// handleDeleteEncryptionKey godoc
// @Summary Delete the network shared public key
// @Description Delete the network's shared public key, so the next serverhost to start registers its key again. Refused with 409 while the network stores secrets, because they are encrypted with this key; delete them first. Serverhosts keep their copy of the private key and re-register it on their next start, so this does not rotate the key unless the private key is also removed from every serverhost.
// @Tags secrets
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.DeleteEncryptionKeyResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_encryption_key
// @Router /v0/secrets/encryption-key [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteEncryptionKey(w http.ResponseWriter, r *http.Request) {
	deleted, err := s.executeEncryptionKeyDelete(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			respondWithError(w, http.StatusNotFound, "No encryption key is registered for this network")
		case errors.Is(err, errEncryptionKeyInUse):
			respondWithError(w, http.StatusConflict, "The network still stores secrets encrypted with this key. Delete them first.")
		default:
			respondWithInternalError(w, err, "Failed to delete network encryption key")
		}
		return
	}

	respondWithJSON(w, http.StatusOK, models.DeleteEncryptionKeyResponse{
		KeyFingerprint: deleted.KeyFingerprint,
		Message:        "Encryption key deleted successfully",
	})
}

// errEncryptionKeyInUse reports that the network still stores secrets
// encrypted with its key.
var errEncryptionKeyInUse = errors.New("network encryption key is in use by secrets")

// executeEncryptionKeyDelete deletes the network's encryption key unless the
// network stores secrets. It returns pgx.ErrNoRows if no key is registered.
//
// The key is deleted before secrets are checked: the delete waits for any
// secret create holding the key, and the check, a later statement, then sees
// the secret that create stored.
func (s *HTTPNetworkScopedRequest) executeEncryptionKeyDelete(ctx context.Context) (db.NetworkEncryptionKey, error) {
	var deleted db.NetworkEncryptionKey
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		key, err := txQueries.DeleteNetworkEncryptionKey(ctx)
		if err != nil {
			return err
		}
		hasSecrets, err := txQueries.NetworkHasSecrets(ctx)
		if err != nil {
			return err
		}
		if hasSecrets {
			return errEncryptionKeyInUse
		}
		deleted = key
		return s.recordEncryptionKeyDeleteAuditEvent(ctx, txQueries, key)
	})
	return deleted, err
}

func encryptionKeyResponse(encryptionKey db.NetworkEncryptionKey) models.EncryptionKeyResponse {
	var generatedBy *string
	if encryptionKey.GeneratedByServerhostID.Valid {
		generatedBy = new(encryptionKey.GeneratedByServerhostID.String())
	}

	return models.EncryptionKeyResponse{
		PublicKeyPem:            encryptionKey.PublicKeyPem,
		KeyFingerprint:          encryptionKey.KeyFingerprint,
		GeneratedByServerhostID: generatedBy,
		CreatedAt:               formatTimestamptz(encryptionKey.CreatedAt),
	}
}
