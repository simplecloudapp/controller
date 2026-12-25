package models

import "encoding/json"

// AuditEventActor is who performed an audited action.
// @Description Who performed an audited action
type AuditEventActor struct {
	Type string `json:"type" enums:"user,api_key" example:"user"`
	// ID is the user's ID or the API key's (network password's) ID.
	ID string `json:"id" example:"user_2abc"`
	// Name is a snapshot taken when the event was recorded: the user's email
	// or the API key's name. It is null when unknown, such as for unnamed keys.
	Name *string `json:"name" example:"alice@example.com"`
}

// AuditEventResource is what an audited action affected.
// @Description What an audited action affected
type AuditEventResource struct {
	Type string `json:"type" example:"server_groups"`
	ID   string `json:"id" example:"123e4567-e89b-12d3-a456-426614174000"`
	// Name is a snapshot taken when the event was recorded, or null.
	Name *string `json:"name" example:"lobby"`
}

// AuditEvent is one recorded action.
// @Description One recorded action in a network's audit log
type AuditEvent struct {
	ID         string             `json:"id" example:"0192a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"`
	OccurredAt string             `json:"occurred_at" example:"2026-10-09T12:30:00.123456Z"`
	Actor      AuditEventActor    `json:"actor"`
	Action     string             `json:"action" example:"server_groups.update"`
	Resource   AuditEventResource `json:"resource"`
	// Changes maps each changed field to {"from": old, "to": new}, or to
	// {"changed": true} for redacted fields. Over the size cap it is
	// {"_truncated": true, "fields": [names]}, without fields when the names
	// alone are too long. It is null when the action records no changes.
	Changes json.RawMessage `json:"changes" swaggertype:"object"`
	// RequestID correlates the event with request logs. Clients may set it.
	RequestID string `json:"request_id" example:"req_01J9Z3"`
}

// ListAuditEventsResponse is a page of audit events, newest first.
// @Description A page of audit events, newest first
type ListAuditEventsResponse struct {
	Events []AuditEvent `json:"events"`
	// NextCursor fetches the next page when passed as cursor with the same
	// filters. It is null on the last page.
	NextCursor *string `json:"next_cursor" example:"MjAyNi0xMC0wOVQxMjozMDowMC4xMjM0NTZafDAxOTJhMWIyLWMzZDQtN2U1Zi04YTliLTBjMWQyZTNmNGE1Yg"`
}
