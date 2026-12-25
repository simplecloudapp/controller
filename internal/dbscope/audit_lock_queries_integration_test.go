//go:build integration

package dbscope

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuditLockLookupsReturnOnlyOwnRows covers the locking lookups that audited
// writes use to read a row's values before changing it.
func TestAuditLockLookupsReturnOnlyOwnRows(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()

		host, err := f.owner.GetServerhostForUpdate(ctx, f.ownerHost)
		require.NoError(t, err, "lock own serverhost")
		assert.Equal(t, f.ownerHost, host.ID)
		_, err = f.owner.GetServerhostForUpdate(ctx, f.otherHost)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network serverhost must be invisible")

		secret, err := f.owner.CreateNetworkSecret(ctx, "SHARED_KEY", "owner-ciphertext")
		require.NoError(t, err, "create owner secret")
		_, err = f.other.CreateNetworkSecret(ctx, "OTHER_KEY", "other-ciphertext")
		require.NoError(t, err, "create other secret")
		lockedSecret, err := f.owner.GetNetworkSecretForUpdate(ctx, "SHARED_KEY")
		require.NoError(t, err, "lock own secret")
		assert.Equal(t, secret, lockedSecret)
		_, err = f.owner.GetNetworkSecretForUpdate(ctx, "OTHER_KEY")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network secret must be invisible")

		variable, err := f.owner.CreateNetworkEnvironmentVariable(ctx, "SHARED_KEY", "owner-ciphertext")
		require.NoError(t, err, "create owner environment variable")
		_, err = f.other.CreateNetworkEnvironmentVariable(ctx, "OTHER_KEY", "other-ciphertext")
		require.NoError(t, err, "create other environment variable")
		lockedVariable, err := f.owner.GetNetworkEnvironmentVariableForUpdate(ctx, "SHARED_KEY")
		require.NoError(t, err, "lock own environment variable")
		assert.Equal(t, variable, lockedVariable)
		_, err = f.owner.GetNetworkEnvironmentVariableForUpdate(ctx, "OTHER_KEY")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network environment variable must be invisible")
	})
}
