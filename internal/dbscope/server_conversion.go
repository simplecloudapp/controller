package dbscope

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// GetServerGroupForConversion locks the source until its conversion commits.
func (s NetworkQueries) GetServerGroupForConversion(ctx context.Context, id pgtype.UUID) (db.ServerGroup, error) {
	return db.New(s.executor).GetServerGroupForConversion(ctx, db.GetServerGroupForConversionParams{ID: id, McNetworkID: s.networkID})
}

// GetGroupConversionBlockers includes every server state and pending group operation.
func (s NetworkQueries) GetGroupConversionBlockers(ctx context.Context, id pgtype.UUID) (db.GetGroupConversionBlockersRow, error) {
	return db.New(s.executor).GetGroupConversionBlockers(ctx, db.GetGroupConversionBlockersParams{GroupID: id, NetworkID: s.networkID})
}

// HasPersistentConversionServers includes servers still awaiting cleanup.
func (s NetworkQueries) HasPersistentConversionServers(ctx context.Context, id pgtype.UUID) (bool, error) {
	return db.New(s.executor).HasPersistentConversionServers(ctx, db.HasPersistentConversionServersParams{PersistentServerID: id, McNetworkID: s.networkID})
}

// MoveGroupToPersistentAssignments transfers assignments inside the caller's transaction.
func (s NetworkQueries) MoveGroupToPersistentAssignments(ctx context.Context, sourceID, targetID pgtype.UUID) error {
	q := db.New(s.executor)
	if err := q.MoveGroupToPersistentPlugins(ctx, db.MoveGroupToPersistentPluginsParams{SourceID: sourceID, TargetID: targetID, NetworkID: s.networkID}); err != nil {
		return err
	}
	return q.MoveGroupToPersistentCollections(ctx, db.MoveGroupToPersistentCollectionsParams{SourceID: sourceID, TargetID: targetID, NetworkID: s.networkID})
}

// MovePersistentToGroupAssignments transfers assignments inside the caller's transaction.
func (s NetworkQueries) MovePersistentToGroupAssignments(ctx context.Context, sourceID, targetID pgtype.UUID) error {
	q := db.New(s.executor)
	if err := q.MovePersistentToGroupPlugins(ctx, db.MovePersistentToGroupPluginsParams{SourceID: sourceID, TargetID: targetID, NetworkID: s.networkID}); err != nil {
		return err
	}
	return q.MovePersistentToGroupCollections(ctx, db.MovePersistentToGroupCollectionsParams{SourceID: sourceID, TargetID: targetID, NetworkID: s.networkID})
}
