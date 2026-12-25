// Package player provides network-scoped player lifecycle services.
package player

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type profileHistoryQueries interface {
	CountNetworkPlayerProfiles(ctx context.Context, arg db.CountNetworkPlayerProfilesParams) (int64, error)
	ListNetworkPlayerProfiles(ctx context.Context, arg db.ListNetworkPlayerProfilesParams) ([]db.PlayerProfile, error)
	GetLatestNetworkPlayerProfile(ctx context.Context, arg db.GetLatestNetworkPlayerProfileParams) (db.PlayerProfile, error)
}

type playerRegistrationQueries interface {
	UpsertGlobalPlayer(ctx context.Context, id pgtype.UUID) (db.GlobalPlayer, error)
	GetLatestPlayerProfileForLogin(ctx context.Context, arg db.GetLatestPlayerProfileForLoginParams) (db.PlayerProfile, error)
	UpsertNetworkPlayer(ctx context.Context, arg db.UpsertNetworkPlayerParams) (db.UpsertNetworkPlayerRow, error)
	CreatePlayerProfile(ctx context.Context, arg db.CreatePlayerProfileParams) (db.PlayerProfile, error)
}

type playerLookupQueries interface {
	GetPlayerWithProfile(ctx context.Context, arg db.GetPlayerWithProfileParams) (db.GetPlayerWithProfileRow, error)
	GetPlayerByNameOnNetwork(ctx context.Context, arg db.GetPlayerByNameOnNetworkParams) (db.GetPlayerByNameOnNetworkRow, error)
	ListNetworkPlayersByIDs(ctx context.Context, arg db.ListNetworkPlayersByIDsParams) ([]db.ListNetworkPlayersByIDsRow, error)
}

type playerCountQueries interface {
	CountNetworkPlayers(ctx context.Context, arg db.CountNetworkPlayersParams) (int64, error)
}

type playerListQueries interface {
	ListNetworkPlayers(ctx context.Context, arg db.ListNetworkPlayersParams) ([]db.ListNetworkPlayersRow, error)
}

type clientSettingsQueries interface {
	UpsertPlayerClientSettings(ctx context.Context, arg db.UpsertPlayerClientSettingsParams) (db.PlayerClientSetting, error)
	GetPlayerClientSettings(ctx context.Context, sessionID pgtype.UUID) (db.PlayerClientSetting, error)
}

type sessionHistoryQueries interface {
	CountPlayerSessions(ctx context.Context, arg db.CountPlayerSessionsParams) (int64, error)
	ListPlayerSessions(ctx context.Context, arg db.ListPlayerSessionsParams) ([]db.PlayerSession, error)
	CountPlayersByClientVersion(ctx context.Context, arg db.CountPlayersByClientVersionParams) ([]db.CountPlayersByClientVersionRow, error)
}

type activeSessionQueries interface {
	GetActiveSessionByID(ctx context.Context, id pgtype.UUID) (db.PlayerSession, error)
	GetActiveSessionForPlayer(ctx context.Context, arg db.GetActiveSessionForPlayerParams) (db.PlayerSession, error)
}

type sessionLifecycleQueries interface {
	CreatePlayerSessionWithID(ctx context.Context, arg db.CreatePlayerSessionWithIDParams) (db.PlayerSession, error)
	EndPlayerSessionByPlayer(ctx context.Context, arg db.EndPlayerSessionByPlayerParams) (db.PlayerSession, error)
}

type playerPropertyReader interface {
	GetNetworkPlayerProperties(ctx context.Context, arg db.GetNetworkPlayerPropertiesParams) ([]byte, error)
}

type playerPropertyWriter interface {
	UpdateNetworkPlayerProperties(ctx context.Context, arg db.UpdateNetworkPlayerPropertiesParams) (db.UpdateNetworkPlayerPropertiesRow, error)
	PatchNetworkPlayerProperties(ctx context.Context, arg db.PatchNetworkPlayerPropertiesParams) (db.PatchNetworkPlayerPropertiesRow, error)
	DeleteNetworkPlayerProperties(ctx context.Context, arg db.DeleteNetworkPlayerPropertiesParams) (db.DeleteNetworkPlayerPropertiesRow, error)
}

type playerStatsQueries interface {
	PatchNetworkPlayer(ctx context.Context, arg db.PatchNetworkPlayerParams) (db.NetworkPlayer, error)
	GetPlayerOnlineTime(ctx context.Context, arg db.GetPlayerOnlineTimeParams) (int64, error)
}

type transactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// DatabaseDependencies groups the narrow database responsibilities used
// by Service.
type DatabaseDependencies struct {
	ProfileHistory   profileHistoryQueries
	Registration     playerRegistrationQueries
	Lookup           playerLookupQueries
	Counts           playerCountQueries
	Lists            playerListQueries
	ClientSettings   clientSettingsQueries
	SessionHistory   sessionHistoryQueries
	ActiveSessions   activeSessionQueries
	SessionLifecycle sessionLifecycleQueries
	PropertyReader   playerPropertyReader
	PropertyWriter   playerPropertyWriter
	Stats            playerStatsQueries
	Transactions     transactionBeginner
}
