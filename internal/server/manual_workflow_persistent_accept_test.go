package server

import (
	"errors"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecuteForPersistentServerAcceptsBeforeDispatch(t *testing.T) {
	t.Parallel()

	acceptFailure := errors.New("audit insert failed")
	tests := []struct {
		name           string
		serverState    string
		workflows      []byte
		acceptErr      error
		wantErr        error
		wantCalls      []string
		wantDispatched int
	}{
		{
			name:           "eligible instance",
			serverState:    util.ServerStateAvailable,
			wantCalls:      []string{"persistent", "persistent_servers", "persistent_plugins", "persistent_plugins", "accept", "dispatch"},
			wantDispatched: 1,
		},
		{
			name:        "no eligible instance",
			serverState: util.ServerStateStopped,
			wantCalls:   []string{"persistent", "persistent_servers", "accept"},
		},
		{
			name:        "unconfigured workflow is not accepted",
			serverState: util.ServerStateAvailable,
			workflows:   []byte(`{"manual":[]}`),
			wantErr:     ErrWorkflowNotConfigured,
			wantCalls:   []string{"persistent"},
		},
		{
			name:        "accept failure prevents dispatch",
			serverState: util.ServerStateAvailable,
			acceptErr:   acceptFailure,
			wantErr:     acceptFailure,
			wantCalls:   []string{"persistent", "persistent_servers", "persistent_plugins", "persistent_plugins", "accept"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			executor, dispatcher, service, scope := newManualWorkflowResolutionFixture(t, manualWorkflowResolutionTest{
				target:    manualWorkflowTestTargetPersistent,
				workflows: tt.workflows,
			})
			executor.server.State = tt.serverState
			executor.servers = []db.Server{executor.server}
			var accepted []db.PersistentServer

			_, err := service.ExecuteForPersistentServer(t.Context(), scope, executor.persistentServer.ID.String(), "backup",
				func(persistentServer db.PersistentServer) error {
					executor.calls = append(executor.calls, "accept")
					accepted = append(accepted, persistentServer)
					return tt.acceptErr
				})

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, executor.calls)
			assert.Len(t, dispatcher.requests, tt.wantDispatched)
			for _, persistentServer := range accepted {
				assert.Equal(t, executor.persistentServer.ID, persistentServer.ID)
				assert.Equal(t, "persistent", persistentServer.Name)
			}
		})
	}
}

// newManualWorkflowPersistentInstanceRows returns servers as rows of
// ListServersWithFilters. Only the server's own columns are set.
func newManualWorkflowPersistentInstanceRows(servers []db.Server) *manualWorkflowTestRows {
	scans := make([]func(...interface{}), 0, len(servers))
	for _, serverRecord := range servers {
		serverCopy := serverRecord
		scans = append(scans, func(destinations ...interface{}) {
			// The row starts with the servers table's columns, without
			// last_activity, followed by joined group and blueprint columns.
			scanStopPreflightServer(append(destinations[:15:15], new(pgtype.Timestamptz)), serverCopy)
		})
	}
	return newManualWorkflowTestRows(scans...)
}
