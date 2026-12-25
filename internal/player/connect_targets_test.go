package player

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	networkutil "controller-v2/internal/network/util"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func testUUID(id byte) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte{id}, Valid: true}
}

func testServer(id byte, numericalID int32, state string) db.Server {
	return db.Server{ID: testUUID(id), NumericalID: numericalID, State: state}
}

// fakeConnectTargetQueries serves one network's servers from memory. Names
// match case-insensitively, as in the database.
type fakeConnectTargetQueries struct {
	serverDetails     []db.GetServerWithDetailsByNetworkRow
	groups            []db.ServerGroup
	groupServers      map[pgtype.UUID][]db.Server
	persistentServers []db.PersistentServer
	instances         map[pgtype.UUID]db.Server
	err               error
}

func (q fakeConnectTargetQueries) GetServerWithDetails(_ context.Context, id pgtype.UUID) (db.GetServerWithDetailsByNetworkRow, error) {
	if q.err != nil {
		return db.GetServerWithDetailsByNetworkRow{}, q.err
	}
	for _, server := range q.serverDetails {
		if server.ID == id {
			return server, nil
		}
	}
	return db.GetServerWithDetailsByNetworkRow{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetServerGroup(_ context.Context, id pgtype.UUID) (db.ServerGroup, error) {
	if q.err != nil {
		return db.ServerGroup{}, q.err
	}
	for _, group := range q.groups {
		if group.ID == id {
			return group, nil
		}
	}
	return db.ServerGroup{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetServerGroupByName(_ context.Context, name string) (db.ServerGroup, error) {
	if q.err != nil {
		return db.ServerGroup{}, q.err
	}
	for _, group := range q.groups {
		if strings.EqualFold(group.Name, name) {
			return group, nil
		}
	}
	return db.ServerGroup{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetServersForServerGroup(_ context.Context, serverGroupID pgtype.UUID) ([]db.Server, error) {
	if q.err != nil {
		return nil, q.err
	}
	return q.groupServers[serverGroupID], nil
}

func (q fakeConnectTargetQueries) GetServerByGroupAndNumericalID(
	_ context.Context,
	serverGroupID pgtype.UUID,
	numericalID int32,
) (db.Server, error) {
	if q.err != nil {
		return db.Server{}, q.err
	}
	for _, server := range q.groupServers[serverGroupID] {
		if server.NumericalID == numericalID {
			return server, nil
		}
	}
	return db.Server{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetPersistentServerByName(_ context.Context, name string) (db.PersistentServer, error) {
	if q.err != nil {
		return db.PersistentServer{}, q.err
	}
	for _, persistentServer := range q.persistentServers {
		if strings.EqualFold(persistentServer.Name, name) {
			return persistentServer, nil
		}
	}
	return db.PersistentServer{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetPersistentServer(_ context.Context, id pgtype.UUID) (db.PersistentServer, error) {
	if q.err != nil {
		return db.PersistentServer{}, q.err
	}
	for _, persistentServer := range q.persistentServers {
		if persistentServer.ID == id {
			return persistentServer, nil
		}
	}
	return db.PersistentServer{}, pgx.ErrNoRows
}

func (q fakeConnectTargetQueries) GetServerForPersistentServer(_ context.Context, persistentServerID pgtype.UUID) (db.Server, error) {
	if q.err != nil {
		return db.Server{}, q.err
	}
	instance, found := q.instances[persistentServerID]
	if !found {
		return db.Server{}, pgx.ErrNoRows
	}
	return instance, nil
}

// testConnectNetwork is a network with:
//   - group "lobby": server 1 available, server 2 starting, server 3 available
//   - group "empty": server 1 starting
//   - group "bed-wars": servers 1 and 2 available
//   - group "bed": server 1 available
//   - group "skywars-2": server 3 available
//   - proxy group "proxy": server 1 available
//   - persistent server "survival", available
//   - persistent server "creative", stopped
//   - persistent server "skyblock", starting
//   - persistent server "hardcore", without an instance
//   - persistent proxy "edge", available
//   - persistent server "bed-wars-1", available, which shares its name with
//     server 1 of group "bed-wars"
//   - a server whose owner is gone
func testConnectNetwork() fakeConnectTargetQueries {
	lobby := db.ServerGroup{ID: testUUID(0x10), Name: "lobby", Type: networkutil.ServerTypeServer}
	empty := db.ServerGroup{ID: testUUID(0x11), Name: "empty", Type: networkutil.ServerTypeServer}
	proxy := db.ServerGroup{ID: testUUID(0x12), Name: "proxy", Type: networkutil.ServerTypeProxy}
	bedWars := db.ServerGroup{ID: testUUID(0x13), Name: "bed-wars", Type: networkutil.ServerTypeServer}
	bed := db.ServerGroup{ID: testUUID(0x14), Name: "bed", Type: networkutil.ServerTypeServer}
	skywarsTwo := db.ServerGroup{ID: testUUID(0x15), Name: "skywars-2", Type: networkutil.ServerTypeServer}
	survival := db.PersistentServer{ID: testUUID(0x20), Name: "survival", Type: networkutil.ServerTypeServer}
	creative := db.PersistentServer{ID: testUUID(0x21), Name: "creative", Type: networkutil.ServerTypeServer}
	skyblock := db.PersistentServer{ID: testUUID(0x22), Name: "skyblock", Type: networkutil.ServerTypeServer}
	hardcore := db.PersistentServer{ID: testUUID(0x23), Name: "hardcore", Type: networkutil.ServerTypeServer}
	edge := db.PersistentServer{ID: testUUID(0x24), Name: "edge", Type: networkutil.ServerTypeProxy}
	bedWarsOne := db.PersistentServer{ID: testUUID(0x25), Name: "bed-wars-1", Type: networkutil.ServerTypeServer}

	return fakeConnectTargetQueries{
		serverDetails: []db.GetServerWithDetailsByNetworkRow{
			testGroupServerDetails(1, lobby, 1, networkutil.ServerStateAvailable),
			testGroupServerDetails(2, lobby, 2, networkutil.ServerStateStarting),
			testGroupServerDetails(5, proxy, 1, networkutil.ServerStateAvailable),
			testPersistentServerDetails(6, survival, networkutil.ServerStateAvailable),
			{ID: testUUID(7), NumericalID: 4, State: networkutil.ServerStateAvailable},
		},
		groups: []db.ServerGroup{lobby, empty, proxy, bedWars, bed, skywarsTwo},
		groupServers: map[pgtype.UUID][]db.Server{
			lobby.ID: {
				testServer(1, 1, networkutil.ServerStateAvailable),
				testServer(2, 2, networkutil.ServerStateStarting),
				testServer(3, 3, networkutil.ServerStateAvailable),
			},
			empty.ID: {testServer(4, 1, networkutil.ServerStateStarting)},
			proxy.ID: {testServer(5, 1, networkutil.ServerStateAvailable)},
			bedWars.ID: {
				testServer(11, 1, networkutil.ServerStateAvailable),
				testServer(12, 2, networkutil.ServerStateAvailable),
			},
			bed.ID:        {testServer(13, 1, networkutil.ServerStateAvailable)},
			skywarsTwo.ID: {testServer(14, 3, networkutil.ServerStateAvailable)},
		},
		persistentServers: []db.PersistentServer{survival, creative, skyblock, hardcore, edge, bedWarsOne},
		instances: map[pgtype.UUID]db.Server{
			survival.ID:   testServer(6, 1, networkutil.ServerStateAvailable),
			creative.ID:   testServer(8, 1, networkutil.ServerStateStopped),
			skyblock.ID:   testServer(9, 1, networkutil.ServerStateStarting),
			edge.ID:       testServer(10, 1, networkutil.ServerStateAvailable),
			bedWarsOne.ID: testServer(15, 1, networkutil.ServerStateAvailable),
		},
	}
}

func testGroupServerDetails(id byte, group db.ServerGroup, numericalID int32, state string) db.GetServerWithDetailsByNetworkRow {
	return db.GetServerWithDetailsByNetworkRow{
		ID:              testUUID(id),
		ServerGroupID:   group.ID,
		NumericalID:     numericalID,
		State:           state,
		ServerGroupName: pgtype.Text{String: group.Name, Valid: true},
		ServerGroupType: pgtype.Text{String: group.Type, Valid: true},
	}
}

func testPersistentServerDetails(id byte, persistentServer db.PersistentServer, state string) db.GetServerWithDetailsByNetworkRow {
	return db.GetServerWithDetailsByNetworkRow{
		ID:                   testUUID(id),
		PersistentServerID:   persistentServer.ID,
		NumericalID:          1,
		State:                state,
		PersistentServerName: pgtype.Text{String: persistentServer.Name, Valid: true},
		PersistentServerType: pgtype.Text{String: persistentServer.Type, Valid: true},
	}
}

func testSingleServerDestination(id byte, name string) ConnectDestination {
	candidate := connectCandidate{serverID: testUUID(id).String(), serverName: name}
	return buildSingleServerDestination(candidate)
}

type connectResolverTest struct {
	name    string
	target  ConnectTarget
	want    ConnectDestination
	wantErr error
}

func runConnectResolverTests(t *testing.T, newResolver func(t *testing.T) ConnectResolver, tests []connectResolverTest) {
	t.Helper()

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resolver := newResolver(t)
			destination, err := resolver.Resolve(t.Context(), test.target)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if !reflect.DeepEqual(destination, test.want) {
				t.Fatalf("destination = %#v, want %#v", destination, test.want)
			}
		})
	}
}

func TestConnectResolverResolvesServers(t *testing.T) {
	t.Parallel()

	runConnectResolverTests(t, newTestConnectResolver, []connectResolverTest{
		{name: "available group server", target: ServerTarget{ID: testUUID(1)}, want: testSingleServerDestination(1, "lobby-1")},
		{name: "available persistent server instance", target: ServerTarget{ID: testUUID(6)}, want: testSingleServerDestination(6, "survival")},
		{name: "starting server is not connectable", target: ServerTarget{ID: testUUID(2)}, want: ConnectDestination{}},
		{name: "proxy is not connectable", target: ServerTarget{ID: testUUID(5)}, want: ConnectDestination{}},
		{name: "server whose owner is gone is not connectable", target: ServerTarget{ID: testUUID(7)}, want: ConnectDestination{}},
		{name: "unknown server", target: ServerTarget{ID: testUUID(0xff)}, wantErr: ErrServerNotFound},
	})
}

// newTestConnectResolver returns a resolver for testConnectNetwork. Server 3
// of group "lobby" reported 7 players just before the resolver reads it.
func newTestConnectResolver(t *testing.T) ConnectResolver {
	t.Helper()
	return newTestConnectResolverReadingAfter(t, testConnectNetwork(), 0)
}

// newTestConnectResolverReadingAfter returns a resolver for queries that reads
// player counts readAfter server 3 reported 7 players.
func newTestConnectResolverReadingAfter(t *testing.T, queries connectTargetQueries, readAfter time.Duration) ConnectResolver {
	t.Helper()

	store := cache.NewMemoryStore(time.Hour, 20)
	t.Cleanup(func() { _ = store.Close() })
	metricsStore := cache.NewMetricsStore(store, time.Hour)
	metrics := cache.ServerMetrics{PlayerCount: 7}
	err := metricsStore.SetServerMetrics(t.Context(), testUUID(3).String(), metrics)
	if err != nil {
		t.Fatalf("set metrics: %v", err)
	}
	now := time.Now().Add(readAfter)
	return NewConnectResolver(queries, metricsStore, now)
}

func TestConnectResolverResolvesServerNames(t *testing.T) {
	t.Parallel()

	runConnectResolverTests(t, newTestConnectResolver, []connectResolverTest{
		{name: "persistent server", target: ServerNameTarget{Name: "survival"}, want: testSingleServerDestination(6, "survival")},
		{name: "persistent server name ignores case", target: ServerNameTarget{Name: "SURVIVAL"}, want: testSingleServerDestination(6, "survival")},
		{name: "stopped persistent server", target: ServerNameTarget{Name: "creative"}, want: ConnectDestination{}},
		{name: "group server", target: ServerNameTarget{Name: "lobby-3"}, want: testSingleServerDestination(3, "lobby-3")},
		{name: "group server name ignores case", target: ServerNameTarget{Name: "LOBBY-1"}, want: testSingleServerDestination(1, "lobby-1")},
		{name: "starting group server", target: ServerNameTarget{Name: "lobby-2"}, want: ConnectDestination{}},
		{name: "proxy group server", target: ServerNameTarget{Name: "proxy-1"}, want: ConnectDestination{}},
		{name: "group name containing a dash", target: ServerNameTarget{Name: "bed-wars-2"}, want: testSingleServerDestination(12, "bed-wars-2")},
		{name: "group name that prefixes another", target: ServerNameTarget{Name: "bed-1"}, want: testSingleServerDestination(13, "bed-1")},
		{name: "group name ending in a number", target: ServerNameTarget{Name: "skywars-2-3"}, want: testSingleServerDestination(14, "skywars-2-3")},
		{name: "name of a persistent and a group server", target: ServerNameTarget{Name: "Bed-Wars-1"}, wantErr: ErrAmbiguousServerName},
		{name: "unknown numerical ID", target: ServerNameTarget{Name: "lobby-9"}, wantErr: ErrServerNotFound},
		{name: "group name alone", target: ServerNameTarget{Name: "lobby"}, wantErr: ErrServerNotFound},
		{name: "non-canonical numerical ID", target: ServerNameTarget{Name: "lobby-01"}, wantErr: ErrServerNotFound},
		{name: "fallback name of a server whose owner is gone", target: ServerNameTarget{Name: "server-4"}, wantErr: ErrServerNotFound},
		{name: "unknown name", target: ServerNameTarget{Name: "skywars-1"}, wantErr: ErrServerNotFound},
	})
}

func TestConnectResolverResolvesServerGroups(t *testing.T) {
	t.Parallel()

	minPlayers := playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS
	random := playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM
	lobbyByPlayerCount := ConnectDestination{
		candidates: []connectCandidate{
			{serverID: testUUID(1).String(), serverName: "lobby-1"},
			{serverID: testUUID(3).String(), serverName: "lobby-3", playerCount: 7},
		},
		selectionMode: minPlayers,
	}
	lobbyAtRandom := ConnectDestination{
		candidates: []connectCandidate{
			{serverID: testUUID(1).String(), serverName: "lobby-1"},
			{serverID: testUUID(3).String(), serverName: "lobby-3"},
		},
		selectionMode: random,
	}
	runConnectResolverTests(t, newTestConnectResolver, []connectResolverTest{
		{name: "group by player count", target: ServerGroupTarget{ID: testUUID(0x10), SelectionMode: minPlayers}, want: lobbyByPlayerCount},
		{name: "random selection skips player counts", target: ServerGroupTarget{ID: testUUID(0x10), SelectionMode: random}, want: lobbyAtRandom},
		{name: "group without connectable server", target: ServerGroupTarget{ID: testUUID(0x11)}, want: ConnectDestination{}},
		{name: "proxy group is not connectable", target: ServerGroupTarget{ID: testUUID(0x12)}, want: ConnectDestination{}},
		{name: "unknown group", target: ServerGroupTarget{ID: testUUID(0xff)}, wantErr: ErrServerGroupNotFound},

		{name: "group by name", target: ServerGroupNameTarget{Name: "lobby", SelectionMode: random}, want: lobbyAtRandom},
		{name: "group name ignores case", target: ServerGroupNameTarget{Name: "LOBBY", SelectionMode: minPlayers}, want: lobbyByPlayerCount},
		{
			name:   "group name containing a dash",
			target: ServerGroupNameTarget{Name: "bed-wars", SelectionMode: random},
			want: ConnectDestination{
				candidates: []connectCandidate{
					{serverID: testUUID(11).String(), serverName: "bed-wars-1"},
					{serverID: testUUID(12).String(), serverName: "bed-wars-2"},
				},
				selectionMode: random,
			},
		},
		{name: "unknown group name", target: ServerGroupNameTarget{Name: "skywars"}, wantErr: ErrServerGroupNotFound},
	})
}

func TestConnectResolverResolvesPersistentServers(t *testing.T) {
	t.Parallel()

	runConnectResolverTests(t, newTestConnectResolver, []connectResolverTest{
		{name: "available persistent server", target: PersistentServerTarget{ID: testUUID(0x20)}, want: testSingleServerDestination(6, "survival")},
		{name: "stopped persistent server", target: PersistentServerTarget{ID: testUUID(0x21)}, want: ConnectDestination{}},
		{name: "starting persistent server", target: PersistentServerTarget{ID: testUUID(0x22)}, want: ConnectDestination{}},
		{name: "persistent server without instance", target: PersistentServerTarget{ID: testUUID(0x23)}, want: ConnectDestination{}},
		{name: "persistent proxy is not connectable", target: PersistentServerTarget{ID: testUUID(0x24)}, want: ConnectDestination{}},
		{name: "unknown persistent server", target: PersistentServerTarget{ID: testUUID(0xff)}, wantErr: ErrPersistentServerNotFound},
	})
}

func TestConnectResolverCountsStaleMetricsAsEmpty(t *testing.T) {
	t.Parallel()

	afterFreshness := cache.DefaultMetricsFreshness + time.Minute
	resolver := newTestConnectResolverReadingAfter(t, testConnectNetwork(), afterFreshness)
	minPlayers := playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS
	target := ServerGroupTarget{ID: testUUID(0x10), SelectionMode: minPlayers}

	destination, err := resolver.Resolve(t.Context(), target)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	for _, candidate := range destination.candidates {
		if candidate.playerCount != 0 {
			t.Fatalf("candidate %s player count = %d, want 0 for stale metrics", candidate.serverName, candidate.playerCount)
		}
	}
}

func TestConnectResolverWrapsLookupFailures(t *testing.T) {
	t.Parallel()

	lookupErr := errors.New("connection reset")
	resolver := newTestConnectResolverReadingAfter(t, fakeConnectTargetQueries{err: lookupErr}, 0)
	targets := []ConnectTarget{
		ServerTarget{ID: testUUID(1)},
		ServerNameTarget{Name: "lobby-1"},
		ServerGroupTarget{ID: testUUID(0x10)},
		ServerGroupNameTarget{Name: "lobby"},
		PersistentServerTarget{ID: testUUID(0x20)},
	}

	for _, target := range targets {
		_, err := resolver.Resolve(t.Context(), target)
		if !errors.Is(err, lookupErr) {
			t.Fatalf("Resolve(%#v) err = %v, want %v", target, err, lookupErr)
		}
	}
}
