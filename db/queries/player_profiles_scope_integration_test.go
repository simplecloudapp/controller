//go:build integration

package queries_test

import (
	"errors"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// A network must not read the name and skin history of a player who only
// joined another network, nor learn from the answer that the player exists.
func TestNetworkPlayerProfileQueriesHidePlayersOfOtherNetworks(t *testing.T) {
	ctx := t.Context()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		networkA, networkB := playerFixtureUUID(9001), playerFixtureUUID(9002)
		sharedPlayer, playerOfB := playerFixtureUUID(9101), playerFixtureUUID(9102)
		base := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)

		_, err := database.Exec(ctx,
			`INSERT INTO mc_networks (id, name) VALUES ($1, 'profiles-a'), ($2, 'profiles-b')`,
			networkA, networkB)
		require.NoError(t, err)
		_, err = database.Exec(ctx, `INSERT INTO global_players (id) VALUES ($1), ($2)`, sharedPlayer, playerOfB)
		require.NoError(t, err)
		_, err = database.Exec(ctx,
			`INSERT INTO player_profiles (player_id, name, created_at) VALUES
			 ($1, 'SharedOld', $3), ($1, 'SharedNew', $4),
			 ($2, 'SecretOld', $3), ($2, 'SecretNew', $4)`,
			sharedPlayer, playerOfB, base, base.Add(time.Minute))
		require.NoError(t, err)
		_, err = database.Exec(ctx,
			`INSERT INTO network_players (network_id, player_id) VALUES ($1, $3), ($2, $3), ($2, $4)`,
			networkA, networkB, sharedPlayer, playerOfB)
		require.NoError(t, err)

		queries := db.New(database)

		count, err := queries.CountNetworkPlayerProfiles(ctx, db.CountNetworkPlayerProfilesParams{NetworkID: networkA, PlayerID: playerOfB})
		require.NoError(t, err)
		require.Zero(t, count, "network A counted a player who only joined network B")
		profiles, err := queries.ListNetworkPlayerProfiles(ctx, db.ListNetworkPlayerProfilesParams{
			NetworkID: networkA, PlayerID: playerOfB, PageLimit: 10,
		})
		require.NoError(t, err)
		require.Empty(t, profiles, "network A listed a player who only joined network B")
		_, err = queries.GetLatestNetworkPlayerProfile(ctx, db.GetLatestNetworkPlayerProfileParams{NetworkID: networkA, PlayerID: playerOfB})
		require.True(t, errors.Is(err, pgx.ErrNoRows), "latest profile error = %v, want no rows", err)

		count, err = queries.CountNetworkPlayerProfiles(ctx, db.CountNetworkPlayerProfilesParams{NetworkID: networkA, PlayerID: sharedPlayer})
		require.NoError(t, err)
		require.EqualValues(t, 2, count)
		profiles, err = queries.ListNetworkPlayerProfiles(ctx, db.ListNetworkPlayerProfilesParams{
			NetworkID: networkA, PlayerID: sharedPlayer, PageLimit: 1, PageOffset: 1,
		})
		require.NoError(t, err)
		require.Len(t, profiles, 1)
		require.Equal(t, "SharedOld", profiles[0].Name)
		latest, err := queries.GetLatestNetworkPlayerProfile(ctx, db.GetLatestNetworkPlayerProfileParams{NetworkID: networkA, PlayerID: sharedPlayer})
		require.NoError(t, err)
		require.Equal(t, "SharedNew", latest.Name)

		latest, err = queries.GetLatestNetworkPlayerProfile(ctx, db.GetLatestNetworkPlayerProfileParams{NetworkID: networkB, PlayerID: playerOfB})
		require.NoError(t, err)
		require.Equal(t, "SecretNew", latest.Name)
		return nil
	})
	require.NoError(t, err)
}

// Profiles come unverified from a network's proxies. A fake login reported on
// network A must not change the name or skin network B sees, while profiles
// without a network stay visible to every network the player joined.
func TestNetworkProfileViewsIgnoreOtherNetworksReports(t *testing.T) {
	ctx := t.Context()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		networkA, networkB := playerFixtureUUID(9201), playerFixtureUUID(9202)
		victim, legacyOnly := playerFixtureUUID(9301), playerFixtureUUID(9302)
		base := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)

		_, err := database.Exec(ctx,
			`INSERT INTO mc_networks (id, name) VALUES ($1, 'reports-a'), ($2, 'reports-b')`,
			networkA, networkB)
		require.NoError(t, err)
		_, err = database.Exec(ctx, `INSERT INTO global_players (id) VALUES ($1), ($2)`, victim, legacyOnly)
		require.NoError(t, err)
		_, err = database.Exec(ctx,
			`INSERT INTO player_profiles (player_id, network_id, name, texture, created_at) VALUES
			 ($1, NULL, 'LegacyName', 'legacy-skin', $5),
			 ($1, $4, 'RealName', 'real-skin', $6),
			 ($1, $3, 'FakeName', 'fake-skin', $7),
			 ($2, NULL, 'OldTimer', NULL, $5)`,
			victim, legacyOnly, networkA, networkB, base, base.Add(time.Minute), base.Add(2*time.Minute))
		require.NoError(t, err)
		_, err = database.Exec(ctx,
			`INSERT INTO network_players (network_id, player_id, last_seen) VALUES ($1, $3, $4), ($2, $3, $4), ($2, $5, $4)`,
			networkA, networkB, victim, base, legacyOnly)
		require.NoError(t, err)

		queries := db.New(database)

		latest, err := queries.GetLatestPlayerProfileForLogin(ctx, db.GetLatestPlayerProfileForLoginParams{NetworkID: networkB, PlayerID: victim})
		require.NoError(t, err)
		require.Equal(t, "RealName", latest.Name, "login on B compares against A's report")
		latest, err = queries.GetLatestPlayerProfileForLogin(ctx, db.GetLatestPlayerProfileForLoginParams{NetworkID: networkA, PlayerID: victim})
		require.NoError(t, err)
		require.Equal(t, "FakeName", latest.Name)
		// A first login on a network runs before the player joins it, and must
		// still compare against the rows without a network.
		latest, err = queries.GetLatestPlayerProfileForLogin(ctx, db.GetLatestPlayerProfileForLoginParams{NetworkID: networkA, PlayerID: legacyOnly})
		require.NoError(t, err)
		require.Equal(t, "OldTimer", latest.Name, "login on A ignored the profile without a network")

		latest, err = queries.GetLatestNetworkPlayerProfile(ctx, db.GetLatestNetworkPlayerProfileParams{NetworkID: networkB, PlayerID: victim})
		require.NoError(t, err)
		require.Equal(t, "RealName", latest.Name)
		require.Equal(t, "real-skin", latest.Texture.String)
		history, err := queries.ListNetworkPlayerProfiles(ctx, db.ListNetworkPlayerProfilesParams{NetworkID: networkB, PlayerID: victim, PageLimit: 10})
		require.NoError(t, err)
		require.Len(t, history, 2)
		require.Equal(t, []string{"RealName", "LegacyName"}, []string{history[0].Name, history[1].Name})
		count, err := queries.CountNetworkPlayerProfiles(ctx, db.CountNetworkPlayerProfilesParams{NetworkID: networkB, PlayerID: victim})
		require.NoError(t, err)
		require.EqualValues(t, 2, count)

		withProfile, err := queries.GetPlayerWithProfile(ctx, db.GetPlayerWithProfileParams{NetworkID: networkB, PlayerID: victim})
		require.NoError(t, err)
		require.Equal(t, "RealName", withProfile.CurrentName)
		require.Equal(t, "real-skin", withProfile.CurrentTexture.String)
		withProfile, err = queries.GetPlayerWithProfile(ctx, db.GetPlayerWithProfileParams{NetworkID: networkB, PlayerID: legacyOnly})
		require.NoError(t, err)
		require.Equal(t, "OldTimer", withProfile.CurrentName)

		_, err = queries.GetPlayerByNameOnNetwork(ctx, db.GetPlayerByNameOnNetworkParams{NetworkID: networkB, Lower: "FakeName"})
		require.True(t, errors.Is(err, pgx.ErrNoRows), "B found the player under A's reported name: %v", err)
		byName, err := queries.GetPlayerByNameOnNetwork(ctx, db.GetPlayerByNameOnNetworkParams{NetworkID: networkB, Lower: "realname"})
		require.NoError(t, err)
		require.Equal(t, victim, byName.PlayerID)

		listed, err := queries.ListNetworkPlayers(ctx, db.ListNetworkPlayersParams{
			NetworkID: networkB, PresenceMode: "any", FilterPlayerIds: []pgtype.UUID{victim},
			SortBy: "name", SortOrder: "asc", PageLimit: 10,
		})
		require.NoError(t, err)
		require.Len(t, listed, 1)
		require.Equal(t, "RealName", listed[0].CurrentName)
		total, err := queries.CountNetworkPlayers(ctx, db.CountNetworkPlayersParams{NetworkID: networkB, Search: "FakeName", PresenceMode: "any"})
		require.NoError(t, err)
		require.Zero(t, total, "B's player search matched A's reported name")

		byIDs, err := queries.ListNetworkPlayersByIDs(ctx, db.ListNetworkPlayersByIDsParams{NetworkID: networkB, PlayerIds: []pgtype.UUID{victim}})
		require.NoError(t, err)
		require.Len(t, byIDs, 1)
		require.Equal(t, "RealName", byIDs[0].CurrentName)

		created, err := queries.CreatePlayerProfile(ctx, db.CreatePlayerProfileParams{PlayerID: victim, NetworkID: networkA, Name: "FakeAgain"})
		require.NoError(t, err)
		require.Equal(t, networkA, created.NetworkID)

		_, err = database.Exec(ctx, `DELETE FROM mc_networks WHERE id = $1`, networkA)
		require.NoError(t, err)
		var remaining int
		require.NoError(t, database.QueryRow(ctx,
			`SELECT count(*) FROM player_profiles WHERE player_id = $1`, victim).Scan(&remaining))
		require.Equal(t, 2, remaining, "deleting network A must remove only A's profiles")
		return nil
	})
	require.NoError(t, err)
}
