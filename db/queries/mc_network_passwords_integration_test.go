//go:build integration

package queries_test

import (
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestNetworkPasswordIsAcceptedOnlyByItsSHA256(t *testing.T) {
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err, "clone integration database")
	t.Cleanup(func() {
		require.NoError(t, cleanup(), "clean up integration database")
	})

	const (
		networkID          = "123e4567-e89b-12d3-a456-426614174201"
		bcryptOnlyPassword = "bcrypt-only-network-password"
		newPassword        = "new-network-password"
	)
	_, err = database.Pool().Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'sha256-only-password')`, networkID)
	require.NoError(t, err, "seed network")
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(bcryptOnlyPassword), bcrypt.MinCost)
	require.NoError(t, err, "hash password")
	_, err = database.Pool().Exec(t.Context(), `
		INSERT INTO mc_network_passwords (mc_network_id, password_hash, name)
		VALUES ($1, $2, 'default')`,
		networkID,
		string(bcryptHash),
	)
	require.NoError(t, err, "seed bcrypt-only password")
	queries := db.New(database.Pool())
	added, err := queries.AddNetworkPassword(t.Context(), db.AddNetworkPasswordParams{
		McNetworkID:    pgtype.UUID{Bytes: uuid.MustParse(networkID), Valid: true},
		PasswordSha256: networkpassword.Hash(newPassword),
		Name:           pgtype.Text{String: "CI deploy", Valid: true},
	})
	require.NoError(t, err, "add password")
	require.Empty(t, added.PasswordHash, "a new password gets no bcrypt hash")
	checker := networkpassword.NewChecker(queries, nil)

	_, valid, err := checker.Validate(t.Context(), networkID, bcryptOnlyPassword)
	require.NoError(t, err, "check bcrypt-only password")
	require.False(t, valid, "a password with only a bcrypt hash is refused")

	keyID, valid, err := checker.Validate(t.Context(), networkID, newPassword)
	require.NoError(t, err, "check new password")
	require.True(t, valid, "a new password is accepted by its SHA-256")
	require.Equal(t, uuid.UUID(added.ID.Bytes).String(), keyID)
}
