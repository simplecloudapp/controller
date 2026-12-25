package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type conversionFailureTx struct {
	networkRegistrationTx
	rowErr error
}

func (tx *conversionFailureTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return conversionFailureRow{err: tx.rowErr}
}

func (tx *conversionFailureTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, tx.rowErr
}

type conversionFailureRow struct{ err error }

func (row conversionFailureRow) Scan(...any) error { return row.err }

func TestConversionSourcePreconditions(t *testing.T) {
	for _, tt := range []struct {
		name                             string
		active, servers, queued, restart bool
		message                          string
	}{
		{name: "ready"},
		{name: "active", active: true, message: "Deactivate"},
		{name: "cleanup", servers: true, message: "cleanup"},
		{name: "queued", queued: true, message: "start queue"},
		{name: "restart", restart: true, message: "rolling restart"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConversionSource(tt.active, tt.servers, tt.queued, tt.restart)
			if tt.message == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.message)
			w := httptest.NewRecorder()
			(&HTTPNetworkScopedRequest{}).respondWithConversionError(w, err, serverGroupNameResource)
			assert.Equal(t, http.StatusConflict, w.Code)
		})
	}
}

func TestConversionDatabaseFailureRollsBackWithoutPublishing(t *testing.T) {
	for _, forward := range []bool{true, false} {
		for _, missing := range []bool{true, false} {
			name := "database unavailable"
			failure := errors.New("database unavailable")
			status := http.StatusInternalServerError
			if missing {
				name = "source missing"
				failure = pgx.ErrNoRows
				status = http.StatusNotFound
			}
			if forward {
				name = "group/" + name
			} else {
				name = "persistent/" + name
			}
			t.Run(name, func(t *testing.T) {
				tx := &conversionFailureTx{rowErr: failure}
				beginner := &networkRegistrationBeginner{tx: tx}
				scoped := &HTTPNetworkScopedRequest{authResult: AuthResult{IsFullAccess: true}, txBeginner: beginner}
				body := `{"serverhost_id":"71000000-0000-0000-0000-000000000091"}`
				path := "/?server_group_id=61000000-0000-0000-0000-000000000091"
				handler := (*HTTPNetworkScopedRequest).handleConvertGroupToPersistent
				if !forward {
					body = `{"deployment":{"hosts":[]},"scaling":` + conversionScalingJSON + `}`
					path = "/?persistent_server_id=61000000-0000-0000-0000-000000000091"
					handler = (*HTTPNetworkScopedRequest).handleConvertPersistentToGroup
				}
				w := httptest.NewRecorder()
				handler(scoped, w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body)))
				assert.Equal(t, status, w.Code, w.Body.String())
				assert.Equal(t, 1, beginner.calls)
				assert.Equal(t, 1, tx.rollbackCalls)
				assert.Zero(t, tx.commitCalls)
				// The publisher is deliberately absent: failure must not publish events.
			})
		}
	}
}

func TestConversionConcurrentNameConflictReturnsConflict(t *testing.T) {
	for _, resource := range []serverNameResource{serverGroupNameResource, persistentServerNameResource} {
		w := httptest.NewRecorder()
		(&HTTPNetworkScopedRequest{}).respondWithConversionError(w, &pgconn.PgError{Code: "23505", ConstraintName: resource.uniqueConstraint}, resource)
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), resource.conflictMessage)
	}
}
