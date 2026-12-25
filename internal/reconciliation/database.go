// Package reconciliation computes and applies desired network state.
package reconciliation

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

type controllerNetworkSource interface {
	GetNetworksForController(ctx context.Context, assignedControllerID pgtype.Text) ([]db.McNetwork, error)
}

// networkDataSource loads the shared snapshot used by a reconciliation tick.
type networkDataSource interface {
	GetServerGroupsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.ServerGroup, error)
	GetServersForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.Server, error)
	GetServerHostsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.Serverhost, error)
	GetBlueprintsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.Blueprint, error)
	GetPersistentServersForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.PersistentServer, error)
	GetManualServerStartsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.ManualServerStart, error)
	GetRollingRestartsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.RollingRestart, error)
	GetPluginsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.Plugin, error)
	GetPluginAssignmentsForNetworks(ctx context.Context, networkIDs []pgtype.UUID) ([]db.PluginAssignment, error)
}

type serverRegistrationSource interface {
	CreateServer(ctx context.Context, arg db.CreateServerParams) (db.Server, error)
}

type failedManualStartCleaner interface {
	CleanupFailedManualServerStarts(ctx context.Context, createdAt pgtype.Timestamptz) error
}

type manualStartResolver interface {
	FailManualServerStartsByIDs(ctx context.Context, arg db.FailManualServerStartsByIDsParams) error
	DeleteManualServerStartsByIDs(ctx context.Context, ids []pgtype.UUID) error
}

type rollingRestartCompleter interface {
	CompleteRollingRestart(ctx context.Context, arg db.CompleteRollingRestartParams) (int64, error)
}

// DatabaseDependencies groups the narrow database responsibilities used by Executor.
type DatabaseDependencies struct {
	NetworkData              networkDataSource
	ControllerNetworks       controllerNetworkSource
	ServerRegistration       serverRegistrationSource
	RollingRestartCompleter  rollingRestartCompleter
	FailedManualStartCleaner failedManualStartCleaner
	ManualStartResolver      manualStartResolver
}
