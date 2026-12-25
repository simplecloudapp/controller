//go:build integration

package dbscope

import (
	"testing"

	"controller-v2/internal/networkpassword"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countRows returns how many rows query, with one argument, counts.
func (f *queryFixture) countRows(t *testing.T, query string, argument any) int {
	t.Helper()
	var count int
	require.NoError(t, f.database.QueryRow(t.Context(), query, argument).Scan(&count))
	return count
}

// TestNetworkAndAPIKeyWritesNeverCrossNetworkBoundaries covers the writes the
// network and API key handlers make: each changes only its own network.
func TestNetworkAndAPIKeyWritesNeverCrossNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()

		displayName := pgtype.Text{String: "Renamed Owner", Valid: true}
		renamed, err := f.owner.RenameNetwork(ctx, "renamed-owner", displayName)
		require.NoError(t, err, "rename own network")
		assert.Equal(t, f.ownerNetwork, renamed.ID)
		assert.Equal(t, "renamed-owner", renamed.Name)
		assert.Equal(t, displayName, renamed.DisplayName)
		renamed, err = f.owner.RenameNetwork(ctx, "renamed-again", pgtype.Text{})
		require.NoError(t, err, "rename own network without a display name")
		assert.Equal(t, displayName, renamed.DisplayName, "a rename without a display name keeps it")
		other, err := f.other.GetNetwork(ctx)
		require.NoError(t, err)
		assert.Equal(t, "other", other.Name, "renaming must not touch another network")

		named := pgtype.Text{String: "CI deploy", Valid: true}
		ownerKey, err := f.owner.AddNetworkPassword(ctx, networkpassword.Hash("owner-password"), named)
		require.NoError(t, err, "add own API key")
		assert.Equal(t, f.ownerNetwork, ownerKey.McNetworkID)
		assert.Equal(t, networkpassword.Hash("owner-password"), ownerKey.PasswordSha256)
		assert.Empty(t, ownerKey.PasswordHash, "a new API key has no bcrypt hash")
		assert.Equal(t, named, ownerKey.Name)
		otherKey, err := f.other.AddNetworkPassword(ctx, networkpassword.Hash("other-password"), pgtype.Text{})
		require.NoError(t, err, "add other API key")
		assert.Equal(t, f.otherNetwork, otherKey.McNetworkID)

		require.NoError(t, f.other.DeleteNetworkPassword(ctx, ownerKey.ID))
		_, err = f.owner.GetNetworkPasswordName(ctx, ownerKey.ID)
		require.NoError(t, err, "another network cannot delete the key")
		require.NoError(t, f.owner.DeleteNetworkPassword(ctx, ownerKey.ID))
		_, err = f.owner.GetNetworkPasswordName(ctx, ownerKey.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "the owner deletes its own key")

		require.NoError(t, f.owner.DeleteNetworkCascade(ctx))
		_, err = f.owner.GetNetwork(ctx)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "the owner network is gone")
		assert.Zero(t, f.countRows(t, `SELECT count(*) FROM server_groups WHERE mc_network_id = $1`, f.ownerNetwork))
		_, err = f.other.GetNetwork(ctx)
		require.NoError(t, err, "another network survives")
		assert.NotZero(t, f.countRows(t, `SELECT count(*) FROM server_groups WHERE mc_network_id = $1`, f.otherNetwork))
		_, err = f.other.GetNetworkPasswordName(ctx, otherKey.ID)
		require.NoError(t, err, "another network keeps its keys")
	})
}

// TestNetworkAndAPIKeyLocksReturnOnlyOwnRows covers the locking lookups that
// the audited network and API key writes use to read a row before changing it.
func TestNetworkAndAPIKeyLocksReturnOnlyOwnRows(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()

		network, err := f.owner.GetNetworkForUpdate(ctx)
		require.NoError(t, err, "lock own network for delete")
		assert.Equal(t, f.ownerNetwork, network.ID)
		assert.Equal(t, "owner", network.Name)
		network, err = f.other.GetNetworkForNoKeyUpdate(ctx)
		require.NoError(t, err, "lock own network for rename")
		assert.Equal(t, f.otherNetwork, network.ID)
		assert.Equal(t, "other", network.Name)

		ownerKey, err := f.owner.AddNetworkPassword(ctx, networkpassword.Hash("owner-password"), pgtype.Text{String: "CI deploy", Valid: true})
		require.NoError(t, err)
		locked, err := f.owner.GetNetworkPasswordForUpdate(ctx, ownerKey.ID)
		require.NoError(t, err, "lock own API key")
		assert.Equal(t, ownerKey, locked)
		_, err = f.other.GetNetworkPasswordForUpdate(ctx, ownerKey.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network API key must be invisible")
	})
}
