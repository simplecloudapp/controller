//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"controller-v2/internal/models"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/testsupport"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// subscribeFakeProxy answers the player's connect requests with result, as
// the proxy holding the player would, and passes on each request it got.
func subscribeFakeProxy(
	t *testing.T,
	networkID string,
	playerID string,
	result playerv2.ConnectResult,
) <-chan *playerv2.ConnectPlayerRequest {
	t.Helper()

	connection := webIntegrationEnvironment.NATS()
	received := make(chan *playerv2.ConnectPlayerRequest, 4)
	subject := networkID + ".player." + playerID + ".connect"
	subscription, err := connection.Subscribe(subject, func(msg *natsgo.Msg) {
		var request playerv2.ConnectPlayerRequest
		unmarshalErr := proto.Unmarshal(msg.Data, &request)
		if unmarshalErr != nil {
			t.Errorf("unmarshal connect request: %v", unmarshalErr)
			return
		}
		received <- &request

		response := &playerv2.ConnectPlayerResponse{Result: result}
		responseData, marshalErr := proto.Marshal(response)
		if marshalErr != nil {
			t.Errorf("marshal connect response: %v", marshalErr)
			return
		}
		respondErr := msg.Respond(responseData)
		if respondErr != nil {
			t.Errorf("respond to connect request: %v", respondErr)
		}
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = subscription.Unsubscribe() })
	require.NoError(t, connection.Flush())
	return received
}

func TestConnectPlayerSendsTheProxyOnlyTheServerID(t *testing.T) {
	withServerAuditFixture(t, "", func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
		scoped.natsManager = natspkg.NewConnectionManager(webIntegrationEnvironment.NATS())
		scoped.playerService = newOnlinePlayerService(t, scoped.networkID, testPlayerID)
		received := subscribeFakeProxy(t, scoped.networkID, testPlayerID, playerv2.ConnectResult_CONNECT_RESULT_SUCCESS)

		body := `{"server_id":"` + fixture.serverID.String() + `"}`
		recorder := serveConnectPlayer(t, scoped, body)

		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var response models.ConnectPlayerResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success, "connect must succeed: %+v", response)
		require.Equal(t, models.ConnectResultSuccess, response.Result)
		require.NotNil(t, response.ServerName)
		require.Equal(t, serverAuditIntegrationName, *response.ServerName)

		select {
		case request := <-received:
			wantRequest := &playerv2.ConnectPlayerRequest{PlayerId: testPlayerID, ServerId: fixture.serverID.String()}
			require.True(t, proto.Equal(wantRequest, request), "request = %v, want only the server ID", request)
		case <-time.After(time.Second):
			t.Fatal("the proxy got no connect request")
		}
	})
}
