//go:build integration

package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/player"
	"controller-v2/internal/testsupport"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	kickedPlayerName       = "Steve"
	kickedPlayerProxyName  = "proxy-1"
	kickedPlayerServerName = "lobby-1"
)

// The fake proxy's answer to a kick request.
const (
	proxyConfirmsKick = true
	proxyRefusesKick  = false
)

// A kick the proxy carries out publishes a kick event that names the server
// the player was on and describes their session, although the kick can end
// their presence before the controller hears back.
func TestKickPlayerPublishesKickEventWithServerName(t *testing.T) {
	withKickedPlayer(t, proxyConfirmsKick, func(fixture kickFixture) {
		recorder := serveKickPlayer(t, fixture.scoped, `{"reason":"Bye"}`)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

		event := nextKickEvent(t, fixture.kickEvents)
		require.Equal(t, testPlayerID, event.GetPlayerId())
		require.Equal(t, kickedPlayerServerName, event.GetServerName())
		require.Equal(t, kickedPlayerServerName, event.GetConfig().GetConnectedServerName())
		require.Equal(t, kickedPlayerName, event.GetConfig().GetName())
		require.Equal(t, kickedPlayerProxyName, event.GetConfig().GetConnectedProxyName())
		require.Equal(t, fixture.sessionID, event.GetConfig().GetSessionId())
		require.JSONEq(t, `{"text":"Bye"}`, event.GetKickReason().GetJson())
	})
}

// A kick whose player lookup fails still goes to the proxy, and the proxy's
// confirmation publishes a kick event without the player's details.
func TestKickPlayerPublishesKickEventWithoutPlayerWhenLookupFails(t *testing.T) {
	withKickedPlayer(t, proxyConfirmsKick, func(fixture kickFixture) {
		fixture.failPlayerLookups()

		recorder := serveKickPlayer(t, fixture.scoped, `{"reason":"Bye"}`)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

		event := nextKickEvent(t, fixture.kickEvents)
		require.Equal(t, testPlayerID, event.GetPlayerId())
		require.Empty(t, event.GetServerName())
		require.Nil(t, event.GetConfig())
		require.JSONEq(t, `{"text":"Bye"}`, event.GetKickReason().GetJson())
	})
}

// A kick the proxy refuses publishes no kick event.
func TestKickPlayerPublishesNoEventWhenProxyRefuses(t *testing.T) {
	withKickedPlayer(t, proxyRefusesKick, func(fixture kickFixture) {
		recorder := serveKickPlayer(t, fixture.scoped, `{}`)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

		message, err := fixture.kickEvents.NextMsg(200 * time.Millisecond)
		if err == nil {
			t.Fatalf("unexpected event on %s", message.Subject)
		}
		require.ErrorIs(t, err, natsgo.ErrTimeout)
	})
}

// kickFixture is testPlayerID logged in on kickedPlayerServerName, with a fake
// proxy that answers their kick requests.
type kickFixture struct {
	// scoped is the request to kick the player through.
	scoped     *HTTPNetworkScopedRequest
	sessionID  string
	kickEvents *natsgo.Subscription

	dependencies player.DatabaseDependencies
	playerCache  cache.PlayerStore
}

// failPlayerLookups makes the kick handler's player lookups fail. The player
// stays online, and the fake proxy still disconnects them.
func (f kickFixture) failPlayerLookups() {
	dependencies := f.dependencies
	dependencies.Lookup = wrappedErrorPlayerLookup{err: errors.New("database unavailable")}
	f.scoped.playerService = player.NewService(dependencies, f.playerCache, nil)
}

// withKickedPlayer logs testPlayerID in on kickedPlayerServerName, lets a fake
// proxy answer their kick requests with kickSucceeds, and runs fn with them.
func withKickedPlayer(t *testing.T, kickSucceeds bool, fn func(fixture kickFixture)) {
	t.Helper()
	withServerAuditFixture(t, "", func(database testsupport.DBTX, _ patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
		natsManager := natspkg.NewConnectionManager(webIntegrationEnvironment.NATS())
		scoped.natsManager = natsManager
		scoped.publisher = events.NewEventPublisher(natsManager, nil, nil)
		dependencies := databasePlayerDependencies(database)
		playerCache := cache.NewMemoryPlayerStore()
		scoped.playerService = player.NewService(dependencies, playerCache, nil)

		login := player.LoginParams{
			NetworkID:           scoped.networkID,
			PlayerID:            testPlayerID,
			Name:                kickedPlayerName,
			ConnectedProxyName:  kickedPlayerProxyName,
			ConnectedServerName: kickedPlayerServerName,
		}
		loginResult, err := scoped.playerService.Login(t.Context(), login)
		require.NoError(t, err)
		// Inside the fixture's transaction the database clock that ends the
		// session does not advance, so start the session before it.
		_, err = database.Exec(t.Context(), `UPDATE player_sessions SET login_time = NOW() - INTERVAL '1 minute' WHERE player_id = $1`, testPlayerID)
		require.NoError(t, err)
		subscribeFakeKickProxy(t, scoped.networkID, testPlayerID, scoped.playerService, kickSucceeds)
		kickEvents := subscribeKickEvents(t, scoped.networkID)

		fn(kickFixture{
			scoped:       scoped,
			sessionID:    loginResult.SessionID,
			kickEvents:   kickEvents,
			dependencies: dependencies,
			playerCache:  playerCache,
		})
	})
}

func databasePlayerDependencies(database testsupport.DBTX) player.DatabaseDependencies {
	queries := db.New(database)
	return player.DatabaseDependencies{
		ProfileHistory:   queries,
		Registration:     queries,
		Lookup:           queries,
		Counts:           queries,
		Lists:            queries,
		ClientSettings:   queries,
		SessionHistory:   queries,
		ActiveSessions:   queries,
		SessionLifecycle: queries,
		PropertyReader:   queries,
		PropertyWriter:   queries,
		Stats:            queries,
		Transactions:     database,
	}
}

// subscribeFakeKickProxy answers the player's kick requests with succeeds. A
// proxy answers a kick and reports the disconnect separately, so the report can
// reach the controller first. This fake takes that case: a kick it carries out
// disconnects the player before it answers.
func subscribeFakeKickProxy(t *testing.T, networkID, playerID string, playerService *player.Service, succeeds bool) {
	t.Helper()
	connection := webIntegrationEnvironment.NATS()
	subject := networkID + ".player." + playerID + ".kick"
	subscription, err := connection.Subscribe(subject, func(msg *natsgo.Msg) {
		if succeeds {
			disconnect := player.DisconnectParams{NetworkID: networkID, PlayerID: playerID}
			_, disconnectErr := playerService.Disconnect(t.Context(), disconnect)
			if disconnectErr != nil {
				t.Errorf("disconnect kicked player: %v", disconnectErr)
			}
		}
		response := &playerv2.KickPlayerResponse{Success: succeeds}
		responseData, marshalErr := proto.Marshal(response)
		if marshalErr != nil {
			t.Errorf("marshal kick response: %v", marshalErr)
			return
		}
		respondErr := msg.Respond(responseData)
		if respondErr != nil {
			t.Errorf("respond to kick request: %v", respondErr)
		}
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = subscription.Unsubscribe() })
	require.NoError(t, connection.Flush())
}

func subscribeKickEvents(t *testing.T, networkID string) *natsgo.Subscription {
	t.Helper()
	connection := webIntegrationEnvironment.NATS()
	subscription, err := connection.SubscribeSync(networkID + ".event.player.kick")
	require.NoError(t, err)
	t.Cleanup(func() { _ = subscription.Unsubscribe() })
	require.NoError(t, connection.Flush())
	return subscription
}

func nextKickEvent(t *testing.T, kickEvents *natsgo.Subscription) *playerv2.PlayerKickEvent {
	t.Helper()
	message, err := kickEvents.NextMsg(2 * time.Second)
	require.NoError(t, err, "waiting for the kick event")
	event := &playerv2.PlayerKickEvent{}
	require.NoError(t, proto.Unmarshal(message.Data, event))
	return event
}

func serveKickPlayer(t *testing.T, scoped *HTTPNetworkScopedRequest, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	target := "/v0/players/kick?player_id=" + testPlayerID
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body))
	scoped.handleKickPlayer(recorder, request)
	return recorder
}
