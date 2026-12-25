package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/pgutil"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

func resolveNetworkName(generator IDGenerator, requestedName string) (string, error) {
	trimmedName := strings.TrimSpace(requestedName)
	if trimmedName != "" {
		return trimmedName, nil
	}

	return generator.ReadableName()
}

// RegisterNetwork godoc
// @Summary Register a new network
// @Description Register a new network and generate credentials
// @Tags networks
// @Accept json
// @Produce json
// @Param X-Network-ID header string false "Existing network ID, required when authenticating with a network password; not required for JWT authentication"
// @Param request body models.RegisterNetworkRequest false "Optional network details"
// @Success 201 {object} models.RegisterNetworkResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID register_network
// @Router /v0/networks/register [post]
func (s *HTTPServer) RegisterNetwork(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "register_network"
	}

	authResult, err := s.authenticateUser(r)
	if err != nil {
		respondWithAuthenticationError(w, r, err, "Unauthorized")
		return
	}

	var req models.RegisterNetworkRequest
	if !readOptionalJSONBody(w, r, &req) {
		return
	}

	networkName, err := resolveNetworkName(s.idGenerator, req.Name)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_name_generation_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to generate network name")
		return
	}
	displayName := pgutil.NormalizeOptionalText(&req.DisplayName)

	networkPassword, err := s.idGenerator.PasswordWithoutSymbols(32)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_password_generation_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to generate network password")
		return
	}
	passwordSHA256 := networkpassword.Hash(networkPassword)

	var network db.McNetwork
	registrationErr := s.networkRegistration.Run(r.Context(), func(queries networkRegistrationQueries) error {
		var key db.McNetworkPassword
		var err error
		network, key, err = storeNetworkRegistration(
			r.Context(),
			queries,
			db.RegisterMCNetworkParams{
				Name:        networkName,
				DisplayName: displayName,
			},
			passwordSHA256,
		)
		if err != nil {
			return err
		}
		return s.recordNetworkRegistrationAuditEvents(r, *authResult, queries, network, key)
	})
	if registrationErr != nil {
		s.respondToNetworkRegistrationFailure(w, r, registrationErr)
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.NetworkID = network.ID.String()
	}

	respondWithJSON(w, http.StatusCreated, models.NewRegisterNetworkResponse(network.ID.String(), networkName, networkPassword))
}

type networkRegistrationFailureStage uint8

const (
	networkStoreFailure networkRegistrationFailureStage = iota
	passwordStoreFailure
)

type networkRegistrationFailure struct {
	cause error
	stage networkRegistrationFailureStage
}

func (f *networkRegistrationFailure) Error() string {
	return f.cause.Error()
}

func (f *networkRegistrationFailure) Unwrap() error {
	return f.cause
}

func storeNetworkRegistration(
	ctx context.Context,
	queries networkRegistrationQueries,
	params db.RegisterMCNetworkParams,
	passwordSHA256 []byte,
) (db.McNetwork, db.McNetworkPassword, error) {
	network, err := queries.RegisterMCNetwork(ctx, params)
	if err != nil {
		return db.McNetwork{}, db.McNetworkPassword{}, &networkRegistrationFailure{
			cause: err,
			stage: networkStoreFailure,
		}
	}

	key, err := queries.AddNetworkPassword(ctx, db.AddNetworkPasswordParams{
		McNetworkID:    network.ID,
		PasswordSha256: passwordSHA256,
		Name:           pgtype.Text{String: "default", Valid: true},
	})
	if err != nil {
		return db.McNetwork{}, db.McNetworkPassword{}, &networkRegistrationFailure{
			cause: err,
			stage: passwordStoreFailure,
		}
	}

	return network, key, nil
}

func (s *HTTPServer) respondToNetworkRegistrationFailure(
	w http.ResponseWriter,
	r *http.Request,
	err error,
) {
	eventErrorType := "network_registration_failed"
	clientMessage := "Failed to register network"
	eventError := err.Error()

	var registrationFailure *networkRegistrationFailure
	if errors.As(err, &registrationFailure) {
		if registrationFailure.stage == passwordStoreFailure {
			eventErrorType = "network_password_store_failed"
			clientMessage = "Failed to add network password"
		}
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.SetError(eventErrorType, eventError)
	}
	respondWithError(w, http.StatusInternalServerError, clientMessage)
}

// HandleUpdateNetwork godoc
// @Summary Update a network
// @Description Update the authenticated network
// @Tags networks
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.UpdateNetworkRequest true "Updated network details"
// @Success 200 {object} models.UpdateNetworkResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_network
// @Router /v0/networks [patch]
func (s *HTTPServer) HandleUpdateNetwork(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "update_network"
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return
	}

	if err := requirePermission(w, authResult, networkID, auth.ResourceNetworks, auth.ActionWrite, ""); err != nil {
		return
	}

	scope, ok := s.loadNetworkScope(networkID, w)
	if !ok {
		return
	}

	var req models.UpdateNetworkRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	networkName := strings.TrimSpace(req.Name)
	if networkName == "" {
		respondWithError(w, http.StatusBadRequest, "name is required")
		return
	}
	displayName := pgutil.NormalizeOptionalText(&req.DisplayName)

	scoped := s.newNetworkScopedRequest(r, scope, *authResult)
	var network db.McNetwork
	err = scoped.withNetworkTransaction(r.Context(), func(queries dbscope.NetworkQueries) error {
		before, err := queries.GetNetworkForNoKeyUpdate(r.Context())
		if err != nil {
			return err
		}
		network, err = queries.RenameNetwork(r.Context(), networkName, displayName)
		if err != nil {
			return err
		}
		return scoped.recordNetworkWriteAuditEvent(r.Context(), queries, audit.ActionNetworksUpdate, &before, &network)
	})
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("update_network_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to update network")
		return
	}

	response := models.UpdateNetworkResponse{
		NetworkID:   network.ID.String(),
		NetworkName: network.Name,
		Message:     "Network updated successfully",
	}

	respondWithJSON(w, http.StatusOK, response)
}

// VerifyNetwork godoc
// @Summary Verify network credentials
// @Description Verify the network ID and password supplied in the JSON body. No authentication headers are required.
// @Tags networks
// @Accept json
// @Produce json
// @Param request body models.VerifyNetworkRequest true "Network credentials"
// @Success 200 {object} models.VerifyNetworkResponse
// @Failure 400 {object} models.VerifyNetworkResponse
// @Failure 401 {object} models.VerifyNetworkResponse
// @Failure 500 {object} models.VerifyNetworkResponse
// @ID verify_network
// @Router /v0/networks/verify [post]
func (s *HTTPServer) VerifyNetwork(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "verify_network"
	}

	var req models.VerifyNetworkRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.NetworkID = req.NetworkID
	}

	credential := req.Credential()
	if req.NetworkID == "" || credential == "" {
		response := models.VerifyNetworkResponse{
			Valid:   false,
			Message: "Network ID and password are required",
		}
		respondWithJSON(w, http.StatusBadRequest, response)
		return
	}
	if _, err := parseUUID(req.NetworkID); err != nil {
		response := models.VerifyNetworkResponse{
			Valid:   false,
			Message: "Invalid network ID format",
		}
		respondWithJSON(w, http.StatusBadRequest, response)
		return
	}
	if s.networkAuthenticator == nil {
		response := models.VerifyNetworkResponse{
			Valid:   false,
			Message: "Internal server error",
		}
		respondWithJSON(w, http.StatusInternalServerError, response)
		return
	}

	_, err := s.networkAuthenticator.AuthenticateNetworkCredential(r.Context(), req.NetworkID, credential)
	if err != nil {
		if errors.Is(err, auth.ErrNetworkCredentialValidation) {
			if event := wideevent.FromContext(r.Context()); event != nil {
				event.SetError("verify_network_failed", err.Error())
			}
			response := models.VerifyNetworkResponse{
				Valid:   false,
				Message: "Internal server error",
			}
			respondWithJSON(w, http.StatusInternalServerError, response)
			return
		}

		response := models.VerifyNetworkResponse{
			Valid:   false,
			Message: "Invalid network credentials",
		}
		respondWithJSON(w, http.StatusUnauthorized, response)
		return
	}

	response := models.VerifyNetworkResponse{
		Valid:   true,
		Message: "Network verified successfully",
	}

	respondWithJSON(w, http.StatusOK, response)
}

// listNetworkPasswords godoc
// @Summary List network passwords
// @Description List all network passwords for the authenticated network
// @Tags networks
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListNetworkPasswordsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_network_passwords
// @Router /v0/networks/passwords [get]
func (s *HTTPServer) listNetworkPasswords(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "list_network_passwords"
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return
	}

	if err := requirePermission(w, authResult, networkID, auth.ResourceNetworks, auth.ActionRead, ""); err != nil {
		return
	}

	networkUUID, err := parseUUID(networkID)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid network ID format")
		return
	}

	passwords, err := s.database.PasswordReader.GetAllNetworkPasswords(r.Context(), networkUUID)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_network_passwords_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to retrieve passwords")
		return
	}

	summaries := make([]models.NetworkPasswordSummary, len(passwords))
	for i, p := range passwords {
		name := ""
		if p.Name.Valid {
			name = p.Name.String
		}
		summaries[i] = models.NewNetworkPasswordSummary(p.ID.String(), name, formatTimestamptz(p.CreatedAt))
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		count := len(summaries)
		event.ResultCount = &count
	}

	respondWithJSON(w, http.StatusOK, models.NewListNetworkPasswordsResponse(summaries))
}

// createNetworkPassword godoc
// @Summary Create network password
// @Description Create a new network password for the authenticated network
// @Tags networks
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreateNetworkPasswordRequest true "Network password details"
// @Success 201 {object} models.CreateNetworkPasswordResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_network_password
// @Router /v0/networks/passwords [post]
func (s *HTTPServer) createNetworkPassword(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "create_network_password"
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return
	}

	if err := requirePermission(w, authResult, networkID, auth.ResourceNetworks, auth.ActionWrite, ""); err != nil {
		return
	}

	scope, ok := s.loadNetworkScope(networkID, w)
	if !ok {
		return
	}

	var req models.CreateNetworkPasswordRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	networkPassword, err := s.idGenerator.PasswordWithoutSymbols(32)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_password_generation_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to generate password")
		return
	}
	passwordSHA256 := networkpassword.Hash(networkPassword)
	passwordName := pgtype.Text{String: req.Name, Valid: req.Name != ""}

	scoped := s.newNetworkScopedRequest(r, scope, *authResult)
	var password db.McNetworkPassword
	err = scoped.withNetworkTransaction(r.Context(), func(queries dbscope.NetworkQueries) error {
		var err error
		password, err = queries.AddNetworkPassword(r.Context(), passwordSHA256, passwordName)
		if err != nil {
			return err
		}
		return scoped.recordAPIKeyAuditEvent(r.Context(), queries, audit.ActionNetworksCreateAPIKey, password.ID, password.Name)
	})
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_password_store_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to create password")
		return
	}

	name := ""
	if password.Name.Valid {
		name = password.Name.String
	}

	respondWithJSON(w, http.StatusCreated, models.NewCreateNetworkPasswordResponse(password.ID.String(), name, networkPassword))
}

// deleteNetworkPassword godoc
// @Summary Delete network password
// @Description Delete a network password from the authenticated network
// @Tags networks
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param password_id query string true "Password ID"
// @Success 200 {object} models.DeleteNetworkPasswordResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_network_password
// @Router /v0/networks/passwords [delete]
func (s *HTTPServer) deleteNetworkPassword(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "delete_network_password"
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return
	}

	if err := requirePermission(w, authResult, networkID, auth.ResourceNetworks, auth.ActionDelete, ""); err != nil {
		return
	}

	scope, ok := s.loadNetworkScope(networkID, w)
	if !ok {
		return
	}

	passwordUUID, ok := getRequiredUUIDParamWithAlias(w, r, "password_id", "secret_id")
	if !ok {
		return
	}
	passwordID := passwordUUID.String()

	// Verify the password belongs to this network
	password, err := s.database.PasswordReader.GetNetworkPasswordById(r.Context(), passwordUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Password not found")
			return
		}
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_password_lookup_failed", err.Error())
			event.Add(zap.String("password_id", passwordID))
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to retrieve password")
		return
	}

	if password.McNetworkID != scope.Queries().NetworkID() {
		respondWithError(w, http.StatusForbidden, "Password does not belong to this network")
		return
	}

	scoped := s.newNetworkScopedRequest(r, scope, *authResult)
	passwordMissing, err := scoped.deleteAuditedNetworkPassword(r.Context(), passwordUUID)
	if passwordMissing {
		// Deleted concurrently since the lookup above.
		respondWithError(w, http.StatusNotFound, "Password not found")
		return
	}
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("network_password_delete_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to delete password")
		return
	}
	scoped.forgetDeletedNetworkPassword(r.Context(), password)

	respondWithJSON(w, http.StatusOK, models.NewDeleteNetworkPasswordResponse(passwordID, "Password deleted successfully"))
}

// deleteAuditedNetworkPassword deletes this network's password (API key) with
// passwordID and records it, in one transaction. missing reports that the key
// no longer exists.
func (s *HTTPNetworkScopedRequest) deleteAuditedNetworkPassword(ctx context.Context, passwordID pgtype.UUID) (missing bool, err error) {
	err = s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		locked, err := queries.GetNetworkPasswordForUpdate(ctx, passwordID)
		if err != nil {
			missing = errors.Is(err, pgx.ErrNoRows)
			return err
		}
		return s.recordAndDeleteLockedNetworkPassword(ctx, queries, locked)
	})
	return missing, err
}

// recordAndDeleteLockedNetworkPassword is the password (API key) delete for a
// key that queries' transaction has already locked.
func (s *HTTPNetworkScopedRequest) recordAndDeleteLockedNetworkPassword(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	locked db.McNetworkPassword,
) error {
	// Record first: deleting the caller's own key would leave no name to
	// snapshot for the event's actor.
	if err := s.recordAPIKeyAuditEvent(ctx, queries, audit.ActionNetworksDeleteAPIKey, locked.ID, locked.Name); err != nil {
		return err
	}
	return queries.DeleteNetworkPassword(ctx, locked.ID)
}

// forgetDeletedNetworkPassword removes a password from the auth cache once its
// delete is committed. If that fails, the password works until its entry expires.
func (s *HTTPNetworkScopedRequest) forgetDeletedNetworkPassword(ctx context.Context, deleted db.McNetworkPassword) {
	err := s.networkAuthenticator.ForgetNetworkPassword(ctx, deleted.McNetworkID.Bytes, deleted.PasswordSha256)
	if err != nil {
		logger.Warn(
			"Failed to remove a deleted network password from the auth cache",
			zap.String("network_id", s.networkID),
			zap.String("password_id", deleted.ID.String()),
			zap.Error(err),
		)
	}
}

// HandleDeleteNetwork godoc
// @Summary Delete a network and all its resources
// @Description Delete a network and cascade delete all associated resources (servers, groups, blueprints, etc.)
// @Tags networks
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.DeleteNetworkResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_network
// @Router /v0/networks [delete]
func (s *HTTPServer) HandleDeleteNetwork(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "delete_network"
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		respondWithError(w, http.StatusBadRequest, "X-Network-ID header is required")
		return
	}

	authResult, err := s.authenticateAndAuthorize(w, r, networkID)
	if err != nil {
		return
	}

	if err := requirePermission(w, authResult, networkID, auth.ResourceNetworks, auth.ActionDelete, ""); err != nil {
		return
	}

	scope, ok := s.loadNetworkScope(networkID, w)
	if !ok {
		return
	}

	networkMissing, err := s.deleteAuditedNetwork(r, scope, *authResult)
	if networkMissing {
		respondWithError(w, http.StatusNotFound, "Network not found")
		return
	}
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("delete_network_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to delete network")
		return
	}

	response := models.DeleteNetworkResponse{
		NetworkID: networkID,
		Message:   "Network deleted successfully",
	}

	respondWithJSON(w, http.StatusOK, response)
}

// deleteAuditedNetwork deletes scope's network with everything in it and
// records it, in one transaction. A transaction Postgres aborts as a deadlock
// victim is rerun from the start, so each attempt reads the network again and
// only a committed attempt leaves its event. missing reports that the network
// no longer exists.
func (s *HTTPServer) deleteAuditedNetwork(
	r *http.Request,
	scope networkscope.NetworkScope,
	authResult AuthResult,
) (missing bool, err error) {
	ctx := r.Context()
	attempts, err := retryTransaction(ctx, networkDeleteRetryPolicy, func() error {
		missing = false
		scoped := s.newNetworkScopedRequest(r, scope, authResult)
		return scoped.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
			// Verify network exists. Deliberately no row lock; see
			// DeleteNetworkCascade. A concurrent rename may leave the
			// event's name snapshot stale.
			network, err := queries.GetNetwork(ctx)
			if err != nil {
				missing = true
				return err
			}
			// Record first: the delete removes the caller's API key, whose
			// name the event snapshots. The event outlives the network
			// either way.
			if err := scoped.recordNetworkWriteAuditEvent(ctx, queries, audit.ActionNetworksDelete, &network, nil); err != nil {
				return err
			}
			// Delete network and all associated resources (servers, groups, blueprints, etc.)
			err = queries.DeleteNetworkCascade(ctx)
			missing = errors.Is(err, pgx.ErrNoRows)
			return err
		})
	})
	if event := wideevent.FromContext(ctx); event != nil && attempts > 1 {
		event.Add(zap.Int("transaction_attempts", attempts))
	}
	return missing, err
}

// ListAllNetworks godoc
// @Summary List all networks (admin only)
// @Description List all networks. Requires admin access.
// @Tags admin
// @Produce json
// @Success 200 {object} models.ListNetworksResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkJWT
// @ID list_all_networks
// @Router /v0/admin/networks [get]
func (s *HTTPServer) ListAllNetworks(w http.ResponseWriter, r *http.Request) {
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Operation = "list_all_networks"
	}

	authResult, err := s.authenticateUser(r)
	if err != nil {
		respondWithAuthenticationError(w, r, err, publicAuthenticationErrorMessage(err))
		return
	}

	if err := s.authorizeAdminAccess(authResult); err != nil {
		respondWithError(w, http.StatusForbidden, err.Error())
		return
	}

	networks, err := s.database.NetworkReader.ListAllMCNetworks(r.Context())
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_networks_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to retrieve networks")
		return
	}

	networkSummaries := make([]models.NetworkSummary, len(networks))
	for i, n := range networks {
		var assignedControllerID *string
		if n.AssignedControllerID.Valid {
			assignedControllerID = &n.AssignedControllerID.String
		}
		networkSummaries[i] = models.NetworkSummary{
			ID:                   n.ID.String(),
			Name:                 n.Name,
			AssignedControllerID: assignedControllerID,
			CreatedAt:            formatTimestamptz(n.CreatedAt),
			UpdatedAt:            formatTimestamptz(n.UpdatedAt),
		}
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		count := len(networkSummaries)
		event.ResultCount = &count
	}

	response := models.ListNetworksResponse{
		Networks: networkSummaries,
		Count:    len(networkSummaries),
	}

	respondWithJSON(w, http.StatusOK, response)
}
