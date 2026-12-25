package dbscope

import (
	"context"
	"errors"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// ErrIncompleteAuditEventCursor reports a cursor with only one of its time and ID set.
var ErrIncompleteAuditEventCursor = errors.New("audit event cursor needs both occurred_at and id")

// InsertAuditEvent records an audit event in this network, replacing arg.NetworkID.
func (s NetworkQueries) InsertAuditEvent(ctx context.Context, arg db.InsertAuditEventParams) error {
	arg.NetworkID = s.networkID
	return db.New(s.executor).InsertAuditEvent(ctx, arg)
}

// ErrMixedAuditEventBatch reports batched audit events that do not share the
// values InsertAuditEvents stores once for all of them.
var ErrMixedAuditEventBatch = errors.New("batched audit events must share their time, actor, request ID, and client IP")

// InsertAuditEvents records the audit events of one request in this network
// with one statement, ignoring each event's NetworkID. The events must share
// OccurredAt, the actor, RequestID, and ClientIp; otherwise nothing is stored
// and the error is ErrMixedAuditEventBatch. No events stores nothing.
func (s NetworkQueries) InsertAuditEvents(ctx context.Context, events []db.InsertAuditEventParams) error {
	if len(events) == 0 {
		return nil
	}
	first := events[0]
	arg := db.InsertAuditEventsParams{
		NetworkID:     s.networkID,
		OccurredAt:    first.OccurredAt,
		ActorType:     first.ActorType,
		ActorID:       first.ActorID,
		ActorName:     first.ActorName,
		RequestID:     first.RequestID,
		ClientIp:      first.ClientIp,
		Ids:           make([]pgtype.UUID, 0, len(events)),
		Actions:       make([]string, 0, len(events)),
		ResourceTypes: make([]string, 0, len(events)),
		ResourceIds:   make([]string, 0, len(events)),
		ResourceNames: make([]string, 0, len(events)),
		Changes:       make([]string, 0, len(events)),
	}
	for _, event := range events {
		if !sameAuditEventOrigin(first, event) {
			return ErrMixedAuditEventBatch
		}
		arg.Ids = append(arg.Ids, event.ID)
		arg.Actions = append(arg.Actions, event.Action)
		arg.ResourceTypes = append(arg.ResourceTypes, event.ResourceType)
		arg.ResourceIds = append(arg.ResourceIds, event.ResourceID)
		// The query stores empty names and changes as NULL.
		arg.ResourceNames = append(arg.ResourceNames, event.ResourceName.String)
		arg.Changes = append(arg.Changes, string(event.Changes))
	}
	return db.New(s.executor).InsertAuditEvents(ctx, arg)
}

func sameAuditEventOrigin(a, b db.InsertAuditEventParams) bool {
	sameIP := (a.ClientIp == nil) == (b.ClientIp == nil) && (a.ClientIp == nil || *a.ClientIp == *b.ClientIp)
	return a.OccurredAt.Valid == b.OccurredAt.Valid && a.OccurredAt.Time.Equal(b.OccurredAt.Time) &&
		a.ActorType == b.ActorType && a.ActorID == b.ActorID && a.ActorName == b.ActorName &&
		a.RequestID == b.RequestID && sameIP
}

// ListAuditEvents returns this network's audit events newest first, replacing arg.NetworkID.
// A cursor must set both CursorOccurredAt and CursorID, or neither.
func (s NetworkQueries) ListAuditEvents(ctx context.Context, arg db.ListAuditEventsParams) ([]db.AuditEvent, error) {
	if arg.CursorOccurredAt.Valid != arg.CursorID.Valid {
		return nil, ErrIncompleteAuditEventCursor
	}
	arg.NetworkID = s.networkID
	return db.New(s.executor).ListAuditEvents(ctx, arg)
}

// GetNetworkPasswordName returns the current name of this network's password
// (API key) with the given ID, which may be NULL. A key from another network
// returns pgx.ErrNoRows.
func (s NetworkQueries) GetNetworkPasswordName(ctx context.Context, id pgtype.UUID) (pgtype.Text, error) {
	return db.New(s.executor).GetNetworkPasswordName(ctx, db.GetNetworkPasswordNameParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}
