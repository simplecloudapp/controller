//go:build integration

package player

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/testsupport"
	"controller-v2/internal/wideevent"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// acceptedViewDistance lies in the 2 to 32 that player_client_settings accepts.
// The proto default, 0, would fail the update for a reason this test is not about.
const acceptedViewDistance = 12

var playerIntegrationEnvironment *testsupport.Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var err error
	playerIntegrationEnvironment, err = testsupport.Start(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start integration environment: %v\n", err)
		os.Exit(1)
	}

	exitCode := m.Run()
	if err := playerIntegrationEnvironment.Close(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "close integration environment: %v\n", err)
		exitCode = 1
	}
	os.Exit(exitCode)
}

// Every chat mode and main hand a proxy can report goes through the NATS
// handler into the table and reads back under its stored name.
func TestReportedClientSettingsAreStored(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		sessionID, err := seedActiveSession(t.Context(), database, networkID, playerID)
		if err != nil {
			return err
		}
		service := newTestPlayerService(database, cache.NewMemoryPlayerStore(), nil)
		scope := &playerNatsScopedRequest{networkID: networkID, playerService: service}

		for chatModeValue := range playerv2.ChatMode_name {
			for mainHandValue := range playerv2.MainHand_name {
				reported := &playerv2.PlayerClientSettings{
					ChatMode:     playerv2.ChatMode(chatModeValue),
					MainHand:     playerv2.MainHand(mainHandValue),
					ViewDistance: acceptedViewDistance,
				}
				if err := assertReportedSettingsStored(t, scope, sessionID, playerID, reported); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertReportedSettingsStored(
	t *testing.T,
	scope *playerNatsScopedRequest,
	sessionID, playerID string,
	reported *playerv2.PlayerClientSettings,
) error {
	t.Helper()
	label := fmt.Sprintf("%s, %s", reported.GetChatMode(), reported.GetMainHand())
	request := &playerv2.UpdateClientSettingsRequest{SessionId: sessionID, Settings: reported}
	data, err := proto.Marshal(request)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", label, err)
	}

	responseData, handleErr := requestHandlerResponse(t, playerIntegrationEnvironment.NATS(), scope.handleClientSettings, data)
	if handleErr != nil {
		return fmt.Errorf("handle %s: %w", label, handleErr)
	}
	var response playerv2.UpdateClientSettingsResponse
	if err := proto.Unmarshal(responseData, &response); err != nil {
		return fmt.Errorf("decode response to %s: %w", label, err)
	}
	if !response.GetSuccess() {
		return fmt.Errorf("%s: handler answered success = false", label)
	}

	readBack, err := scope.playerService.GetClientSettings(t.Context(), scope.networkID, playerID)
	if err != nil {
		return fmt.Errorf("read %s: %w", label, err)
	}
	wantChatMode := toStoredChatMode(reported.GetChatMode())
	wantMainHand := toStoredMainHand(reported.GetMainHand())
	if readBack.ChatMode != wantChatMode {
		t.Errorf("%s: read back ChatMode %q, want %q", label, readBack.ChatMode, wantChatMode)
	}
	if readBack.MainHand != wantMainHand {
		t.Errorf("%s: read back MainHand %q, want %q", label, readBack.MainHand, wantMainHand)
	}
	return nil
}

func seedActiveSession(ctx context.Context, database testsupport.DBTX, networkID, playerID string) (string, error) {
	if _, err := database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'client-settings')`, networkID); err != nil {
		return "", fmt.Errorf("seed network: %w", err)
	}
	if _, err := database.Exec(ctx, `INSERT INTO global_players (id) VALUES ($1)`, playerID); err != nil {
		return "", fmt.Errorf("seed player: %w", err)
	}
	var sessionID string
	row := database.QueryRow(ctx, `INSERT INTO player_sessions (network_id, player_id) VALUES ($1, $2) RETURNING id::text`, networkID, playerID)
	if err := row.Scan(&sessionID); err != nil {
		return "", fmt.Errorf("seed session: %w", err)
	}
	return sessionID, nil
}

// A client can report a view distance above the 32 and a locale longer than
// the 10 characters that player_client_settings accepts. The report is still
// stored, with both as unknown, instead of losing every other setting in it.
func TestReportedSettingsTheTableCannotHoldAreStoredAsUnknown(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		sessionID, err := seedActiveSession(t.Context(), database, networkID, playerID)
		if err != nil {
			return err
		}
		service := newTestPlayerService(database, cache.NewMemoryPlayerStore(), nil)
		scope := &playerNatsScopedRequest{networkID: networkID, playerService: service}
		requestLog := wideevent.New("test")
		handleWithLog := func(ctx context.Context, msg *natsgo.Msg) error {
			return scope.handleClientSettings(wideevent.WithEvent(ctx, requestLog), msg)
		}
		reported := &playerv2.PlayerClientSettings{
			ChatMode:     playerv2.ChatMode_CHAT_MODE_HIDDEN,
			Locale:       "en_US_POSIX_X",
			MainHand:     playerv2.MainHand_MAIN_HAND_LEFT,
			ViewDistance: 48,
		}
		request := &playerv2.UpdateClientSettingsRequest{SessionId: sessionID, Settings: reported}
		data, err := proto.Marshal(request)
		if err != nil {
			return err
		}

		responseData, handleErr := requestHandlerResponse(t, playerIntegrationEnvironment.NATS(), handleWithLog, data)
		if handleErr != nil {
			return fmt.Errorf("handle settings with view distance 48 and a 13-character locale: %w", handleErr)
		}
		var response playerv2.UpdateClientSettingsResponse
		if err := proto.Unmarshal(responseData, &response); err != nil {
			return err
		}
		if !response.GetSuccess() {
			return fmt.Errorf("handler answered success = false")
		}

		stored, err := service.GetClientSettings(t.Context(), networkID, playerID)
		if err != nil {
			return err
		}
		if stored.ViewDistance != 0 {
			t.Errorf("stored ViewDistance = %d, want 0 for unknown", stored.ViewDistance)
		}
		if stored.Locale != "" {
			t.Errorf("stored Locale = %q, want empty for unknown", stored.Locale)
		}
		if stored.ChatMode != "HIDDEN" {
			t.Errorf("stored ChatMode = %q, want HIDDEN", stored.ChatMode)
		}
		if stored.MainHand != "LEFT" {
			t.Errorf("stored MainHand = %q, want LEFT", stored.MainHand)
		}
		loggedViewDistance := loggedIntegerField(requestLog, "reported_view_distance")
		if loggedViewDistance != 48 {
			t.Errorf("logged reported_view_distance = %d, want 48", loggedViewDistance)
		}
		loggedLocale := loggedStringField(requestLog, "reported_locale")
		if loggedLocale != "en_US_POSIX_X" {
			t.Errorf("logged reported_locale = %q, want en_US_POSIX_X", loggedLocale)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A session without stored settings reads back view distance 0, which means
// unknown. Updating another setting on it, as the HTTP API does, stores the
// view distance as unknown instead of failing the table's range check.
func TestUpdatingSettingsWithUnknownViewDistanceIsStored(t *testing.T) {
	networkID := uuid.NewString()
	playerID := uuid.NewString()
	err := playerIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		sessionID, err := seedActiveSession(t.Context(), database, networkID, playerID)
		if err != nil {
			return err
		}
		service := newTestPlayerService(database, cache.NewMemoryPlayerStore(), nil)
		current, err := service.GetClientSettings(t.Context(), networkID, playerID)
		if err != nil {
			return err
		}
		current.ChatMode = "HIDDEN"

		if err := service.UpdateClientSettings(t.Context(), networkID, playerID, *current); err != nil {
			return fmt.Errorf("update chat mode with unknown view distance: %w", err)
		}

		var storedViewDistance *int32
		row := database.QueryRow(t.Context(), `SELECT view_distance FROM player_client_settings WHERE session_id = $1`, sessionID)
		if err := row.Scan(&storedViewDistance); err != nil {
			return err
		}
		if storedViewDistance != nil {
			t.Errorf("stored view_distance = %d, want NULL", *storedViewDistance)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func loggedIntegerField(event *wideevent.WideEvent, key string) int64 {
	for _, field := range event.ToFields() {
		if field.Key == key {
			return field.Integer
		}
	}
	return 0
}

func loggedStringField(event *wideevent.WideEvent, key string) string {
	for _, field := range event.ToFields() {
		if field.Key == key {
			return field.String
		}
	}
	return ""
}
