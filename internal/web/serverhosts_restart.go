package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/serverhost"
	"controller-v2/internal/wideevent"

	"go.uber.org/zap"
)

// handleRestartServerhosts godoc
// @Summary Restart serverhosts
// @Description Ask one or more serverhosts to restart themselves without updating and without stopping their servers.
// @Description Every serverhost must belong to the network; if any is unknown, none is restarted.
// @Description The response reports per serverhost whether it acknowledged the request, so it is 200 even when some did not.
// @Tags serverhosts
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.RestartServerhostsRequest true "Serverhosts to restart"
// @Success 200 {object} models.RestartServerhostsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID restart_serverhosts
// @Router /v0/serverhosts/restart [post]
func (s *HTTPNetworkScopedRequest) handleRestartServerhosts(w http.ResponseWriter, r *http.Request) {
	var req models.RestartServerhostsRequest
	if !readJSONBody(w, r, &req) {
		return
	}

	serverhostIDs, err := parseServerhostRestartIDs(req.ServerhostIDs)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return
	}

	if event := wideevent.FromContext(r.Context()); event != nil {
		event.Add(zap.Strings("serverhost_ids", serverhostIDs))
	}

	serverhosts, err := s.queries.ListServerhosts(r.Context())
	if err != nil {
		respondWithInternalError(w, err, "Failed to retrieve serverhosts")
		return
	}
	targets, unknown := matchServerhostRestartTargets(serverhostIDs, serverhosts)
	if len(unknown) > 0 {
		respondWithError(w, http.StatusNotFound, "Serverhost not found: "+strings.Join(unknown, ", "))
		return
	}

	// Record once the request is valid, before any restart request is
	// dispatched: the events mean the request was accepted.
	if err := s.recordServerhostRestartAuditEvents(r.Context(), s.queries, targets); err != nil {
		respondWithInternalError(w, err, "Failed to restart serverhosts")
		return
	}

	// The events say every restart was sent, so a client that disconnects
	// now must not cancel the requests; each still has its own timeout.
	dispatchCtx := context.WithoutCancel(r.Context())
	targetIDs := serverhostIDsOf(targets)
	outcomes := s.serverhostRestartDispatcher.DispatchRestarts(dispatchCtx, s.networkID, targetIDs)
	results := serverhostRestartResults(targets, outcomes)
	respondWithJSON(w, http.StatusOK, models.RestartServerhostsResponse{Results: results})
}

// parseServerhostRestartIDs returns ids in lowercase without duplicates, in
// the order they first appear. It fails when ids is empty or any ID is not a
// UUID.
func parseServerhostRestartIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("serverhost_ids is required")
	}
	seen := make(map[string]struct{}, len(ids))
	parsed := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if !IsValidUUID(id) {
			return nil, fmt.Errorf("invalid serverhost_ids: %q is not a UUID", id)
		}
		// pgtype.UUID formats IDs in lowercase, so this is how they compare.
		id = strings.ToLower(id)
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		parsed = append(parsed, id)
	}
	return parsed, nil
}

// matchServerhostRestartTargets returns the serverhosts that ids name, in ids
// order, and the IDs that name none of serverhosts.
func matchServerhostRestartTargets(ids []string, serverhosts []db.Serverhost) (targets []db.Serverhost, unknown []string) {
	byID := make(map[string]db.Serverhost, len(serverhosts))
	for _, serverhost := range serverhosts {
		byID[serverhost.ID.String()] = serverhost
	}
	targets = make([]db.Serverhost, 0, len(ids))
	for _, id := range ids {
		serverhost, ok := byID[id]
		if !ok {
			unknown = append(unknown, id)
			continue
		}
		targets = append(targets, serverhost)
	}
	return targets, unknown
}

func serverhostIDsOf(serverhosts []db.Serverhost) []string {
	ids := make([]string, len(serverhosts))
	for i, serverhost := range serverhosts {
		ids[i] = serverhost.ID.String()
	}
	return ids
}

// serverhostRestartResults pairs each target with the outcome at the same
// position, so outcomes must come from dispatching the targets' IDs.
func serverhostRestartResults(
	targets []db.Serverhost,
	outcomes []serverhost.RestartOutcome,
) []models.ServerhostRestartResult {
	results := make([]models.ServerhostRestartResult, len(targets))
	for i, target := range targets {
		results[i] = models.ServerhostRestartResult{
			ServerhostID: target.ID.String(),
			HostName:     target.HostName,
			Acknowledged: outcomes[i].Acknowledged,
			Error:        outcomes[i].ErrorMessage,
		}
	}
	return results
}
