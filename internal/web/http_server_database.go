package web

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

type networkReader interface {
	ListAllMCNetworks(ctx context.Context) ([]db.McNetwork, error)
}

type networkPasswordReader interface {
	GetAllNetworkPasswords(ctx context.Context, mcNetworkID pgtype.UUID) ([]db.McNetworkPassword, error)
	GetNetworkPasswordById(ctx context.Context, id pgtype.UUID) (db.McNetworkPassword, error)
}

// HTTPServerDatabaseDependencies groups the narrow database responsibilities
// used directly by HTTPServer.
type HTTPServerDatabaseDependencies struct {
	NetworkReader  networkReader
	PasswordReader networkPasswordReader
}
