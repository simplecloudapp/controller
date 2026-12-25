//go:build integration

package dbscope

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestRollingRestartQueriesKeepLifecycleWithinNetwork(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		_, err := f.owner.GetRollingRestart(ctx, f.ownerGroup)
		require.ErrorIs(t, err, pgx.ErrNoRows)

		require.NoError(t, f.owner.StartRollingRestart(ctx, f.ownerGroup))
		original, err := f.owner.GetRollingRestart(ctx, f.ownerGroup)
		require.NoError(t, err)
		require.Equal(t, f.ownerNetwork, original.McNetworkID)
		require.Equal(t, f.ownerGroup, original.ServerGroupID)
		require.True(t, original.ID.Valid)
		require.True(t, original.StartedAt.Valid)
		require.NoError(t, f.other.StartRollingRestart(ctx, f.otherGroup))
		other, err := f.other.GetRollingRestart(ctx, f.otherGroup)
		require.NoError(t, err)

		_, err = f.owner.GetRollingRestart(ctx, f.otherGroup)
		require.ErrorIs(t, err, pgx.ErrNoRows, "another network's restart must be invisible")
		require.NoError(t, f.owner.DeleteRollingRestart(ctx, f.otherGroup))
		unchanged, err := f.other.GetRollingRestart(ctx, f.otherGroup)
		require.NoError(t, err)
		require.Equal(t, other, unchanged, "cross-network cancellation must preserve the restart")

		assertConstraintCode(t, f.database, "23503", func() error {
			return f.owner.StartRollingRestart(ctx, f.otherGroup)
		})
		assertConstraintCode(t, f.database, "23503", func() error {
			return f.owner.StartRollingRestart(ctx, fixtureUUID(t, 999))
		})

		require.NoError(t, f.owner.StartRollingRestart(ctx, f.ownerGroup))
		replacement, err := f.owner.GetRollingRestart(ctx, f.ownerGroup)
		require.NoError(t, err)
		require.NotEqual(t, original.ID, replacement.ID, "starting again replaces the operation")
		require.NoError(t, f.owner.DeleteRollingRestart(ctx, f.ownerGroup))
		require.NoError(t, f.owner.DeleteRollingRestart(ctx, f.ownerGroup), "cancellation is idempotent")
		_, err = f.owner.GetRollingRestart(ctx, f.ownerGroup)
		require.ErrorIs(t, err, pgx.ErrNoRows)
		unchanged, err = f.other.GetRollingRestart(ctx, f.otherGroup)
		require.NoError(t, err)
		require.Equal(t, other, unchanged, "owner lifecycle must preserve the other network's restart")
	})
}
