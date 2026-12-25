package web

import (
	"errors"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"

	"github.com/stretchr/testify/require"
)

// A lookup an audit event needs for its resource name fails the same way as
// recording the event: opaquely, so a handler cannot take the lookup's
// database error for one of its own write.
func TestAuditNameLookupFailureIsAnOpaqueRecordFailure(t *testing.T) {
	server := auditTestServer(t)
	// Any plugin ID will do: every lookup fails.
	assignment := db.PluginAssignment{PluginID: mustScanUUID(t, "00000000-0000-0000-0000-0000000000f1")}

	for _, test := range []struct {
		name   string
		record func(*HTTPNetworkScopedRequest, dbscope.NetworkQueries) error
	}{
		{
			name: "server write",
			record: func(s *HTTPNetworkScopedRequest, queries dbscope.NetworkQueries) error {
				return s.recordServerWriteAuditEvent(t.Context(), queries, audit.ActionServersDelete, &server, nil)
			},
		},
		{
			name: "server action",
			record: func(s *HTTPNetworkScopedRequest, queries dbscope.NetworkQueries) error {
				return s.recordServerCommandAuditEvent(t.Context(), queries, server)
			},
		},
		{
			name: "deleted plugin assignments",
			record: func(s *HTTPNetworkScopedRequest, queries dbscope.NetworkQueries) error {
				return s.recordDeletedPluginAssignmentsAuditEvents(t.Context(), queries, []db.PluginAssignment{assignment})
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The fake fails every lookup other than the API key's name.
			dbtx := &auditRecorderDBTX{}
			scoped, queries := newAuditRecorderRequest(t, dbtx, AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1"}})

			err := test.record(scoped, queries)

			require.ErrorIs(t, err, errAuditRecordFailed)
			require.NoError(t, errors.Unwrap(err), "the cause shows only in the message")
			require.Contains(t, err.Error(), "unexpected query row")
			var opErr *operationError
			require.NotErrorAs(t, err, &opErr)
			require.Nil(t, dbtx.insertArgs, "no event is written")
		})
	}
}
