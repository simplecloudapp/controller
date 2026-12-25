package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// errAuditRecordFailed reports that an audit event could not be recorded.
// Everything on the audit path returns errors that match it with errors.Is
// and never unwrap to their cause, including a lookup an event needs for its
// resource name: a database error from the audit path, such as a unique
// violation, must not pass for an error of the caller's own write, which
// handlers turn into 404 or 409. The message keeps the cause for logs.
var errAuditRecordFailed = errors.New("audit event could not be recorded")

// auditRecordError is an opaque audit recording failure; see
// errAuditRecordFailed.
type auditRecordError struct {
	message string
}

func (e *auditRecordError) Error() string {
	return e.message
}

// Is matches errAuditRecordFailed only. There is deliberately no Unwrap.
func (e *auditRecordError) Is(target error) bool {
	return target == errAuditRecordFailed
}

func auditRecordFailure(operation string, cause error) error {
	return &auditRecordError{message: operation + ": " + cause.Error()}
}

// recordAuditEvent records draft as an action this request's caller performed.
// It fills in the event ID, time, actor, request ID, and client IP. An update
// that changed no recordable field records nothing; see audit.Event.NoOp.
//
// Pass the transaction's queries from withNetworkTransaction so the event
// commits or rolls back together with the change it describes, and return its
// error from the transaction callback so a failed record aborts the change.
// The error is opaque and matches errAuditRecordFailed; handlers respond 500.
// Non-transactional queries work too when there is no database change to pair
// the event with.
func (s *HTTPNetworkScopedRequest) recordAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	draft audit.Draft,
) error {
	actor, err := s.resolveAuditActor(ctx, queries)
	if err != nil {
		return auditRecordFailure("record audit event", err)
	}
	event, err := audit.NewEvent(actor, draft)
	if err != nil {
		return auditRecordFailure("record audit event", err)
	}
	if event.NoOp {
		return nil
	}
	id, err := newAuditEventID(s.idGenerator)
	if err != nil {
		return auditRecordFailure("record audit event", err)
	}
	params := event.InsertParams(id, currentTime(s.clock), s.requestID, s.clientIP)
	if err := queries.InsertAuditEvent(ctx, params); err != nil {
		return auditRecordFailure("record audit event", err)
	}
	return nil
}

// recordAuditEvents records drafts as actions this request's caller performed,
// with one insert for all of them. It fills in what recordAuditEvent does;
// the events share their time. Use it with the transaction's queries like
// recordAuditEvent: a failure records none of them, and no-op updates are
// left out. No drafts records nothing.
func (s *HTTPNetworkScopedRequest) recordAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	drafts []audit.Draft,
) error {
	if len(drafts) == 0 {
		return nil
	}
	actor, err := s.resolveAuditActor(ctx, queries)
	if err != nil {
		return auditRecordFailure("record audit events", err)
	}
	occurredAt := currentTime(s.clock)
	params := make([]db.InsertAuditEventParams, 0, len(drafts))
	for _, draft := range drafts {
		event, err := audit.NewEvent(actor, draft)
		if err != nil {
			return auditRecordFailure("record audit events", err)
		}
		if event.NoOp {
			continue
		}
		id, err := newAuditEventID(s.idGenerator)
		if err != nil {
			return auditRecordFailure("record audit events", err)
		}
		params = append(params, event.InsertParams(id, occurredAt, s.requestID, s.clientIP))
	}
	if len(params) == 0 {
		return nil
	}
	if err := queries.InsertAuditEvents(ctx, params); err != nil {
		return auditRecordFailure("record audit events", err)
	}
	return nil
}

// resolveAuditActor returns the caller, looking it up only for the request's
// first audit event; see lookupAuditActor. Failed lookups are not kept, so
// each attempt fails the same way.
func (s *HTTPNetworkScopedRequest) resolveAuditActor(ctx context.Context, queries dbscope.NetworkQueries) (audit.Actor, error) {
	if s.auditActor != nil {
		return *s.auditActor, nil
	}
	actor, err := s.lookupAuditActor(ctx, queries)
	if err != nil {
		return audit.Actor{}, err
	}
	s.auditActor = &actor
	return actor, nil
}

// lookupAuditActor identifies the caller: the API key it authenticated with,
// with the key's current name, or the JWT user. Anything else is
// audit.ErrUnknownActor.
func (s *HTTPNetworkScopedRequest) lookupAuditActor(ctx context.Context, queries dbscope.NetworkQueries) (audit.Actor, error) {
	if s.authResult.APIKeyID == "" {
		if s.authResult.IsFullAccess {
			return audit.Actor{}, fmt.Errorf("%w: password authentication without an API key ID", audit.ErrUnknownActor)
		}
		return audit.UserActor(s.authResult.Claims)
	}

	var keyID pgtype.UUID
	if err := keyID.Scan(s.authResult.APIKeyID); err != nil {
		return audit.Actor{}, fmt.Errorf("%w: API key ID is not a UUID", audit.ErrUnknownActor)
	}
	// A key deleted since authentication has no name left to snapshot.
	name, err := queries.GetNetworkPasswordName(ctx, keyID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return audit.Actor{}, fmt.Errorf("look up API key name: %w", err)
	}
	return audit.APIKeyActor(keyID.String(), name)
}

func newAuditEventID(generator IDGenerator) (pgtype.UUID, error) {
	if generator == nil {
		generator = defaultIDGenerator()
	}
	raw, err := generator.UUIDv7()
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("generate audit event ID: %w", err)
	}
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		return pgtype.UUID{}, fmt.Errorf("generate audit event ID: %w", err)
	}
	return id, nil
}

// requestAuditOrigin returns the request ID and client IP recorded with audit
// events. The request ID may be client-supplied and only serves correlation.
// An undeterminable client IP is nil rather than an error.
func requestAuditOrigin(r *http.Request) (string, *netip.Addr) {
	var requestID string
	if event := wideevent.FromContext(r.Context()); event != nil {
		requestID = event.RequestID
	}
	// Production ingress trusts Cloudflare to set this header.
	address, err := resolveClientIP(r.Header.Get("CF-Connecting-IP"), r.RemoteAddr)
	if err != nil {
		return requestID, nil
	}
	clientIP, err := netip.ParseAddr(address)
	if err != nil {
		return requestID, nil
	}
	return requestID, &clientIP
}
