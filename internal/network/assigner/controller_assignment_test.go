package assigner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var controllerAssignmentLogs bytes.Buffer

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("debug", &controllerAssignmentLogs)
	os.Exit(m.Run())
}

type fakeControllerAssignmentQueries struct {
	networks          []db.McNetwork
	controllers       []db.Controller
	assignmentResults []int64
	controllerCalls   int
	assignmentCalls   []db.AssignControllerToNetworkParams
}

func (f *fakeControllerAssignmentQueries) GetUnassignedNetworksWithActiveHosts(
	context.Context,
) ([]db.McNetwork, error) {
	return f.networks, nil
}

func (f *fakeControllerAssignmentQueries) GetControllerWithLeastNetworks(
	context.Context,
) (db.Controller, error) {
	controller := f.controllers[f.controllerCalls]
	f.controllerCalls++
	return controller, nil
}

func (f *fakeControllerAssignmentQueries) AssignControllerToNetwork(
	_ context.Context,
	params db.AssignControllerToNetworkParams,
) (int64, error) {
	callIndex := len(f.assignmentCalls)
	f.assignmentCalls = append(f.assignmentCalls, params)
	return f.assignmentResults[callIndex], nil
}

func TestAssignNetworksTreatsConflictAsBenignAndRecordsWideEvent(t *testing.T) {
	queries := &fakeControllerAssignmentQueries{
		networks:          []db.McNetwork{assignmentNetwork(1, "network-1")},
		controllers:       []db.Controller{{ID: "controller-1"}},
		assignmentResults: []int64{0},
	}
	assigner := NewControllerAssigner(nil, queries, "current-controller")
	controllerAssignmentLogs.Reset()

	err := assigner.AssignNetworks(t.Context())

	require.NoError(t, err)
	require.Len(t, queries.assignmentCalls, 1)
	event := decodeAssignmentEvent(t)
	require.Equal(t, "network_assignment", event.Message)
	require.Equal(t, "success", event.Outcome)
	require.Equal(t, "conflict", event.AssignmentResult)
	require.Equal(t, int64(0), event.RowsAffected)
	require.Equal(t, "controller-1", event.AttemptedControllerID)
	require.Nil(t, event.AssignedControllerID)
}

func TestAssignNetworksRecordsAssignedControllerAfterSuccess(t *testing.T) {
	queries := &fakeControllerAssignmentQueries{
		networks:          []db.McNetwork{assignmentNetwork(1, "network-1")},
		controllers:       []db.Controller{{ID: "controller-1"}},
		assignmentResults: []int64{1},
	}
	assigner := NewControllerAssigner(nil, queries, "current-controller")
	controllerAssignmentLogs.Reset()

	err := assigner.AssignNetworks(t.Context())

	require.NoError(t, err)
	event := decodeAssignmentEvent(t)
	require.Equal(t, "assigned", event.AssignmentResult)
	require.Equal(t, int64(1), event.RowsAffected)
	require.Equal(t, "controller-1", event.AttemptedControllerID)
	require.NotNil(t, event.AssignedControllerID)
	require.Equal(t, "controller-1", *event.AssignedControllerID)
}

func TestAssignNetworksContinuesAfterConflict(t *testing.T) {
	queries := &fakeControllerAssignmentQueries{
		networks: []db.McNetwork{
			assignmentNetwork(1, "network-1"),
			assignmentNetwork(2, "network-2"),
		},
		controllers: []db.Controller{
			{ID: "controller-1"},
			{ID: "controller-2"},
		},
		assignmentResults: []int64{0, 1},
	}
	assigner := NewControllerAssigner(nil, queries, "current-controller")
	controllerAssignmentLogs.Reset()

	err := assigner.AssignNetworks(t.Context())

	require.NoError(t, err)
	require.Equal(t, []db.AssignControllerToNetworkParams{
		{
			ID:                   queries.networks[0].ID,
			AssignedControllerID: pgtype.Text{String: "controller-1", Valid: true},
		},
		{
			ID:                   queries.networks[1].ID,
			AssignedControllerID: pgtype.Text{String: "controller-2", Valid: true},
		},
	}, queries.assignmentCalls)
}

func assignmentNetwork(id byte, name string) db.McNetwork {
	var uuidBytes [16]byte
	uuidBytes[15] = id
	return db.McNetwork{
		ID:   pgtype.UUID{Bytes: uuidBytes, Valid: true},
		Name: name,
	}
}

type assignmentEvent struct {
	Message               string  `json:"msg"`
	Outcome               string  `json:"outcome"`
	AssignmentResult      string  `json:"assignment_result"`
	RowsAffected          int64   `json:"rows_affected"`
	AttemptedControllerID string  `json:"attempted_controller_id"`
	AssignedControllerID  *string `json:"assigned_controller_id"`
}

func decodeAssignmentEvent(t *testing.T) assignmentEvent {
	t.Helper()
	var event assignmentEvent
	require.NoError(t, json.Unmarshal(controllerAssignmentLogs.Bytes(), &event))
	return event
}
