package web

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	networkutil "controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/player"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type parseConnectTargetTest struct {
	name      string
	request   models.ConnectPlayerRequest
	want      player.ConnectTarget
	wantError string
}

func runParseConnectTargetTests(t *testing.T, tests []parseConnectTargetTest) {
	t.Helper()

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			target, err := parseConnectTarget(test.request)
			if test.wantError != "" {
				if err == nil {
					t.Fatalf("err = nil, want %q", test.wantError)
				}
				if err.Error() != test.wantError {
					t.Fatalf("err = %q, want %q", err.Error(), test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConnectTarget() error = %v", err)
			}
			if !reflect.DeepEqual(target, test.want) {
				t.Fatalf("target = %#v, want %#v", target, test.want)
			}
		})
	}
}

const connectTargetCountMessage = "Exactly one of server_id, server_name, server_group_id, server_group_name, " +
	"persistent_server_id must be specified"

func TestParseConnectTargetRequiresOneTarget(t *testing.T) {
	t.Parallel()

	serverID := "00000000-0000-0000-0000-0000000000c1"
	groupID := "00000000-0000-0000-0000-0000000000c2"
	persistentServerID := "00000000-0000-0000-0000-0000000000c3"
	groupName := "lobby"
	serverName := "lobby-1"
	runParseConnectTargetTests(t, []parseConnectTargetTest{
		{name: "no target", request: models.ConnectPlayerRequest{}, wantError: connectTargetCountMessage},
		{
			name:      "server ID and server name",
			request:   models.ConnectPlayerRequest{ServerID: &serverID, ServerName: &serverName},
			wantError: connectTargetCountMessage,
		},
		{
			name:      "server group ID and name",
			request:   models.ConnectPlayerRequest{ServerGroupID: &groupID, ServerGroupName: &groupName},
			wantError: connectTargetCountMessage,
		},
		{
			name:      "server ID and server group ID",
			request:   models.ConnectPlayerRequest{ServerID: &serverID, ServerGroupID: &groupID},
			wantError: connectTargetCountMessage,
		},
		{
			name: "all targets",
			request: models.ConnectPlayerRequest{
				ServerID:           &serverID,
				ServerName:         &serverName,
				ServerGroupID:      &groupID,
				ServerGroupName:    &groupName,
				PersistentServerID: &persistentServerID,
			},
			wantError: connectTargetCountMessage,
		},
	})
}

func TestParseConnectTargetRejectsUnknownSelectionMode(t *testing.T) {
	t.Parallel()

	serverID := "00000000-0000-0000-0000-0000000000c1"
	groupID := "00000000-0000-0000-0000-0000000000c2"
	wantError := "selection_mode must be one of RANDOM, MIN_PLAYERS, MAX_PLAYERS, FIRST"
	runParseConnectTargetTests(t, []parseConnectTargetTest{
		{
			name:      "for a group",
			request:   models.ConnectPlayerRequest{ServerGroupID: &groupID, SelectionMode: "least_players"},
			wantError: wantError,
		},
		{
			name:      "for a server",
			request:   models.ConnectPlayerRequest{ServerID: &serverID, SelectionMode: "least_players"},
			wantError: wantError,
		},
	})
}

func TestParseConnectTargetForServers(t *testing.T) {
	t.Parallel()

	serverID := "00000000-0000-0000-0000-0000000000c1"
	notUUID := "lobby-1"
	serverName := "lobby-1"
	empty := ""
	runParseConnectTargetTests(t, []parseConnectTargetTest{
		{
			name:    "server ID",
			request: models.ConnectPlayerRequest{ServerID: &serverID},
			want:    player.ServerTarget{ID: mustScanUUID(t, serverID)},
		},
		{
			name:    "server name",
			request: models.ConnectPlayerRequest{ServerName: &serverName},
			want:    player.ServerNameTarget{Name: serverName},
		},
		{
			name:      "empty server name",
			request:   models.ConnectPlayerRequest{ServerName: &empty},
			wantError: "server_name must not be empty",
		},
		{
			name:      "server name as server ID",
			request:   models.ConnectPlayerRequest{ServerID: &notUUID},
			wantError: "server_id must be a valid UUID",
		},
	})
}

func TestParseConnectTargetForServerGroups(t *testing.T) {
	t.Parallel()

	groupID := "00000000-0000-0000-0000-0000000000c2"
	groupName := "lobby"
	notUUID := "lobby"
	empty := ""
	minPlayers := playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS
	random := playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM
	runParseConnectTargetTests(t, []parseConnectTargetTest{
		{
			name:    "server group ID with selection mode",
			request: models.ConnectPlayerRequest{ServerGroupID: &groupID, SelectionMode: "min_players"},
			want:    player.ServerGroupTarget{ID: mustScanUUID(t, groupID), SelectionMode: minPlayers},
		},
		{
			name:    "server group ID defaults to random",
			request: models.ConnectPlayerRequest{ServerGroupID: &groupID},
			want:    player.ServerGroupTarget{ID: mustScanUUID(t, groupID), SelectionMode: random},
		},
		{
			name:    "server group name with selection mode",
			request: models.ConnectPlayerRequest{ServerGroupName: &groupName, SelectionMode: "MAX_PLAYERS"},
			want: player.ServerGroupNameTarget{
				Name:          groupName,
				SelectionMode: playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS,
			},
		},
		{
			name:      "empty server group name",
			request:   models.ConnectPlayerRequest{ServerGroupName: &empty},
			wantError: "server_group_name must not be empty",
		},
		{
			name:      "group name as server group ID",
			request:   models.ConnectPlayerRequest{ServerGroupID: &notUUID},
			wantError: "server_group_id must be a valid UUID",
		},
	})
}

func TestParseConnectTargetForPersistentServers(t *testing.T) {
	t.Parallel()

	persistentServerID := "00000000-0000-0000-0000-0000000000c3"
	notUUID := "survival"
	runParseConnectTargetTests(t, []parseConnectTargetTest{
		{
			name:    "persistent server ID",
			request: models.ConnectPlayerRequest{PersistentServerID: &persistentServerID},
			want:    player.PersistentServerTarget{ID: mustScanUUID(t, persistentServerID)},
		},
		{
			name:      "malformed persistent server ID",
			request:   models.ConnectPlayerRequest{PersistentServerID: &notUUID},
			wantError: "persistent_server_id must be a valid UUID",
		},
	})
}

type connectResolveErrorTest struct {
	name       string
	err        error
	wantStatus int
	wantError  string
}

func runConnectResolveErrorTests(t *testing.T, tests []connectResolveErrorTest) {
	t.Helper()

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			recorder := httptest.NewRecorder()
			respondWithConnectResolveError(recorder, test.err)
			assertPlayerErrorResponse(t, recorder, test.wantStatus, test.wantError)
		})
	}
}

func TestRespondWithConnectResolveError(t *testing.T) {
	t.Parallel()

	runConnectResolveErrorTests(t, []connectResolveErrorTest{
		{
			name:       "server",
			err:        fmt.Errorf("resolve: %w", player.ErrServerNotFound),
			wantStatus: http.StatusNotFound,
			wantError:  "Server not found",
		},
		{
			name:       "server group",
			err:        player.ErrServerGroupNotFound,
			wantStatus: http.StatusNotFound,
			wantError:  "Server group not found",
		},
		{
			name:       "persistent server",
			err:        player.ErrPersistentServerNotFound,
			wantStatus: http.StatusNotFound,
			wantError:  "Persistent server not found",
		},
		{
			name:       "ambiguous server name",
			err:        player.ErrAmbiguousServerName,
			wantStatus: http.StatusConflict,
			wantError:  "Ambiguous server name: a persistent server and a group server share it",
		},
		{
			name:       "lookup failure",
			err:        fmt.Errorf("get server: %w", pgx.ErrTxClosed),
			wantStatus: http.StatusInternalServerError,
			wantError:  "Failed to resolve connect target",
		},
	})
}

func TestBuildConnectPlayerResponse(t *testing.T) {
	t.Parallel()

	serverName := "lobby-1"
	tests := []struct {
		name    string
		outcome player.ConnectOutcome
		want    models.ConnectPlayerResponse
	}{
		{
			name:    "success names the server",
			outcome: player.ConnectOutcome{Result: playerv2.ConnectResult_CONNECT_RESULT_SUCCESS, ServerName: serverName},
			want: models.ConnectPlayerResponse{
				Success:    true,
				Result:     models.ConnectResultSuccess,
				PlayerID:   "player-id",
				ServerName: &serverName,
				Message:    "Player connected successfully",
			},
		},
		{
			name:    "already connected",
			outcome: player.ConnectOutcome{Result: playerv2.ConnectResult_CONNECT_RESULT_ALREADY_CONNECTED, ServerName: serverName},
			want: models.ConnectPlayerResponse{
				Result:     models.ConnectResultAlreadyConnected,
				PlayerID:   "player-id",
				ServerName: &serverName,
				Message:    "Player is already connected to this server",
			},
		},
		{
			name:    "proxy does not know the server",
			outcome: player.ConnectOutcome{Result: playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND, ServerName: serverName},
			want: models.ConnectPlayerResponse{
				Result:     models.ConnectResultServerNotFound,
				PlayerID:   "player-id",
				ServerName: &serverName,
				Message:    "Target server not found",
			},
		},
		{
			name:    "failed",
			outcome: player.ConnectOutcome{Result: playerv2.ConnectResult_CONNECT_RESULT_FAILED, ServerName: serverName},
			want: models.ConnectPlayerResponse{
				Result:     models.ConnectResultFailed,
				PlayerID:   "player-id",
				ServerName: &serverName,
				Message:    "Connection failed",
			},
		},
		{
			name:    "unspecified counts as failed",
			outcome: player.ConnectOutcome{Result: playerv2.ConnectResult_CONNECT_RESULT_UNSPECIFIED, ServerName: serverName},
			want: models.ConnectPlayerResponse{
				Result:     models.ConnectResultFailed,
				PlayerID:   "player-id",
				ServerName: &serverName,
				Message:    "Connection failed",
			},
		},
		{
			name:    "no server available omits the server name",
			outcome: player.ConnectOutcome{NoServerAvailable: true},
			want: models.ConnectPlayerResponse{
				Result:   models.ConnectResultNoServerAvailable,
				PlayerID: "player-id",
				Message:  "Target server not found",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			response := buildConnectPlayerResponse("player-id", test.outcome)
			if !reflect.DeepEqual(response, test.want) {
				t.Fatalf("response = %+v, want %+v", response, test.want)
			}
		})
	}
}

var (
	connectHandlerGroupID          = pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	connectHandlerGroup            = db.ServerGroup{ID: connectHandlerGroupID, Name: "lobby", Type: networkutil.ServerTypeServer}
	connectHandlerStartingServerID = pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	connectHandlerServer           = db.Server{
		ID:          connectHandlerStartingServerID,
		NumericalID: 1,
		State:       networkutil.ServerStateStarting,
	}
)

// connectHandlerDB serves a network whose only server is the starting server
// 1 of group "lobby", and whose only persistent server is named "lobby-1".
type connectHandlerDB struct {
	pgx.Tx
	t *testing.T
}

func (d connectHandlerDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	name := sqlcQueryName.FindStringSubmatch(query)[1]
	switch name {
	case "GetServerWithDetailsByNetwork":
		server := db.GetServerWithDetailsByNetworkRow{
			ID:              connectHandlerStartingServerID,
			NumericalID:     1,
			State:           networkutil.ServerStateStarting,
			ServerGroupName: pgtype.Text{String: "lobby", Valid: true},
			ServerGroupType: pgtype.Text{String: networkutil.ServerTypeServer, Valid: true},
		}
		return selectRowIf(slices.Contains(args, any(connectHandlerStartingServerID)), server)
	case "GetServerGroupByIDAndNetwork":
		return selectRowIf(slices.Contains(args, any(connectHandlerGroupID)), connectHandlerGroup)
	case "GetServerGroupByNetworkAndName":
		return selectRowIf(slices.Contains(args, any("lobby")), connectHandlerGroup)
	case "GetServerByGroupAndNumericalIDByNetwork":
		return selectRowIf(slices.Contains(args, any(int32(1))), connectHandlerServer)
	case "GetPersistentServerByName":
		persistentServer := db.PersistentServer{Name: "lobby-1", Type: networkutil.ServerTypeServer}
		return selectRowIf(slices.Contains(args, any("lobby-1")), persistentServer)
	default:
		d.t.Errorf("unexpected query row %s", name)
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}

func (d connectHandlerDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	name := sqlcQueryName.FindStringSubmatch(query)[1]
	if name != "GetServersForServerGroupByNetwork" {
		d.t.Errorf("unexpected query %s", name)
		return nil, fmt.Errorf("unexpected query %s", name)
	}
	return &reflectRows{values: []any{connectHandlerServer}}, nil
}

func (d connectHandlerDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	d.t.Error("unexpected exec")
	return pgconn.CommandTag{}, nil
}

// selectRowIf returns value as the row when found, or no rows.
func selectRowIf(found bool, value any) pgx.Row {
	if !found {
		return reflectRow{err: pgx.ErrNoRows}
	}
	return reflectRow{value: value}
}

func newConnectHandlerTestRequest(t *testing.T) *HTTPNetworkScopedRequest {
	t.Helper()

	scope, err := networkscope.NewFactory(connectHandlerDB{t: t}, nil).ForNetwork(testNetworkID)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	metricsBackend := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() { _ = metricsBackend.Close() })

	return &HTTPNetworkScopedRequest{
		networkID:     testNetworkID,
		scope:         scope,
		queries:       scope.Queries(),
		metricsStore:  cache.NewMetricsStore(metricsBackend, time.Minute),
		playerService: newOnlinePlayerService(t, testNetworkID, testPlayerID),
	}
}

func newOnlinePlayerService(t *testing.T, networkID string, playerID string) *player.Service {
	t.Helper()

	playerStore := cache.NewMemoryPlayerStore()
	onlinePlayer := cache.OnlinePlayerData{PlayerID: playerID, Name: "Steve"}
	err := playerStore.SetOnlinePlayer(t.Context(), networkID, playerID, onlinePlayer)
	if err != nil {
		t.Fatalf("set player online: %v", err)
	}
	return player.NewService(player.DatabaseDependencies{}, playerStore, nil)
}

func serveConnectPlayer(t *testing.T, scopedRequest *HTTPNetworkScopedRequest, body string) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	target := "/v0/players/connect?player_id=" + testPlayerID
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body))
	scopedRequest.handleConnectPlayer(recorder, request)
	return recorder
}

type handleConnectPlayerErrorTest struct {
	name       string
	body       string
	wantStatus int
	wantError  string
}

func runHandleConnectPlayerErrorTests(t *testing.T, tests []handleConnectPlayerErrorTest) {
	t.Helper()

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			recorder := serveConnectPlayer(t, newConnectHandlerTestRequest(t), test.body)
			assertPlayerErrorResponse(t, recorder, test.wantStatus, test.wantError)
		})
	}
}

func TestHandleConnectPlayerRejectsServers(t *testing.T) {
	t.Parallel()

	runHandleConnectPlayerErrorTests(t, []handleConnectPlayerErrorTest{
		{
			name:       "server name as server ID",
			body:       `{"server_id":"lobby-1"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "server_id must be a valid UUID",
		},
		{
			name:       "unknown server",
			body:       `{"server_id":"00000000-0000-0000-0000-0000000000ff"}`,
			wantStatus: http.StatusNotFound,
			wantError:  "Server not found",
		},
	})
}

func TestHandleConnectPlayerRejectsServerNames(t *testing.T) {
	t.Parallel()

	runHandleConnectPlayerErrorTests(t, []handleConnectPlayerErrorTest{
		{
			name:       "name of a persistent and a group server",
			body:       `{"server_name":"lobby-1"}`,
			wantStatus: http.StatusConflict,
			wantError:  "Ambiguous server name: a persistent server and a group server share it",
		},
		{
			name:       "unknown server name",
			body:       `{"server_name":"lobby-2"}`,
			wantStatus: http.StatusNotFound,
			wantError:  "Server not found",
		},
	})
}

func TestHandleConnectPlayerRejectsServerGroups(t *testing.T) {
	t.Parallel()

	runHandleConnectPlayerErrorTests(t, []handleConnectPlayerErrorTest{
		{
			name:       "group name as server group ID",
			body:       `{"server_group_id":"lobby"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "server_group_id must be a valid UUID",
		},
		{
			name:       "unknown server group",
			body:       `{"server_group_id":"00000000-0000-0000-0000-0000000000ff"}`,
			wantStatus: http.StatusNotFound,
			wantError:  "Server group not found",
		},
	})
}

func TestHandleConnectPlayerWithoutAvailableServer(t *testing.T) {
	t.Parallel()

	bodies := map[string]string{
		"starting server":                `{"server_id":"` + connectHandlerStartingServerID.String() + `"}`,
		"group whose server is starting": `{"server_group_id":"` + connectHandlerGroupID.String() + `"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			recorder := serveConnectPlayer(t, newConnectHandlerTestRequest(t), body)

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, http.StatusOK, recorder.Body.String())
			}
			var response models.ConnectPlayerResponse
			err := json.Unmarshal(recorder.Body.Bytes(), &response)
			if err != nil {
				t.Fatalf("decode response: %v", err)
			}
			want := models.ConnectPlayerResponse{
				Result:   models.ConnectResultNoServerAvailable,
				PlayerID: testPlayerID,
				Message:  "Target server not found",
			}
			if !reflect.DeepEqual(response, want) {
				t.Fatalf("response = %+v, want %+v", response, want)
			}
		})
	}
}
