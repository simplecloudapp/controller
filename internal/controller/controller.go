// Package controller manages controller lifecycle state.
package controller

import "context"

type inactiveControllerCleaner interface {
	CleanupInactiveControllers(context.Context) error
}

// Manager performs lifecycle maintenance for controller instances.
type Manager struct {
	currentControllerID string
	queries             inactiveControllerCleaner
}

// NewManager creates a manager for controller lifecycle cleanup.
func NewManager(queries inactiveControllerCleaner, currentControllerID string) *Manager {
	return &Manager{
		currentControllerID: currentControllerID,
		queries:             queries,
	}
}

// CleanupInactiveControllers removes controller instances whose heartbeats have expired.
func (c *Manager) CleanupInactiveControllers(ctx context.Context) error {
	err := c.queries.CleanupInactiveControllers(ctx)
	return err
}
