//go:build integration

package queries_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
)

type playerListFixture struct {
	networkID pgtype.UUID
	players   []pgtype.UUID
	base      time.Time
}

type playerListQueries interface {
	ListNetworkPlayers(context.Context, db.ListNetworkPlayersParams) ([]db.ListNetworkPlayersRow, error)
	CountNetworkPlayers(context.Context, db.CountNetworkPlayersParams) (int64, error)
}

func TestPlayerListQueryCombinesCurrentNamePresenceSortingAndPagination(t *testing.T) {
	ctx := t.Context()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		fixture, err := seedPlayerListFixture(ctx, database)
		if err != nil {
			return err
		}
		queries := dbscope.NewPlayerListQueries(database)

		if err := assertLiteralCurrentNameSearch(ctx, t, queries, fixture); err != nil {
			return err
		}
		if err := assertPlayerPresenceFilters(ctx, t, queries, fixture); err != nil {
			return err
		}
		if err := assertPersistentPlayerFilters(ctx, t, queries, fixture); err != nil {
			return err
		}
		return assertPlayerSortingAndPagination(ctx, t, queries, fixture)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertPersistentPlayerFilters(
	ctx context.Context,
	t *testing.T,
	queries playerListQueries,
	fixture playerListFixture,
) error {
	t.Helper()

	rows, total, err := queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID:            fixture.networkID,
		PresenceMode:         "any",
		FilterPlayerIds:      []pgtype.UUID{fixture.players[0], fixture.players[1]},
		FirstSeenFrom:        requiredTimestamptz(fixture.base.Add(time.Minute)),
		FirstSeenTo:          requiredTimestamptz(fixture.base.Add(time.Minute)),
		LastSeenFrom:         requiredTimestamptz(fixture.base.Add(5 * time.Minute)),
		LastSeenTo:           requiredTimestamptz(fixture.base.Add(5 * time.Minute)),
		OnlineTimeSecondsMin: requiredInt8(20),
		OnlineTimeSecondsMax: requiredInt8(20),
		SortBy:               "name",
		SortOrder:            "asc",
		PageLimit:            10,
	})
	if err != nil {
		return fmt.Errorf("persistent player filters: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[1])
	if total != 1 {
		t.Fatalf("persistent filter total = %d, want 1", total)
	}
	return nil
}

func assertLiteralCurrentNameSearch(
	ctx context.Context,
	t *testing.T,
	queries playerListQueries,
	fixture playerListFixture,
) error {
	t.Helper()

	rows, total, err := queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, Search: "Alpha_One", PresenceMode: "any",
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("literal current-name search: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[0])
	if total != 1 {
		t.Fatalf("literal search total = %d, want 1", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, Search: "PreviousName", PresenceMode: "any",
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("historical-name search: %w", err)
	}
	assertPlayerList(t, rows)
	if total != 0 {
		t.Fatalf("historical-name search total = %d, want 0", total)
	}
	return nil
}

func assertPlayerPresenceFilters(
	ctx context.Context,
	t *testing.T,
	queries playerListQueries,
	fixture playerListFixture,
) error {
	t.Helper()

	rows, total, err := queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "include",
		PresencePlayerIds: []pgtype.UUID{fixture.players[0], fixture.players[2]},
		SortBy:            "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("include presence filter: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[0], fixture.players[2])
	if total != 2 {
		t.Fatalf("include presence total = %d, want 2", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "exclude",
		PresencePlayerIds: []pgtype.UUID{fixture.players[0]},
		SortBy:            "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("exclude presence filter: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[1], fixture.players[2])
	if total != 2 {
		t.Fatalf("exclude presence total = %d, want 2", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "include", PresencePlayerIds: []pgtype.UUID{},
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("empty include presence filter: %w", err)
	}
	assertPlayerList(t, rows)
	if total != 0 {
		t.Fatalf("empty include presence total = %d, want 0", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "exclude", PresencePlayerIds: []pgtype.UUID{},
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("empty exclude presence filter: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[0], fixture.players[1], fixture.players[2])
	if total != 3 {
		t.Fatalf("empty exclude presence total = %d, want 3", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "include", PresencePlayerIds: nil,
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("nil include presence filter: %w", err)
	}
	assertPlayerList(t, rows)
	if total != 0 {
		t.Fatalf("nil include presence total = %d, want 0", total)
	}

	rows, total, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "exclude", PresencePlayerIds: nil,
		SortBy: "name", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("nil exclude presence filter: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[0], fixture.players[1], fixture.players[2])
	if total != 3 {
		t.Fatalf("nil exclude presence total = %d, want 3", total)
	}
	return nil
}

func assertPlayerSortingAndPagination(
	ctx context.Context,
	t *testing.T,
	queries playerListQueries,
	fixture playerListFixture,
) error {
	t.Helper()

	rows, total, err := queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "any",
		SortBy: "online_time_seconds", SortOrder: "desc", PageLimit: 1, PageOffset: 1,
	})
	if err != nil {
		return fmt.Errorf("online-time page: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[1])
	if total != 3 {
		t.Fatalf("paginated total = %d, want 3", total)
	}

	rows, _, err = queryPlayerPage(ctx, queries, db.ListNetworkPlayersParams{
		NetworkID: fixture.networkID, PresenceMode: "any",
		SortBy: "last_seen", SortOrder: "asc", PageLimit: 10,
	})
	if err != nil {
		return fmt.Errorf("last-seen sort: %w", err)
	}
	assertPlayerList(t, rows, fixture.players[2], fixture.players[1], fixture.players[0])
	return nil
}

func queryPlayerPage(
	ctx context.Context,
	queries playerListQueries,
	params db.ListNetworkPlayersParams,
) ([]db.ListNetworkPlayersRow, int64, error) {
	rows, err := queries.ListNetworkPlayers(ctx, params)
	if err != nil {
		return nil, 0, err
	}
	total, err := queries.CountNetworkPlayers(ctx, db.CountNetworkPlayersParams{
		NetworkID:            params.NetworkID,
		Search:               params.Search,
		PresenceMode:         params.PresenceMode,
		PresencePlayerIds:    params.PresencePlayerIds,
		FilterPlayerIds:      params.FilterPlayerIds,
		FirstSeenFrom:        params.FirstSeenFrom,
		FirstSeenTo:          params.FirstSeenTo,
		LastSeenFrom:         params.LastSeenFrom,
		LastSeenTo:           params.LastSeenTo,
		OnlineTimeSecondsMin: params.OnlineTimeSecondsMin,
		OnlineTimeSecondsMax: params.OnlineTimeSecondsMax,
	})
	return rows, total, err
}

func seedPlayerListFixture(ctx context.Context, database testsupport.DBTX) (playerListFixture, error) {
	fixture := playerListFixture{
		networkID: playerFixtureUUID(1),
		players: []pgtype.UUID{
			playerFixtureUUID(101),
			playerFixtureUUID(102),
			playerFixtureUUID(103),
		},
		base: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
	}
	otherNetworkID := playerFixtureUUID(2)
	otherPlayerID := playerFixtureUUID(201)
	base := fixture.base

	if _, err := database.Exec(ctx,
		`INSERT INTO mc_networks (id, name) VALUES ($1, 'players-owner'), ($2, 'players-other')`,
		fixture.networkID, otherNetworkID,
	); err != nil {
		return playerListFixture{}, err
	}
	if _, err := database.Exec(ctx,
		`INSERT INTO global_players (id) VALUES ($1), ($2), ($3), ($4)`,
		fixture.players[0], fixture.players[1], fixture.players[2], otherPlayerID,
	); err != nil {
		return playerListFixture{}, err
	}
	if _, err := database.Exec(ctx,
		`INSERT INTO player_profiles (id, player_id, name, created_at) VALUES
		 ($1, $2, 'PreviousName', $3),
		 ($4, $2, 'Alpha_One', $5),
		 ($6, $7, 'AlphaXOne', $5),
		 ($8, $9, 'Bravo', $5),
		 ($10, $11, 'OtherNetwork', $5)`,
		playerFixtureUUID(301), fixture.players[0], base,
		playerFixtureUUID(302), base.Add(time.Minute),
		playerFixtureUUID(303), fixture.players[1],
		playerFixtureUUID(304), fixture.players[2],
		playerFixtureUUID(305), otherPlayerID,
	); err != nil {
		return playerListFixture{}, err
	}
	if _, err := database.Exec(ctx,
		`INSERT INTO network_players
		 (id, network_id, player_id, first_seen, last_seen, online_time_seconds) VALUES
		 ($1, $2, $3, $4, $5, 30),
		 ($6, $2, $7, $8, $9, 20),
		 ($10, $2, $11, $12, $13, 20),
		 ($14, $15, $16, $4, $5, 99)`,
		playerFixtureUUID(401), fixture.networkID, fixture.players[0], base, base.Add(6*time.Minute),
		playerFixtureUUID(402), fixture.players[1], base.Add(time.Minute), base.Add(5*time.Minute),
		playerFixtureUUID(403), fixture.players[2], base.Add(2*time.Minute), base.Add(4*time.Minute),
		playerFixtureUUID(404), otherNetworkID, otherPlayerID,
	); err != nil {
		return playerListFixture{}, err
	}
	return fixture, nil
}

func requiredTimestamptz(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value, Valid: true}
}

func requiredInt8(value int64) pgtype.Int8 {
	return pgtype.Int8{Int64: value, Valid: true}
}

func playerFixtureUUID(value int) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(fmt.Sprintf("00000000-0000-0000-0000-%012d", value)); err != nil {
		panic(err)
	}
	return id
}

func assertPlayerList(t *testing.T, rows []db.ListNetworkPlayersRow, want ...pgtype.UUID) {
	t.Helper()
	if len(rows) != len(want) {
		t.Fatalf("player row count = %d, want %d; rows = %+v", len(rows), len(want), rows)
	}
	for i := range want {
		if rows[i].PlayerID != want[i] {
			t.Fatalf("player row %d = %s, want %s", i, rows[i].PlayerID.String(), want[i].String())
		}
	}
}
