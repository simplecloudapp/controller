// Package assigner coordinates controller assignments for active networks.
package assigner

import (
	"context"
	"fmt"

	"controller-v2/internal/db"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

type inactiveNetworkUnassigner interface {
	UnassignControllersFromInactiveNetworks(ctx context.Context) error
}

type networkControllerAssigner interface {
	GetUnassignedNetworksWithActiveHosts(ctx context.Context) ([]db.McNetwork, error)
	GetControllerWithLeastNetworks(ctx context.Context) (db.Controller, error)
	AssignControllerToNetwork(ctx context.Context, arg db.AssignControllerToNetworkParams) (int64, error)
}

// ControllerAssigner assigns active networks and clears inactive assignments.
type ControllerAssigner struct {
	inactiveNetworkUnassigner inactiveNetworkUnassigner
	networkControllerAssigner networkControllerAssigner
	currentControllerID       string
}

// NewControllerAssigner creates a controller assignment coordinator.
func NewControllerAssigner(
	inactiveNetworkUnassigner inactiveNetworkUnassigner,
	networkControllerAssigner networkControllerAssigner,
	currentControllerID string,
) *ControllerAssigner {
	return &ControllerAssigner{
		inactiveNetworkUnassigner: inactiveNetworkUnassigner,
		networkControllerAssigner: networkControllerAssigner,
		currentControllerID:       currentControllerID,
	}
}

// UnassignInactiveNetworks removes controller assignments from inactive networks.
func (c *ControllerAssigner) UnassignInactiveNetworks(ctx context.Context) error {
	err := c.inactiveNetworkUnassigner.UnassignControllersFromInactiveNetworks(ctx)
	if err != nil {
		return err
	}
	return nil
}

// AssignNetworks assigns each unassigned active network to the least-loaded controller.
func (c *ControllerAssigner) AssignNetworks(ctx context.Context) error {
	networks, err := c.networkControllerAssigner.GetUnassignedNetworksWithActiveHosts(ctx)
	if err != nil {
		return err
	}

	for _, network := range networks {
		err := c.assignSingleNetwork(ctx, network)
		if err != nil {
			return err
		}
	}

	return nil
}

func (c *ControllerAssigner) assignSingleNetwork(ctx context.Context, network db.McNetwork) error {
	event := wideevent.New("network_assignment")
	event.Operation = "assign_network"
	event.NetworkID = network.ID.String()
	event.Add(zap.String("network_name", network.Name))
	defer wideevent.Emit(event)

	controller, err := c.networkControllerAssigner.GetControllerWithLeastNetworks(ctx)
	if err != nil {
		event.SetError("get_controller_failed", err.Error())
		return err
	}
	event.Add(zap.String("attempted_controller_id", controller.ID))

	rowsAffected, err := c.networkControllerAssigner.AssignControllerToNetwork(ctx, db.AssignControllerToNetworkParams{
		ID:                   network.ID,
		AssignedControllerID: pgtype.Text{String: controller.ID, Valid: true},
	})

	if err != nil {
		event.SetError("assign_failed", err.Error())
		return err
	}

	event.Add(zap.Int64("rows_affected", rowsAffected))
	switch rowsAffected {
	case 0:
		event.Add(zap.String("assignment_result", "conflict"))
	case 1:
		event.Add(zap.String("assignment_result", "assigned"))
		event.Add(zap.String("assigned_controller_id", controller.ID))
	default:
		err = fmt.Errorf("assign controller to network affected %d rows", rowsAffected)
		event.SetError("unexpected_rows_affected", err.Error())
		return err
	}

	event.SetSuccess()
	return nil
}
