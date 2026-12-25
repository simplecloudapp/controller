//go:build integration

package player

import (
	"context"
	"testing"

	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	"controller-v2/internal/testsupport"
	"controller-v2/internal/wideevent"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// The switch request carries the name the proxy registered the server under,
// so its log entry names it new_server_name and leaves server_id to server IDs.
func TestServerSwitchRequestLogsNewServerName(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	requestLog := wideevent.New("test")
	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		if _, err := seedActiveSession(t.Context(), database, networkID, playerID); err != nil {
			return err
		}
		playerStore := cache.NewMemoryPlayerStore()
		onlinePresence := cache.OnlinePlayerData{PlayerID: playerID, Name: "Alex", ConnectedProxyName: "proxy-1"}
		if err := playerStore.SetOnlinePlayer(t.Context(), networkID, playerID, onlinePresence); err != nil {
			return err
		}
		service := newTestPlayerService(database, playerStore, nil)
		publisherWithoutNATS := events.NewEventPublisher(nil, nil, nil)
		scope := &playerNatsScopedRequest{networkID: networkID, playerService: service, publisher: publisherWithoutNATS}
		handleWithLog := func(ctx context.Context, msg *natsgo.Msg) error {
			return scope.handleServerSwitch(wideevent.WithEvent(ctx, requestLog), msg)
		}

		request := &playerv2.PlayerServerSwitchRequest{PlayerId: playerID, NewServerName: "lobby-1"}
		data, err := proto.Marshal(request)
		if err != nil {
			return err
		}
		_, handleErr := requestHandlerResponse(t, playerIntegrationEnvironment.NATS(), handleWithLog, data)
		return handleErr
	})
	if err != nil {
		t.Fatal(err)
	}

	loggedFields := map[string]string{}
	for _, field := range requestLog.ToFields() {
		loggedFields[field.Key] = field.String
	}
	if got := loggedFields["new_server_name"]; got != "lobby-1" {
		t.Errorf("new_server_name = %q, want %q", got, "lobby-1")
	}
	if got, logged := loggedFields["server_id"]; logged {
		t.Errorf("server_id = %q, want no server_id for a server name", got)
	}
}
