package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"controller-v2/internal/wideevent"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// RegisterServerhost godoc
// @Summary Register a new serverhost
// @Description Register a new serverhost for a network
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.RegisterServerhostRequest true "Serverhost details"
// @Success 201 {object} models.RegisterServerhostResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID register_serverhost
// @Router /v0/serverhosts/register [post]
func (s *HTTPNetworkScopedRequest) RegisterServerhost(w http.ResponseWriter, r *http.Request) {

	var req models.RegisterServerhostRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	// Validate network credentials from headers

	// Validate request body
	if req.MaximumMemory <= 0 {
		respondWithError(w, http.StatusBadRequest, "Maximum memory must be greater than 0")
		return
	}

	if req.HostName == "" {
		respondWithError(w, http.StatusBadRequest, "Host Name is required")
		return
	}

	// Register the serverhost
	serverhost, err := s.executeServerhostRegistration(r.Context(), db.RegisterServerhostParams{
		HostName:      req.HostName,
		MaximumMemory: req.MaximumMemory,
	})
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("register_serverhost_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to register serverhost")
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = serverhost.ID.String()
	}

	response := models.RegisterServerhostResponse{
		ServerhostID:  serverhost.ID.String(),
		NetworkID:     s.networkID,
		HostName:      serverhost.HostName,
		MaximumMemory: serverhost.MaximumMemory,
		LastKeepAlive: formatTimestamptz(serverhost.LastKeepAlive),
		Message:       "Serverhost registered successfully",
	}

	respondWithJSON(w, http.StatusCreated, response)
}

// executeServerhostRegistration registers a new serverhost.
func (s *HTTPNetworkScopedRequest) executeServerhostRegistration(
	ctx context.Context,
	params db.RegisterServerhostParams,
) (db.Serverhost, error) {
	var serverhost db.Serverhost
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		registered, err := txQueries.RegisterServerhost(ctx, params)
		if err != nil {
			return err
		}
		serverhost = registered
		return s.recordServerhostWriteAuditEvent(ctx, txQueries, audit.ActionServerhostsRegister, nil, &registered)
	})
	return serverhost, err
}

// VerifyServerhost godoc
// @Summary Verify a serverhost
// @Description Verify if a serverhost exists and belongs to the specified network
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.VerifyServerhostRequest true "Serverhost ID"
// @Success 200 {object} models.VerifyServerhostResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID verify_serverhost
// @Router /v0/serverhosts/verify [post]
func (s *HTTPNetworkScopedRequest) VerifyServerhost(w http.ResponseWriter, r *http.Request) {

	var req models.VerifyServerhostRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	// Validate request body
	if req.ServerhostID == "" {
		respondWithError(w, http.StatusBadRequest, "Serverhost ID is required")
		return
	}

	// Parse serverhost ID to UUID
	var serverhostUUID pgtype.UUID
	if err := serverhostUUID.Scan(req.ServerhostID); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid serverhost ID format")
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = req.ServerhostID
	}

	serverhost, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
	if !ok {
		return
	}

	response := models.VerifyServerhostResponse{
		Valid:         true,
		Message:       "Serverhost verified successfully",
		ServerhostID:  serverhost.ID.String(),
		HostName:      serverhost.HostName,
		NetworkID:     serverhost.McNetworkID.String(),
		MaximumMemory: serverhost.MaximumMemory,
		LastKeepAlive: formatTimestamptz(serverhost.LastKeepAlive),
	}

	respondWithJSON(w, http.StatusOK, response)
}

// ResolveServerhostGateway godoc
// @Summary Resolve a serverhost gateway target
// @Description Resolve and mark a serverhost gateway connection for a network
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.ResolveServerhostGatewayRequest true "Serverhost gateway target"
// @Success 200 {object} models.ResolveServerhostGatewayResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID resolve_serverhost_gateway
// @Router /v0/serverhost-gateway/resolve [post]
func (s *HTTPNetworkScopedRequest) ResolveServerhostGateway(w http.ResponseWriter, r *http.Request) {
	var req models.ResolveServerhostGatewayRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	serverhost, ok := s.resolveGatewayServerhost(w, r, req)
	if !ok {
		return
	}

	// Not audited on purpose: this is a machine heartbeat that only bumps
	// the gateway's last connection time and would flood the audit log.
	updatedServerhost, err := s.queries.UpdateServerhostGatewayLastConnected(r.Context(), serverhost.ID)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("update_serverhost_gateway_last_connected_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to update serverhost gateway status")
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = updatedServerhost.ID.String()
	}

	respondWithJSON(w, http.StatusOK, models.ResolveServerhostGatewayResponse{
		NetworkID:    updatedServerhost.McNetworkID.String(),
		ServerhostID: updatedServerhost.ID.String(),
		Slug:         updatedServerhost.ServerhostGatewaySlug,
		HostName:     updatedServerhost.HostName,
	})
}

func (s *HTTPNetworkScopedRequest) resolveGatewayServerhost(
	w http.ResponseWriter,
	r *http.Request,
	req models.ResolveServerhostGatewayRequest,
) (db.Serverhost, bool) {
	if req.ServerhostID == "" && req.Slug == "" {
		respondWithError(w, http.StatusBadRequest, "serverhost_id or slug is required")
		return db.Serverhost{}, false
	}

	if req.ServerhostID != "" {
		var serverhostUUID pgtype.UUID
		if err := serverhostUUID.Scan(req.ServerhostID); err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid serverhost ID format")
			return db.Serverhost{}, false
		}
		serverhost, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
		if !ok {
			return db.Serverhost{}, false
		}
		return *serverhost, true
	}

	serverhost, err := s.queries.GetServerhostByGatewaySlug(r.Context(), req.Slug)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Serverhost not found")
		return db.Serverhost{}, false
	}
	return serverhost, true
}

// DeactivateServerhost godoc
// @Summary Deactivate or reactivate a serverhost
// @Description Deactivate or reactivate a serverhost to prevent/allow new server allocations
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param serverhost_id query string true "Serverhost ID"
// @Param request body models.DeactivateServerhostRequest true "Deactivation status"
// @Success 200 {object} models.DeactivateServerhostResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID deactivate_serverhost
// @Router /v0/serverhosts/deactivate [patch]
func (s *HTTPNetworkScopedRequest) DeactivateServerhost(w http.ResponseWriter, r *http.Request) {

	var req models.DeactivateServerhostRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	serverhostUUID, ok := getRequiredUUIDParam(w, r, "serverhost_id")
	if !ok {
		return
	}
	serverhostID := serverhostUUID.String()

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = serverhostID
	}

	if _, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID); !ok {
		return
	}

	updatedServerhost, err := s.setServerhostDeactivated(r.Context(), serverhostUUID, req.Deactivated)
	messages := serverhostDeactivationMessages(req.Deactivated)
	if err != nil {
		s.respondWithServerhostWriteError(w, r, err, serverhostWriteFailure{
			event: messages.errorEvent, message: messages.errorResponse,
		})
		return
	}

	var deactivatedAtStr *string
	if updatedServerhost.DeactivatedAt.Valid {
		deactivatedAtStr = timestamptzPtr(updatedServerhost.DeactivatedAt)
	}

	response := models.DeactivateServerhostResponse{
		ServerhostID:  updatedServerhost.ID.String(),
		HostName:      updatedServerhost.HostName,
		Deactivated:   updatedServerhost.DeactivatedAt.Valid,
		DeactivatedAt: deactivatedAtStr,
		Message:       messages.success,
	}

	respondWithJSON(w, http.StatusOK, response)
}

type deactivationMessages struct {
	errorEvent    string
	errorResponse string
	success       string
}

func serverhostDeactivationMessages(deactivated bool) deactivationMessages {
	if deactivated {
		return deactivationMessages{
			errorEvent:    "deactivate_serverhost_failed",
			errorResponse: "Failed to deactivate serverhost",
			success:       "Serverhost deactivated successfully",
		}
	}
	return deactivationMessages{
		errorEvent:    "reactivate_serverhost_failed",
		errorResponse: "Failed to reactivate serverhost",
		success:       "Serverhost reactivated successfully",
	}
}

// setServerhostDeactivated deactivates or reactivates a serverhost.
func (s *HTTPNetworkScopedRequest) setServerhostDeactivated(
	ctx context.Context,
	serverhostID pgtype.UUID,
	deactivated bool,
) (db.Serverhost, error) {
	var serverhost db.Serverhost
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records whether it was active.
		existing, err := lockServerhost(ctx, txQueries, serverhostID)
		if err != nil {
			return err
		}
		updated, err := setServerhostDeactivatedWith(ctx, txQueries, serverhostID, deactivated)
		if err != nil {
			return err
		}
		serverhost = updated
		return s.recordServerhostWriteAuditEvent(
			ctx, txQueries, serverhostDeactivationAuditAction(deactivated), &existing, &updated,
		)
	})
	return serverhost, err
}

func setServerhostDeactivatedWith(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	serverhostID pgtype.UUID,
	deactivated bool,
) (db.Serverhost, error) {
	if deactivated {
		return queries.DeactivateServerhost(ctx, serverhostID)
	}
	return queries.ReactivateServerhost(ctx, serverhostID)
}

func (s *HTTPNetworkScopedRequest) handleServerhosts(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("serverhost_id") != "" {
		s.handleGetServerhost(w, r)
	} else {
		s.handleListServerhosts(w, r)
	}
}

// handleListServerhosts godoc
// @Summary List serverhosts
// @Description Get a list of serverhosts for a network
// @Tags serverhosts
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param active query bool false "Filter by active status (true = only active, false = only deactivated)"
// @Success 200 {object} models.ListServerhostsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_serverhosts
// @Router /v0/serverhosts [get]
func (s *HTTPNetworkScopedRequest) handleListServerhosts(w http.ResponseWriter, r *http.Request) {

	activeFilter := r.URL.Query().Get("active")

	serverhosts, err := s.listServerhosts(r.Context(), activeFilter)
	if err != nil {
		if event := wideevent.FromContext(r.Context()); event != nil {
			event.SetError("list_serverhosts_failed", err.Error())
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to get serverhosts")
		return
	}

	serverhosts = filterServerhostsByActive(serverhosts, activeFilter)

	summaries := make([]models.ServerhostSummary, len(serverhosts))
	for i, sh := range serverhosts {
		summaries[i] = s.convertServerhostToSummary(sh)
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ResultCount = new(len(summaries))
	}

	response := models.ListServerhostsResponse{
		Serverhosts: summaries,
		Count:       len(summaries),
	}

	respondWithJSON(w, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) listServerhosts(ctx context.Context, activeFilter string) ([]db.Serverhost, error) {
	if activeFilter == "true" {
		return s.queries.ListActiveServerhosts(ctx)
	}
	return s.queries.ListServerhosts(ctx)
}

func filterServerhostsByActive(serverhosts []db.Serverhost, activeFilter string) []db.Serverhost {
	if activeFilter != "false" {
		return serverhosts
	}

	var deactivatedOnly []db.Serverhost
	for _, serverhost := range serverhosts {
		if serverhost.DeactivatedAt.Valid {
			deactivatedOnly = append(deactivatedOnly, serverhost)
		}
	}
	return deactivatedOnly
}

func (s *HTTPNetworkScopedRequest) handleGetServerhost(w http.ResponseWriter, r *http.Request) {

	serverhostUUID, ok := getRequiredUUIDParam(w, r, "serverhost_id")
	if !ok {
		return
	}
	serverhostID := serverhostUUID.String()

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = serverhostID
	}

	serverhost, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
	if !ok {
		return
	}

	var deactivatedAtStr *string
	if serverhost.DeactivatedAt.Valid {
		deactivatedAtStr = timestamptzPtr(serverhost.DeactivatedAt)
	}

	var startedAtStr *string
	if serverhost.StartedAt.Valid {
		startedAtStr = timestamptzPtr(serverhost.StartedAt)
	}

	var gatewayLastConnectedAtStr *string
	if serverhost.ServerhostGatewayLastConnectedAt.Valid {
		gatewayLastConnectedAtStr = timestamptzPtr(serverhost.ServerhostGatewayLastConnectedAt)
	}

	response := models.GetServerhostResponse{
		ServerhostID:                     serverhost.ID.String(),
		NetworkID:                        serverhost.McNetworkID.String(),
		HostName:                         serverhost.HostName,
		MaximumMemory:                    serverhost.MaximumMemory,
		TargetedVersion:                  pgutil.TextPtr(serverhost.TargetedVersion),
		AutoUpdateTargetedVersion:        serverhost.AutoUpdateTargetedVersion,
		InstalledJavaVersions:            serverhost.InstalledJavaVersions,
		TotalMemoryBytes:                 pgutil.Int8Ptr(serverhost.TotalMemoryBytes),
		TotalDiskSpaceBytes:              pgutil.Int8Ptr(serverhost.TotalDiskSpaceBytes),
		AvailableDiskSpaceBytes:          pgutil.Int8Ptr(serverhost.AvailableDiskSpaceBytes),
		OperatingSystem:                  pgutil.TextPtr(serverhost.OperatingSystem),
		OperatingSystemVersion:           pgutil.TextPtr(serverhost.OperatingSystemVersion),
		Architecture:                     pgutil.TextPtr(serverhost.Architecture),
		LastKeepAlive:                    formatTimestamptz(serverhost.LastKeepAlive),
		Deactivated:                      serverhost.DeactivatedAt.Valid,
		DeactivatedAt:                    deactivatedAtStr,
		StartedAt:                        startedAtStr,
		ServerhostGatewaySlug:            serverhost.ServerhostGatewaySlug,
		ServerhostGatewayLastConnectedAt: gatewayLastConnectedAtStr,
		ServerhostAccessMode:             serverhost.ServerhostAccessMode,
		ServerhostCustomURL:              pgutil.TextPtr(serverhost.ServerhostCustomUrl),
		CreatedAt:                        formatTimestamptz(serverhost.CreatedAt),
		UpdatedAt:                        formatTimestamptz(serverhost.UpdatedAt),
	}

	respondWithJSON(w, http.StatusOK, response)
}

// handleUpdateServerhost godoc
// @Summary Update a serverhost
// @Description Update an existing serverhost
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param serverhost_id query string true "Serverhost ID"
// @Param request body models.UpdateServerhostRequest true "Serverhost details"
// @Success 200 {object} models.UpdateServerhostResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_serverhost
// @Router /v0/serverhosts [put]
func (s *HTTPNetworkScopedRequest) handleUpdateServerhost(w http.ResponseWriter, r *http.Request) {

	serverhostUUID, ok := getRequiredUUIDParam(w, r, "serverhost_id")
	if !ok {
		return
	}
	serverhostID := serverhostUUID.String()

	var req models.UpdateServerhostRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	if validationError := validateUpdateServerhostRequest(req); validationError != "" {
		respondWithError(w, http.StatusBadRequest, validationError)
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = serverhostID
	}

	existingServerhost, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
	if !ok {
		return
	}

	updateParams, validationError := prepareServerhostUpdate(serverhostUUID, req, *existingServerhost)
	if validationError != "" {
		respondWithError(w, http.StatusBadRequest, validationError)
		return
	}

	updatedServerhost, err := s.executeServerhostUpdate(r.Context(), updateParams)
	if err != nil {
		s.respondWithServerhostWriteError(w, r, err, serverhostWriteFailure{
			event: "update_serverhost_failed", message: "Failed to update serverhost",
		})
		return
	}

	response := models.UpdateServerhostResponse{
		ServerhostID:                     updatedServerhost.ID.String(),
		NetworkID:                        updatedServerhost.McNetworkID.String(),
		HostName:                         updatedServerhost.HostName,
		MaximumMemory:                    updatedServerhost.MaximumMemory,
		TargetedVersion:                  pgutil.TextPtr(updatedServerhost.TargetedVersion),
		AutoUpdateTargetedVersion:        updatedServerhost.AutoUpdateTargetedVersion,
		InstalledJavaVersions:            updatedServerhost.InstalledJavaVersions,
		TotalMemoryBytes:                 pgutil.Int8Ptr(updatedServerhost.TotalMemoryBytes),
		TotalDiskSpaceBytes:              pgutil.Int8Ptr(updatedServerhost.TotalDiskSpaceBytes),
		AvailableDiskSpaceBytes:          pgutil.Int8Ptr(updatedServerhost.AvailableDiskSpaceBytes),
		OperatingSystem:                  pgutil.TextPtr(updatedServerhost.OperatingSystem),
		OperatingSystemVersion:           pgutil.TextPtr(updatedServerhost.OperatingSystemVersion),
		Architecture:                     pgutil.TextPtr(updatedServerhost.Architecture),
		LastKeepAlive:                    formatTimestamptz(updatedServerhost.LastKeepAlive),
		Deactivated:                      updatedServerhost.DeactivatedAt.Valid,
		DeactivatedAt:                    timestamptzPtr(updatedServerhost.DeactivatedAt),
		StartedAt:                        timestamptzPtr(updatedServerhost.StartedAt),
		ServerhostGatewaySlug:            updatedServerhost.ServerhostGatewaySlug,
		ServerhostGatewayLastConnectedAt: timestamptzPtr(updatedServerhost.ServerhostGatewayLastConnectedAt),
		ServerhostAccessMode:             updatedServerhost.ServerhostAccessMode,
		ServerhostCustomURL:              pgutil.TextPtr(updatedServerhost.ServerhostCustomUrl),
		CreatedAt:                        formatTimestamptz(updatedServerhost.CreatedAt),
		UpdatedAt:                        formatTimestamptz(updatedServerhost.UpdatedAt),
		Message:                          "Serverhost updated successfully",
	}

	respondWithJSON(w, http.StatusOK, response)
}

// executeServerhostUpdate replaces a serverhost's editable settings.
func (s *HTTPNetworkScopedRequest) executeServerhostUpdate(
	ctx context.Context,
	params db.UpdateServerhostByNetworkParams,
) (db.Serverhost, error) {
	var serverhost db.Serverhost
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records the values replaced.
		existing, err := lockServerhost(ctx, txQueries, params.ID)
		if err != nil {
			return err
		}
		updated, err := txQueries.UpdateServerhost(ctx, params)
		if err != nil {
			return err
		}
		serverhost = updated
		return s.recordServerhostWriteAuditEvent(ctx, txQueries, audit.ActionServerhostsUpdate, &existing, &updated)
	})
	return serverhost, err
}

// handleDeleteServerhost godoc
// @Summary Delete a serverhost
// @Description Delete an existing serverhost together with its network passwords: those named "serverhost-<serverhost_id>" or starting with "serverhost-<serverhost_id>-". The serverhosts delete permission is enough for both.
// @Tags serverhosts
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param serverhost_id query string true "Serverhost ID"
// @Success 200 {object} models.DeleteServerhostResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_serverhost
// @Router /v0/serverhosts [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteServerhost(w http.ResponseWriter, r *http.Request) {

	serverhostUUID, ok := getRequiredUUIDParam(w, r, "serverhost_id")
	if !ok {
		return
	}
	serverhostID := serverhostUUID.String()

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerhostID = serverhostID
	}

	serverhost, ok := s.loadServerhostForNetwork(r.Context(), w, serverhostUUID)
	if !ok {
		return
	}

	if err := s.executeServerhostDelete(r.Context(), serverhostUUID); err != nil {
		s.respondWithServerhostWriteError(w, r, err, serverhostDeleteFailure)
		return
	}

	response := models.DeleteServerhostResponse{
		ServerhostID: serverhost.ID.String(),
		HostName:     serverhost.HostName,
		Message:      "Serverhost deleted successfully",
	}

	respondWithJSON(w, http.StatusOK, response)
}

var (
	serverhostUsageFailure  = serverhostWriteFailure{event: "get_serverhost_usage_failed", message: "Failed to check serverhost usage"}
	serverhostDeleteFailure = serverhostWriteFailure{event: "delete_serverhost_failed", message: "Failed to delete serverhost"}
)

// executeServerhostDelete deletes a serverhost that runs no active servers,
// together with the network passwords (API keys) named for it, each as
// deleting that password alone would.
func (s *HTTPNetworkScopedRequest) executeServerhostDelete(ctx context.Context, serverhostID pgtype.UUID) error {
	var passwords []db.McNetworkPassword
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := lockServerhost(ctx, txQueries, serverhostID)
		if err != nil {
			return err
		}
		usageCount, err := txQueries.GetServerhostUsageCount(ctx, serverhostID)
		if err != nil {
			return &serverhostWriteError{failure: serverhostUsageFailure, cause: err}
		}
		if usageCount > 0 {
			return conflictOperationError("Cannot delete serverhost: it has active servers running")
		}
		passwords, err = txQueries.GetServerhostPasswordsForUpdate(ctx, serverhostID)
		if err != nil {
			return err
		}
		if err := txQueries.DeleteServerhost(ctx, serverhostID); err != nil {
			return err
		}
		if err := s.recordServerhostWriteAuditEvent(ctx, txQueries, audit.ActionServerhostsDelete, &existing, nil); err != nil {
			return err
		}
		for _, password := range passwords {
			if err := s.recordAndDeleteLockedNetworkPassword(ctx, txQueries, password); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, password := range passwords {
		s.forgetDeletedNetworkPassword(ctx, password)
	}
	return nil
}

// lockServerhost returns and locks a serverhost in the transaction of
// queries. A serverhost deleted since the handler loaded it is not found.
func lockServerhost(ctx context.Context, queries dbscope.NetworkQueries, serverhostID pgtype.UUID) (db.Serverhost, error) {
	serverhost, err := queries.GetServerhostForUpdate(ctx, serverhostID)
	if err != nil {
		return db.Serverhost{}, scopedLookupOperationError(err, "Serverhost not found", "Failed to retrieve serverhost")
	}
	return serverhost, nil
}

// serverhostWriteFailure is how a failed serverhost write is reported: the
// wide event's error type and the response's message.
type serverhostWriteFailure struct {
	event   string
	message string
}

// serverhostWriteError is a step of a serverhost write that failed and is
// reported as its own failure rather than the write's.
type serverhostWriteError struct {
	failure serverhostWriteFailure
	cause   error
}

func (e *serverhostWriteError) Error() string {
	return e.failure.message + ": " + e.cause.Error()
}

func (e *serverhostWriteError) Unwrap() error {
	return e.cause
}

// respondWithServerhostWriteError responds to a failed serverhost write.
// Operation errors keep their status. Other errors are internal and reported
// as the failed step's failure, or as fallback.
func (s *HTTPNetworkScopedRequest) respondWithServerhostWriteError(
	w http.ResponseWriter,
	r *http.Request,
	err error,
	fallback serverhostWriteFailure,
) {
	if s.respondWithOperationError(w, err) {
		return
	}
	failure, cause := fallback, err
	var stepErr *serverhostWriteError
	if errors.As(err, &stepErr) {
		failure, cause = stepErr.failure, stepErr.cause
	}
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.SetError(failure.event, cause.Error())
	}
	respondWithError(w, http.StatusInternalServerError, failure.message)
}

// convertServerhostToSummary converts a database Serverhost to a response summary
func (s *HTTPNetworkScopedRequest) convertServerhostToSummary(serverhost db.Serverhost) models.ServerhostSummary {
	var deactivatedAtStr *string
	if serverhost.DeactivatedAt.Valid {
		deactivatedAtStr = timestamptzPtr(serverhost.DeactivatedAt)
	}

	var startedAtStr *string
	if serverhost.StartedAt.Valid {
		startedAtStr = timestamptzPtr(serverhost.StartedAt)
	}

	var gatewayLastConnectedAtStr *string
	if serverhost.ServerhostGatewayLastConnectedAt.Valid {
		gatewayLastConnectedAtStr = timestamptzPtr(serverhost.ServerhostGatewayLastConnectedAt)
	}

	var version *string
	if serverhost.Version.Valid {
		version = new(serverhost.Version.String)
	}

	targetedVersion := pgutil.TextPtr(serverhost.TargetedVersion)

	return models.ServerhostSummary{
		ServerhostID:                     serverhost.ID.String(),
		NetworkID:                        serverhost.McNetworkID.String(),
		HostName:                         serverhost.HostName,
		MaximumMemory:                    serverhost.MaximumMemory,
		Version:                          version,
		TargetedVersion:                  targetedVersion,
		AutoUpdateTargetedVersion:        serverhost.AutoUpdateTargetedVersion,
		InstalledJavaVersions:            serverhost.InstalledJavaVersions,
		TotalMemoryBytes:                 pgutil.Int8Ptr(serverhost.TotalMemoryBytes),
		TotalDiskSpaceBytes:              pgutil.Int8Ptr(serverhost.TotalDiskSpaceBytes),
		AvailableDiskSpaceBytes:          pgutil.Int8Ptr(serverhost.AvailableDiskSpaceBytes),
		OperatingSystem:                  pgutil.TextPtr(serverhost.OperatingSystem),
		OperatingSystemVersion:           pgutil.TextPtr(serverhost.OperatingSystemVersion),
		Architecture:                     pgutil.TextPtr(serverhost.Architecture),
		LastKeepAlive:                    formatTimestamptz(serverhost.LastKeepAlive),
		Deactivated:                      serverhost.DeactivatedAt.Valid,
		DeactivatedAt:                    deactivatedAtStr,
		StartedAt:                        startedAtStr,
		ServerhostGatewaySlug:            serverhost.ServerhostGatewaySlug,
		ServerhostGatewayLastConnectedAt: gatewayLastConnectedAtStr,
		ServerhostAccessMode:             serverhost.ServerhostAccessMode,
		ServerhostCustomURL:              pgutil.TextPtr(serverhost.ServerhostCustomUrl),
		CreatedAt:                        formatTimestamptz(serverhost.CreatedAt),
		UpdatedAt:                        formatTimestamptz(serverhost.UpdatedAt),
	}
}

func normalizeServerhostAccessMode(mode string) string {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "", "MANAGED_GATEWAY":
		return "MANAGED_GATEWAY"
	case "CUSTOM_DIRECT":
		return "CUSTOM_DIRECT"
	default:
		return mode
	}
}

func validateUpdateServerhostRequest(req models.UpdateServerhostRequest) string {
	if req.HostName == "" {
		return "Host name is required"
	}
	if req.MaximumMemory <= 0 {
		return "Maximum memory must be greater than 0"
	}
	return ""
}

func prepareServerhostUpdate(
	serverhostID pgtype.UUID,
	req models.UpdateServerhostRequest,
	existingServerhost db.Serverhost,
) (db.UpdateServerhostByNetworkParams, string) {
	accessMode := normalizeServerhostAccessMode(req.ServerhostAccessMode)
	customURLInput := req.ServerhostCustomURL
	if strings.TrimSpace(req.ServerhostAccessMode) == "" {
		accessMode = existingServerhost.ServerhostAccessMode
		if customURLInput == nil && existingServerhost.ServerhostCustomUrl.Valid {
			customURLInput = new(existingServerhost.ServerhostCustomUrl.String)
		}
	}

	customURL, validationError := validateServerhostCustomURL(accessMode, customURLInput)
	return db.UpdateServerhostByNetworkParams{
		ID:                   serverhostID,
		HostName:             req.HostName,
		MaximumMemory:        req.MaximumMemory,
		ServerhostAccessMode: accessMode,
		ServerhostCustomUrl:  customURL,
	}, validationError
}

func validateServerhostCustomURL(
	accessMode string,
	rawURL *string,
) (string, string) {
	if accessMode != "MANAGED_GATEWAY" && accessMode != "CUSTOM_DIRECT" {
		return "", "Invalid serverhost access mode"
	}
	if accessMode == "MANAGED_GATEWAY" {
		return "", ""
	}
	if rawURL == nil || strings.TrimSpace(*rawURL) == "" {
		return "", "Custom direct URL is required"
	}

	trimmed := strings.TrimRight(strings.TrimSpace(*rawURL), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", "Custom direct URL is invalid"
	}
	validScheme := parsed.Scheme == "https" || parsed.Scheme == "http" && isLocalhostHost(parsed.Hostname())
	if !validScheme {
		return "", "Custom direct URL must use https, except localhost for development"
	}
	return trimmed, ""
}

func isLocalhostHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
