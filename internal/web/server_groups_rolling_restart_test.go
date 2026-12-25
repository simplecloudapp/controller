package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rollingRestartGroupDB struct {
	db.DBTX
	t                  *testing.T
	groupID, networkID pgtype.UUID
	err                error
	calls              int
	scalingConfig      []byte
	restart            *db.RollingRestart
	restartErr         error
	restartAccesses    int
	auditActions       []string
}

func (d *rollingRestartGroupDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "FROM rolling_restarts") {
		d.restartAccesses++
		require.Contains(d.t, query, "WHERE mc_network_id = $1 AND server_group_id = $2")
		require.Equal(d.t, []any{d.networkID, d.groupID}, args)
		return rollingRestartRow{state: d.restart, err: d.restartErr}
	}
	d.calls++
	require.Contains(d.t, query, "AND mc_network_id = $2")
	require.Equal(d.t, []any{d.groupID, d.networkID}, args)
	return rollingRestartGroupRow{err: d.err, id: d.groupID, scalingConfig: d.scalingConfig}
}

type rollingRestartGroupRow struct {
	err           error
	id            pgtype.UUID
	scalingConfig []byte
}

func (r rollingRestartGroupRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*pgtype.UUID) = r.id
	*dest[2].(*string) = "lobby"
	scalingConfig := r.scalingConfig
	if scalingConfig == nil {
		scalingConfig = []byte(`{"scaling_mode":"SLOTS"}`)
	}
	*dest[11].(*[]byte) = scalingConfig
	return nil
}

func (d *rollingRestartGroupDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(query, "INSERT INTO audit_events") {
		d.auditActions = append(d.auditActions, args[6].(string))
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	d.restartAccesses++
	require.Equal(d.t, []any{d.networkID, d.groupID}, args)
	if d.restartErr != nil {
		return pgconn.CommandTag{}, d.restartErr
	}
	switch {
	case strings.Contains(query, "INSERT INTO rolling_restarts"):
		d.restart = &db.RollingRestart{
			McNetworkID:   d.networkID,
			ServerGroupID: d.groupID,
			ID:            pgtype.UUID{Bytes: [16]byte{3}, Valid: true},
			StartedAt:     pgtype.Timestamptz{Time: time.Date(2026, 9, 4, 1, 0, 0, 0, time.UTC), Valid: true},
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	case strings.Contains(query, "DELETE FROM rolling_restarts"):
		require.Contains(d.t, query, "WHERE mc_network_id = $1 AND server_group_id = $2")
		d.restart = nil
		return pgconn.NewCommandTag("DELETE 1"), nil
	default:
		d.t.Fatalf("unexpected query: %s", query)
		return pgconn.CommandTag{}, nil
	}
}

type rollingRestartRow struct {
	state *db.RollingRestart
	err   error
}

func (r rollingRestartRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.state == nil {
		return pgx.ErrNoRows
	}
	*dest[0].(*pgtype.UUID) = r.state.McNetworkID
	*dest[1].(*pgtype.UUID) = r.state.ServerGroupID
	*dest[2].(*pgtype.UUID) = r.state.ID
	*dest[3].(*pgtype.Timestamptz) = r.state.StartedAt
	return nil
}

func newRollingRestartTestRequest(t *testing.T, database *rollingRestartGroupDB) *HTTPNetworkScopedRequest {
	t.Helper()
	scope, err := networkscope.NewFactory(database, nil).ForNetworkUUID(database.networkID)
	require.NoError(t, err)
	return &HTTPNetworkScopedRequest{
		networkID:  scope.NetworkID(),
		queries:    scope.Queries(),
		txBeginner: newPassthroughTxBeginner(database),
		authResult: AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{
			ID: "user-1",
			Organizations: []auth.Organization{{
				NetworkID:   scope.NetworkID(),
				Permissions: []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}},
			}},
		}},
	}
}

func TestRollingRestartHandlersOwnedGroupLifecycle(t *testing.T) {
	groupID := pgtype.UUID{Bytes: [16]byte{0xab}, Valid: true}
	networkID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	database := &rollingRestartGroupDB{t: t, groupID: groupID, networkID: networkID}
	s := newRollingRestartTestRequest(t, database)
	// Different textual representations of a UUID must use the same group ID.
	start := httptest.NewRecorder()
	s.handleStartRollingRestart(start, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/server-groups/rolling-restart",
		strings.NewReader(`{"server_group_id":"`+strings.ToUpper(groupID.String())+`"}`)))
	require.Equal(t, http.StatusAccepted, start.Code, start.Body.String())
	state, err := s.queries.GetRollingRestart(t.Context(), groupID)
	require.NoError(t, err)

	status := httptest.NewRecorder()
	s.handleGetRollingRestartStatus(status, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/server-groups/rolling-restart?group_id="+groupID.String(), nil))
	require.Equal(t, http.StatusOK, status.Code)
	var response models.RollingRestartStatusResponse
	require.NoError(t, json.Unmarshal(status.Body.Bytes(), &response))
	assert.True(t, response.Active)
	assert.Equal(t, formatTimestamp(state.StartedAt.Time), response.Timestamp)

	cancel := httptest.NewRecorder()
	s.handleCancelRollingRestart(cancel, httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v0/server-groups/rolling-restart?group_id="+strings.ToUpper(groupID.String()), nil))
	require.Equal(t, http.StatusOK, cancel.Code)
	_, err = s.queries.GetRollingRestart(t.Context(), groupID)
	require.ErrorIs(t, err, pgx.ErrNoRows)

	status = httptest.NewRecorder()
	s.handleGetRollingRestartStatus(status, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/server-groups/rolling-restart?group_id="+groupID.String(), nil))
	require.Equal(t, http.StatusOK, status.Code)
	require.NoError(t, json.Unmarshal(status.Body.Bytes(), &response))
	assert.False(t, response.Active)
	assert.Equal(t, 4, database.calls)
	assert.Equal(t, []string{"server_groups.start_rolling_restart", "server_groups.cancel_rolling_restart"}, database.auditActions)
}

func TestRollingRestartHandlersRequireNetworkOwnedGroup(t *testing.T) {
	groupID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	networkID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		for _, tc := range []struct {
			name                    string
			groupParam              string
			lookupErr               error
			wantStatus, wantQueries int
		}{
			{"foreign or missing group", groupID.String(), pgx.ErrNoRows, http.StatusNotFound, 1},
			{"database failure", groupID.String(), errors.New("database unavailable"), http.StatusInternalServerError, 1},
			{"invalid group", "not-a-uuid", nil, http.StatusBadRequest, 0},
			{"missing group", "", nil, http.StatusBadRequest, 0},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				database := &rollingRestartGroupDB{t: t, groupID: groupID, networkID: networkID, err: tc.lookupErr}
				s := newRollingRestartTestRequest(t, database)
				recorder := httptest.NewRecorder()
				request := httptest.NewRequestWithContext(t.Context(), method, "/v0/server-groups/rolling-restart?group_id="+tc.groupParam, nil)
				if method == http.MethodGet {
					s.handleGetRollingRestartStatus(recorder, request)
				} else {
					s.handleCancelRollingRestart(recorder, request)
				}
				assert.Equal(t, tc.wantStatus, recorder.Code)
				assert.Equal(t, tc.wantQueries, database.calls)
				assert.Zero(t, database.restartAccesses, "group ownership must be checked before accessing restart state")
				assert.Empty(t, database.auditActions)
			})
		}
	}
}

func TestRollingRestartHandlersReportStorageFailures(t *testing.T) {
	groupID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	networkID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			database := &rollingRestartGroupDB{t: t, groupID: groupID, networkID: networkID}
			database.restartErr = errors.New("database unavailable")
			s := newRollingRestartTestRequest(t, database)
			response := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), method, "/v0/server-groups/rolling-restart?group_id="+groupID.String(), strings.NewReader(`{"server_group_id":"`+groupID.String()+`"}`))
			switch method {
			case http.MethodGet:
				s.handleGetRollingRestartStatus(response, request)
			case http.MethodDelete:
				s.handleCancelRollingRestart(response, request)
			case http.MethodPost:
				s.handleStartRollingRestart(response, request)
			}
			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			require.Empty(t, database.auditActions)
		})
	}
}

func TestStartRollingRestartRejectsUnsupportedScaling(t *testing.T) {
	groupID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	networkID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	for _, tc := range []struct {
		name, scaling string
		status        int
	}{
		{"server count", `{"scaling_mode":"SERVERS"}`, http.StatusBadRequest},
		{"missing mode", `{}`, http.StatusBadRequest},
		{"unknown mode", `{"scaling_mode":"UNKNOWN"}`, http.StatusBadRequest},
		{"corrupt stored config", `{`, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := &rollingRestartGroupDB{t: t, groupID: groupID, networkID: networkID, scalingConfig: []byte(tc.scaling)}
			request := newRollingRestartTestRequest(t, database)
			response := httptest.NewRecorder()
			request.handleStartRollingRestart(response, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/server-groups/rolling-restart", strings.NewReader(`{"server_group_id":"`+groupID.String()+`"}`)))
			require.Equal(t, tc.status, response.Code, response.Body.String())
			require.Zero(t, database.restartAccesses, "unsupported requests must not create durable restart intent")
			require.Empty(t, database.auditActions)
		})
	}
}
