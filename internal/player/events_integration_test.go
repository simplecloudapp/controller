//go:build integration

package player

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/testsupport"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// endedSessionSeconds is how long the test's sessions last. The session's
// login time is moved back by it, because inside the test's transaction the
// database clock that ends the session does not advance.
const endedSessionSeconds = 90

// A player's events on a network carry the session, the first-login and
// name-change flags, the stored client settings, the session length and the
// profile a rename replaced.
func TestPlayerEventsCarrySessionAndProfileDetails(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	playerEvents := subscribePlayerEvents(t, networkID)

	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'player-events')`, networkID)
		require.NoError(t, err)
		natsManager := natspkg.NewConnectionManager(playerIntegrationEnvironment.NATS())
		publisher := events.NewEventPublisher(natsManager, nil, nil)
		service := newTransactionalPlayerService(database, cache.NewMemoryPlayerStore(), publisher)

		firstLogin, err := service.Login(t.Context(), LoginParams{
			NetworkID: networkID, PlayerID: playerID, Name: "Alex",
			ConnectedProxyName: "proxy-1", ConnectedServerName: "lobby-1",
		})
		require.NoError(t, err)
		firstLoginEvent := &playerv2.PlayerLoginEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "login", firstLoginEvent)
		require.Equal(t, firstLogin.SessionID, firstLoginEvent.GetSessionId())
		require.True(t, firstLoginEvent.GetIsNewPlayer(), "first login on the network")
		require.False(t, firstLoginEvent.GetNameChanged(), "first login has no earlier name")

		reportedSettings := cache.ClientSettings{
			ChatMode:     "HIDDEN",
			Locale:       "de_DE",
			MainHand:     "LEFT",
			ViewDistance: acceptedViewDistance,
			SkinParts:    []string{"CAPE"},
		}
		require.NoError(t, service.UpdateClientSettings(t.Context(), networkID, playerID, reportedSettings))
		settingsEvent := &playerv2.PlayerClientSettingsUpdatedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "client-settings-updated", settingsEvent)
		require.Equal(t, firstLogin.SessionID, settingsEvent.GetSessionId())
		settings := settingsEvent.GetSettings()
		require.Equal(t, playerv2.ChatMode_CHAT_MODE_HIDDEN, settings.GetChatMode())
		require.Equal(t, playerv2.MainHand_MAIN_HAND_LEFT, settings.GetMainHand())
		require.Equal(t, "de_DE", settings.GetLocale())
		require.Equal(t, []string{"CAPE"}, settings.GetSkinParts())

		require.NoError(t, service.UpdatePlayerProperties(t.Context(), networkID, playerID, map[string]string{"rank": "admin"}))
		receivePlayerEvent(t, playerEvents, networkID, "properties-updated", &playerv2.PlayerPropertiesUpdatedEvent{})

		loginConfig := firstLoginEvent.GetConfig()
		require.NotZero(t, loginConfig.GetFirstSeen())
		require.NotZero(t, loginConfig.GetLastSeen())
		switchPlayerAndCheckEvent(t, service, playerEvents, firstLoginEvent)

		moveSessionStartBack(t.Context(), t, database, firstLogin.SessionID)
		_, err = service.Disconnect(t.Context(), DisconnectParams{NetworkID: networkID, PlayerID: playerID})
		require.NoError(t, err)
		disconnectEvent := &playerv2.PlayerDisconnectEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "disconnect", disconnectEvent)
		require.EqualValues(t, endedSessionSeconds, disconnectEvent.GetSessionDurationSeconds())
		disconnectConfig := disconnectEvent.GetConfig()
		require.Nil(t, disconnectConfig.GetConnection())
		require.Equal(t, "game-2", disconnectConfig.GetConnectedServerName())
		require.Equal(t, "proxy-1", disconnectConfig.GetConnectedProxyName())
		require.Equal(t, firstLogin.SessionID, disconnectConfig.GetSessionId())
		require.Equal(t, loginConfig.GetFirstSeen(), disconnectConfig.GetFirstSeen())
		require.NotZero(t, disconnectConfig.GetLastSeen())
		require.Equal(t, map[string]string{"rank": "admin"}, disconnectConfig.GetProperties())
		require.EqualValues(t, endedSessionSeconds, disconnectConfig.GetOnlineTimeSeconds())

		renamedLogin, err := service.Login(t.Context(), LoginParams{NetworkID: networkID, PlayerID: playerID, Name: "Steve"})
		require.NoError(t, err)
		renamedLoginEvent := &playerv2.PlayerLoginEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "login", renamedLoginEvent)
		require.Equal(t, renamedLogin.SessionID, renamedLoginEvent.GetSessionId())
		require.False(t, renamedLoginEvent.GetIsNewPlayer(), "second login on the network")
		require.True(t, renamedLoginEvent.GetNameChanged(), "login under a new name")
		profileEvent := &playerv2.PlayerProfileChangedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "profile-changed", profileEvent)
		require.Equal(t, "Alex", profileEvent.GetOldProfile().GetName())
		require.Equal(t, "Steve", profileEvent.GetNewProfile().GetName())
		return nil
	})
	require.NoError(t, err)

	requireNoFurtherPlayerEvent(t, playerEvents)
}

func switchPlayerAndCheckEvent(t *testing.T, service *Service, playerEvents *natsgo.Subscription, login *playerv2.PlayerLoginEvent) {
	t.Helper()
	networkID := login.GetNetworkId()
	loginConfig := login.GetConfig()
	playerID := login.GetPlayerId()
	scope := &playerNatsScopedRequest{networkID: networkID, playerService: service, publisher: service.publisher}
	request := &playerv2.PlayerServerSwitchRequest{PlayerId: playerID, NewServerName: "game-2"}
	data, err := proto.Marshal(request)
	require.NoError(t, err)
	_, err = requestHandlerResponse(t, playerIntegrationEnvironment.NATS(), scope.handleServerSwitch, data)
	require.NoError(t, err)

	switched := &playerv2.PlayerServerSwitchEvent{}
	receivePlayerEvent(t, playerEvents, networkID, "server-switch", switched)
	require.Equal(t, "lobby-1", switched.GetPreviousServerName())
	switchConfig := switched.GetConfig()
	require.True(t, switchConfig.GetConnection().GetOnline())
	require.Equal(t, "game-2", switchConfig.GetConnectedServerName())
	require.Equal(t, "proxy-1", switchConfig.GetConnectedProxyName())
	require.Equal(t, loginConfig.GetSessionId(), switchConfig.GetSessionId())
	require.Equal(t, map[string]string{"rank": "admin"}, switchConfig.GetProperties())
	require.Equal(t, loginConfig.GetFirstSeen(), switchConfig.GetFirstSeen())
	require.Equal(t, loginConfig.GetLastSeen(), switchConfig.GetLastSeen())
}

// A presence a proxy reports for a player the controller has no session for
// publishes the same login details as a login does.
func TestRecoveredPresencePublishesLoginFlagsAndProfileChange(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	playerEvents := subscribePlayerEvents(t, networkID)

	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'recovered-presence')`, networkID)
		require.NoError(t, err)
		natsManager := natspkg.NewConnectionManager(playerIntegrationEnvironment.NATS())
		publisher := events.NewEventPublisher(natsManager, nil, nil)
		service := newTransactionalPlayerService(database, cache.NewMemoryPlayerStore(), publisher)

		firstPresence := reportedPresence(playerID, "Alex")
		_, err = service.ReconcileOnlinePlayer(t.Context(), networkID, firstPresence)
		require.NoError(t, err)
		firstLoginEvent := &playerv2.PlayerLoginEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "login", firstLoginEvent)
		require.Equal(t, firstPresence.SessionID, firstLoginEvent.GetSessionId())
		require.True(t, firstLoginEvent.GetIsNewPlayer(), "first presence on the network")
		require.False(t, firstLoginEvent.GetNameChanged(), "first presence has no earlier name")

		_, err = service.Disconnect(t.Context(), DisconnectParams{NetworkID: networkID, PlayerID: playerID})
		require.NoError(t, err)
		receivePlayerEvent(t, playerEvents, networkID, "disconnect", &playerv2.PlayerDisconnectEvent{})

		renamedPresence := reportedPresence(playerID, "Steve")
		_, err = service.ReconcileOnlinePlayer(t.Context(), networkID, renamedPresence)
		require.NoError(t, err)
		renamedLoginEvent := &playerv2.PlayerLoginEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "login", renamedLoginEvent)
		require.Equal(t, renamedPresence.SessionID, renamedLoginEvent.GetSessionId())
		require.False(t, renamedLoginEvent.GetIsNewPlayer(), "second presence on the network")
		require.True(t, renamedLoginEvent.GetNameChanged(), "presence under a new name")
		profileEvent := &playerv2.PlayerProfileChangedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "profile-changed", profileEvent)
		require.Equal(t, "Alex", profileEvent.GetOldProfile().GetName())
		require.Equal(t, "Steve", profileEvent.GetNewProfile().GetName())
		return nil
	})
	require.NoError(t, err)

	requireNoFurtherPlayerEvent(t, playerEvents)
}

func TestPropertyWritesPublishOldAndNewPropertiesOnlyOnChange(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	playerEvents := subscribePlayerEvents(t, networkID)

	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'property-events')`, networkID)
		require.NoError(t, err)
		natsManager := natspkg.NewConnectionManager(playerIntegrationEnvironment.NATS())
		publisher := events.NewEventPublisher(natsManager, nil, nil)
		service := newTestPlayerService(database, cache.NewMemoryPlayerStore(), publisher)

		_, err = service.Login(t.Context(), LoginParams{NetworkID: networkID, PlayerID: playerID, Name: "Alex"})
		require.NoError(t, err)
		receivePlayerEvent(t, playerEvents, networkID, "login", &playerv2.PlayerLoginEvent{})

		require.NoError(t, service.UpdatePlayerProperties(t.Context(), networkID, playerID, map[string]string{"rank": "member", "team": "red"}))
		replaced := &playerv2.PlayerPropertiesUpdatedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "properties-updated", replaced)
		require.Empty(t, replaced.GetOldProperties())
		require.Equal(t, map[string]string{"rank": "member", "team": "red"}, replaced.GetProperties())
		config := replaced.GetConfig()
		require.Equal(t, "Alex", config.GetName())
		require.Equal(t, playerID, config.GetUniqueId())
		require.NotZero(t, config.GetFirstSeen())
		require.NotZero(t, config.GetLastSeen())
		require.Equal(t, replaced.GetProperties(), config.GetProperties())
		require.True(t, config.GetConnection().GetOnline())

		require.NoError(t, service.PatchPlayerProperties(t.Context(), networkID, playerID, map[string]string{"rank": "admin"}))
		merged := &playerv2.PlayerPropertiesUpdatedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "properties-updated", merged)
		require.Equal(t, map[string]string{"rank": "member", "team": "red"}, merged.GetOldProperties())
		require.Equal(t, map[string]string{"rank": "admin", "team": "red"}, merged.GetProperties())

		require.NoError(t, service.DeletePlayerProperties(t.Context(), networkID, playerID, []string{"team"}))
		deleted := &playerv2.PlayerPropertiesUpdatedEvent{}
		receivePlayerEvent(t, playerEvents, networkID, "properties-updated", deleted)
		require.Equal(t, map[string]string{"rank": "admin", "team": "red"}, deleted.GetOldProperties())
		require.Equal(t, map[string]string{"rank": "admin"}, deleted.GetProperties())

		require.NoError(t, service.UpdatePlayerProperties(t.Context(), networkID, playerID, deleted.GetProperties()))
		require.NoError(t, service.DeletePlayerProperties(t.Context(), networkID, playerID, []string{"missing"}))
		require.NoError(t, service.PatchPlayerProperties(t.Context(), networkID, playerID, map[string]string{"rank": "admin"}))
		return nil
	})
	require.NoError(t, err)

	requireNoFurtherPlayerEvent(t, playerEvents)
}

func TestOfflinePlayerEventKeepsWrittenPropertiesAfterAnotherUpdate(t *testing.T) {
	networkID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	playerID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	playerEvents := subscribePlayerEvents(t, networkID.String())
	manager := natspkg.NewConnectionManager(playerIntegrationEnvironment.NATS())
	publisher := events.NewEventPublisher(manager, nil, nil)

	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		ctx := t.Context()
		seedOfflinePlayer(t, database, networkID.String(), playerID.String())
		service := newTestPlayerService(database, cache.NewMemoryPlayerStore(), publisher)
		write := db.UpdateNetworkPlayerPropertiesParams{
			NetworkID:  networkID,
			PlayerID:   playerID,
			Properties: []byte(`{"rank":"member"}`),
		}
		first, err := service.database.PropertyWriter.UpdateNetworkPlayerProperties(ctx, write)
		require.NoError(t, err)
		write.Properties = []byte(`{"rank":"admin"}`)
		_, err = service.database.PropertyWriter.UpdateNetworkPlayerProperties(ctx, write)
		require.NoError(t, err)
		service.publishPropertiesUpdatedEvent(ctx, first.NetworkPlayer, first.OldProperties)
		event := &playerv2.PlayerPropertiesUpdatedEvent{}
		receivePlayerEvent(t, playerEvents, networkID.String(), "properties-updated", event)
		config := event.GetConfig()
		require.Equal(t, map[string]string{"rank": "member"}, event.GetProperties())
		require.Equal(t, event.GetProperties(), config.GetProperties())
		require.NotNil(t, config.GetConnection())
		require.False(t, config.GetConnection().GetOnline())
		return nil
	})
	require.NoError(t, err)
}

func seedOfflinePlayer(t *testing.T, database testsupport.DBTX, networkID, playerID string) {
	t.Helper()
	ctx := t.Context()
	_, err := database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'offline-player')`, networkID)
	require.NoError(t, err)
	service := newTransactionalPlayerService(database, cache.NewMemoryPlayerStore(), nil)
	session, err := service.Login(ctx, LoginParams{NetworkID: networkID, PlayerID: playerID, Name: "Alex"})
	require.NoError(t, err)
	moveSessionStartBack(ctx, t, database, session.SessionID)
	_, err = service.Disconnect(ctx, DisconnectParams{NetworkID: networkID, PlayerID: playerID})
	require.NoError(t, err)
}

// reportedPresence is a proxy's report of a player that logged in a minute ago.
// The minute keeps the login before the database clock that ends the session,
// which does not advance inside the test's transaction.
func reportedPresence(playerID, name string) cache.OnlinePlayerData {
	return cache.OnlinePlayerData{
		PlayerID:            playerID,
		Name:                name,
		ConnectedProxyName:  "proxy-1",
		ConnectedServerName: "lobby-1",
		LoginTimestamp:      time.Now().Add(-time.Minute),
		SessionID:           uuid.NewString(),
	}
}

func subscribePlayerEvents(t *testing.T, networkID string) *natsgo.Subscription {
	t.Helper()
	connection := playerIntegrationEnvironment.NATS()
	subscription, err := connection.SubscribeSync(networkID + ".event.player.>")
	require.NoError(t, err)
	t.Cleanup(func() { _ = subscription.Unsubscribe() })
	require.NoError(t, connection.Flush())
	return subscription
}

// receivePlayerEvent requires the next player event to be action and decodes it
// into event. Taking events strictly in order also shows that no other event,
// such as a profile change on a first login, came in between.
func receivePlayerEvent(t *testing.T, subscription *natsgo.Subscription, networkID, action string, event proto.Message) {
	t.Helper()
	message, err := subscription.NextMsg(2 * time.Second)
	require.NoError(t, err, "waiting for the %s event", action)
	require.Equal(t, networkID+".event.player."+action, message.Subject)
	require.NoError(t, proto.Unmarshal(message.Data, event))
}

func requireNoFurtherPlayerEvent(t *testing.T, subscription *natsgo.Subscription) {
	t.Helper()
	message, err := subscription.NextMsg(200 * time.Millisecond)
	if err == nil {
		t.Fatalf("unexpected event on %s", message.Subject)
	}
	require.ErrorIs(t, err, natsgo.ErrTimeout)
}

func moveSessionStartBack(ctx context.Context, t *testing.T, database testsupport.DBTX, sessionID string) {
	t.Helper()
	_, err := database.Exec(
		ctx,
		`UPDATE player_sessions SET login_time = NOW() - make_interval(secs => $2) WHERE id = $1`,
		sessionID,
		endedSessionSeconds,
	)
	require.NoError(t, err)
}
