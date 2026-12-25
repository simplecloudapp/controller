package web

import (
	"encoding/json"
	"net/http"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
)

const auditLogAPIKeyForbiddenMessage = "API keys cannot read the audit log; use a user account with the audit_log:read permission"

// handleListAuditEvents godoc
// @Summary List audit events
// @Description Lists the network's audit events, newest first. Requires the audit_log:read permission, which covers every event in the network regardless of the caller's other permissions. API keys (network passwords) cannot read the audit log. To get the next page, pass next_cursor as cursor with the same filters.
// @Tags audit
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param from query string false "Earliest occurrence, inclusive (RFC 3339)" format(date-time)
// @Param to query string false "Latest occurrence, exclusive (RFC 3339)" format(date-time)
// @Param action query string false "Action, for example server_groups.update"
// @Param resource_type query string false "Resource type, for example server_groups"
// @Param resource_id query string false "Resource ID"
// @Param actor_id query string false "User ID or API key ID"
// @Param limit query int false "Page size" minimum(1) maximum(200) default(50)
// @Param cursor query string false "next_cursor from the previous page"
// @Success 200 {object} models.ListAuditEventsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_audit_events
// @Router /v0/audit-events [get]
func (s *HTTPNetworkScopedRequest) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	// Password authentication has full access and so passes the route's
	// permission check; the audit log is still closed to API keys.
	if s.authResult.IsFullAccess || s.authResult.APIKeyID != "" {
		respondWithError(w, http.StatusForbidden, auditLogAPIKeyForbiddenMessage)
		return
	}

	query := r.URL.Query()
	request, err := audit.ParseListRequest(audit.ListQuery{
		From:         query.Get("from"),
		To:           query.Get("to"),
		Action:       query.Get("action"),
		ResourceType: query.Get("resource_type"),
		ResourceID:   query.Get("resource_id"),
		ActorID:      query.Get("actor_id"),
		Limit:        query.Get("limit"),
		Cursor:       query.Get("cursor"),
	})
	if err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return
	}

	rows, err := s.queries.ListAuditEvents(r.Context(), request.QueryParams())
	if err != nil {
		respondWithInternalError(w, err, "Failed to list audit events")
		return
	}
	page, next := request.Page(rows)

	response := models.ListAuditEventsResponse{Events: auditEventModels(page)}
	if next != nil {
		cursor := audit.EncodeCursor(*next)
		response.NextCursor = &cursor
	}
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ResultCount = new(len(response.Events))
	}
	respondWithJSON(w, http.StatusOK, response)
}

// auditEventModels maps stored events to the API. The client IP is stored but
// deliberately not exposed.
func auditEventModels(rows []db.AuditEvent) []models.AuditEvent {
	events := make([]models.AuditEvent, len(rows))
	for i, row := range rows {
		var changes json.RawMessage
		if len(row.Changes) > 0 {
			changes = row.Changes
		}
		events[i] = models.AuditEvent{
			ID:         row.ID.String(),
			OccurredAt: formatTimestamptz(row.OccurredAt),
			Actor: models.AuditEventActor{
				Type: row.ActorType,
				ID:   row.ActorID,
				Name: textPtr(row.ActorName),
			},
			Action: row.Action,
			Resource: models.AuditEventResource{
				Type: row.ResourceType,
				ID:   row.ResourceID,
				Name: textPtr(row.ResourceName),
			},
			Changes:   changes,
			RequestID: row.RequestID,
		}
	}
	return events
}

func textPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}
