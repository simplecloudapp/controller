package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"controller-v2/internal/audit"
	"controller-v2/internal/wideevent"

	"go.uber.org/zap"
)

// workflowAuditFields is what a manual workflow run records.
var workflowAuditFields = audit.FieldSpec{
	"workflow_id": audit.Record,
}

// writeAuditDraft describes a create (before is nil), update, or delete
// (after is nil) of a stored row; at least one must be set. The resource is
// the row after the write, or before it on delete.
//
// Values that cannot be decoded never block the write. Unreadable before
// values are left out, so the changes show the new values from null.
// Unreadable after values leave the event without changes. unreadable says
// what was left out, and the draft is usable either way.
func writeAuditDraft[Row any](
	action audit.Action,
	fields audit.FieldSpec,
	before, after *Row,
	resource func(Row) audit.Resource,
	values func(Row) (audit.Fields, error),
) (draft audit.Draft, unreadable error) {
	draft = audit.Draft{Action: action, Fields: fields}
	if after != nil {
		draft.Resource = resource(*after)
	} else if before != nil {
		draft.Resource = resource(*before)
	}

	var beforeErr, afterErr error
	if before != nil {
		draft.Before, beforeErr = values(*before)
		beforeErr = unreadableAuditValues("before", beforeErr)
	}
	if after != nil {
		draft.After, afterErr = values(*after)
		afterErr = unreadableAuditValues("after", afterErr)
	}
	if afterErr != nil {
		draft.Before, draft.After = nil, nil
	}
	return draft, errors.Join(beforeErr, afterErr)
}

// errAuditObjectUnreadable reports a stored JSON object that does not decode.
// It never carries the decode error, which can quote the stored JSON.
var errAuditObjectUnreadable = errors.New("stored JSON object is unreadable")

// decodeAuditObject decodes a stored free-form JSON object, such as a
// blueprint's runtime_config.with, for comparing it before and after a write. Numbers keep their
// stored digits: decoded as float64, two integers beyond 2^53 can compare
// equal and hide a change. A missing, null, or empty object decodes to an
// empty one, so they do not record a change.
func decodeAuditObject(stored []byte) (map[string]any, error) {
	object := map[string]any{}
	if len(stored) == 0 {
		return object, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(stored))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil {
		return nil, errAuditObjectUnreadable
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errAuditObjectUnreadable
	}
	if object == nil {
		object = map[string]any{}
	}
	return object, nil
}

func unreadableAuditValues(side string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("audit %s values are unreadable: %w", side, err)
}

// nonNilSlice returns an empty slice for nil, so that a missing list and an
// empty one do not record a change.
func nonNilSlice[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// noteUnreadableAuditValues adds to the request's wide event why an audit
// event was recorded without some values. The error never holds the values.
func noteUnreadableAuditValues(ctx context.Context, unreadable error) {
	if unreadable == nil {
		return
	}
	if event := wideevent.FromContext(ctx); event != nil {
		event.Add(zap.String("audit_values_unreadable", unreadable.Error()))
	}
}
