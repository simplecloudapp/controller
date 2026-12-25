package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// scriptedHandlerDB fakes the queries a handler runs from per-query scripts.
// It is its own transaction, so log shows every statement by its sqlc query
// name in order, together with Begin, Commit, and Rollback.
type scriptedHandlerDB struct {
	pgx.Tx
	t *testing.T

	// rows answers QueryRow by query name: a row value, or a func(args)
	// returning one. Names without an entry fail the test.
	rows map[string]any
	// lists answers Query by query name: the rows to return as []any, or a
	// func(args) returning them.
	lists map[string]any
	// errs makes the named query or exec fail.
	errs map[string]error

	log    []string
	audits []db.InsertAuditEventParams
}

func newScriptedHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	return &scriptedHandlerDB{t: t, rows: map[string]any{}, lists: map[string]any{}, errs: map[string]error{}}
}

// request returns a scoped request on d for a JWT user with full permissions.
func (d *scriptedHandlerDB) request() *HTTPNetworkScopedRequest {
	d.t.Helper()
	scope, err := networkscope.NewFactory(d, nil).ForNetwork(auditTestNetworkID)
	if err != nil {
		d.t.Fatalf("create network scope: %v", err)
	}
	claims := claimsWithPermissions(auditTestNetworkID, []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}})
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	return &HTTPNetworkScopedRequest{
		networkID:   auditTestNetworkID,
		scope:       scope,
		queries:     scope.Queries(),
		txBeginner:  d,
		publisher:   events.NewEventPublisher(nil, nil, nil),
		authResult:  AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: claims},
		clock:       clock.NewFixed(auditTestTime),
		idGenerator: &auditIDGenerator{id: auditTestEventID},
		requestID:   "request-1",
	}
}

func (d *scriptedHandlerDB) Begin(context.Context) (pgx.Tx, error) {
	d.log = append(d.log, "Begin")
	return d, nil
}

func (d *scriptedHandlerDB) Commit(context.Context) error {
	d.log = append(d.log, "Commit")
	return nil
}

func (d *scriptedHandlerDB) Rollback(context.Context) error {
	d.log = append(d.log, "Rollback")
	return nil
}

func (d *scriptedHandlerDB) logQuery(query string) string {
	match := sqlcQueryName.FindStringSubmatch(query)
	if match == nil {
		d.t.Errorf("query without a sqlc name: %s", query)
		return ""
	}
	d.log = append(d.log, match[1])
	return match[1]
}

func (d *scriptedHandlerDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	name := d.logQuery(query)
	switch name {
	case "InsertAuditEvent":
		var params db.InsertAuditEventParams
		setFieldsFromArgs(d.t, &params, args)
		d.audits = append(d.audits, params)
	case "InsertAuditEvents":
		var batch db.InsertAuditEventsParams
		setFieldsFromArgs(d.t, &batch, args)
		d.audits = append(d.audits, unbatchAuditEvents(batch)...)
	}
	if err := d.errs[name]; err != nil {
		return pgconn.CommandTag{}, err
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (d *scriptedHandlerDB) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	name := d.logQuery(query)
	if err := d.errs[name]; err != nil {
		return nil, err
	}
	answer, ok := d.lists[name]
	if !ok {
		d.t.Errorf("unexpected query %s", name)
		return nil, fmt.Errorf("unexpected query %s", name)
	}
	if answerFunc, ok := answer.(func([]any) []any); ok {
		return &reflectRows{values: answerFunc(args)}, nil
	}
	return &reflectRows{values: answer.([]any)}, nil
}

func (d *scriptedHandlerDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: errors.New("the tests use a JWT user")}
	}
	name := d.logQuery(query)
	if err := d.errs[name]; err != nil {
		return reflectRow{err: err}
	}
	value, ok := d.rows[name]
	if !ok {
		d.t.Errorf("unexpected query row %s", name)
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
	if answer, ok := value.(func([]any) any); ok {
		value = answer(args)
	}
	if err, ok := value.(error); ok {
		return reflectRow{err: err}
	}
	return reflectRow{value: value}
}

// scriptedHandlerCall is one HTTP call to a scoped handler.
type scriptedHandlerCall struct {
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	method  string
	path    string
	query   string
	body    string
}

func (c scriptedHandlerCall) serve(t *testing.T, s *HTTPNetworkScopedRequest) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	target := c.path + "?" + c.query
	c.handler(s, recorder, httptest.NewRequestWithContext(t.Context(), c.method, target, strings.NewReader(c.body)))
	return recorder
}

// uniqueViolation is the error Postgres returns for a duplicate key.
func uniqueViolation() error {
	return &pgconn.PgError{Code: uniqueViolationCode}
}

// unbatchAuditEvents returns the events of a batched insert as single
// inserts would store them.
func unbatchAuditEvents(batch db.InsertAuditEventsParams) []db.InsertAuditEventParams {
	events := make([]db.InsertAuditEventParams, len(batch.Ids))
	for i := range batch.Ids {
		events[i] = db.InsertAuditEventParams{
			ID: batch.Ids[i], NetworkID: batch.NetworkID, OccurredAt: batch.OccurredAt,
			ActorType: batch.ActorType, ActorID: batch.ActorID, ActorName: batch.ActorName,
			Action: batch.Actions[i], ResourceType: batch.ResourceTypes[i], ResourceID: batch.ResourceIds[i],
			ResourceName: pgtype.Text{String: batch.ResourceNames[i], Valid: batch.ResourceNames[i] != ""},
			RequestID:    batch.RequestID, ClientIp: batch.ClientIp,
		}
		if batch.Changes[i] != "" {
			events[i].Changes = []byte(batch.Changes[i])
		}
	}
	return events
}

// failAuditInserts makes every audit insert fail, single or batched.
func (d *scriptedHandlerDB) failAuditInserts() {
	d.errs["InsertAuditEvent"] = errAuditInsert
	d.errs["InsertAuditEvents"] = errAuditInsert
}
