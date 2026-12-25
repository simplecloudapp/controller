package player

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"controller-v2/internal/wideevent"
	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

func TestPlayerDisconnectResponseForErr(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		success bool
	}{
		{"already offline", ErrPlayerNotOnline, true},
		{"wrapped already offline", fmt.Errorf("disconnect: %w", ErrPlayerNotOnline), true},
		{"database failure", errors.New("database unavailable"), false},
		{"timeout", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := playerDisconnectResponseForErr(tc.err).Success; got != tc.success {
				t.Fatalf("success = %v, want %v", got, tc.success)
			}
		})
	}
}

// Exercises the actual handler responses, including protobuf field collisions.
func TestPlayerHandlerFailureResponses(t *testing.T) {
	url := os.Getenv("TEST_NATS_URL")
	if url == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("TEST_NATS_URL is not set; handler integration tests must run in CI")
		}
		t.Skip("TEST_NATS_URL is not set")
	}
	nc, err := natsgo.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	scope := &playerNatsScopedRequest{networkID: uuid.NewString()}
	type handler func(context.Context, *natsgo.Msg) error
	for _, tc := range []struct {
		name     string
		handle   handler
		response proto.Message
	}{
		{"login", scope.handleLogin, &playerv2.PlayerLoginResponse{}},
		{"disconnect", scope.handleDisconnect, &playerv2.PlayerDisconnectResponse{}},
		{"switch", scope.handleServerSwitch, &playerv2.PlayerServerSwitchResponse{}},
		{"settings", scope.handleClientSettings, &playerv2.UpdateClientSettingsResponse{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, handleErr := requestHandlerResponse(t, nc, tc.handle, []byte{0xff})
			if handleErr == nil {
				t.Fatal("malformed request returned no error")
			}
			if err := proto.Unmarshal(response, tc.response); err != nil {
				t.Fatalf("decode typed response: %v", err)
			}
			if tc.response.ProtoReflect().Get(tc.response.ProtoReflect().Descriptor().Fields().ByName("success")).Bool() {
				t.Fatal("malformed request succeeded")
			}
			if len(tc.response.ProtoReflect().GetUnknown()) != 0 {
				t.Fatal("response contains fields from another response type")
			}
		})
	}
}

func requestHandlerResponse(t *testing.T, nc *natsgo.Conn, handle func(context.Context, *natsgo.Msg) error, data []byte) ([]byte, error) {
	t.Helper()
	subject := natsgo.NewInbox()
	handled := make(chan error, 1)
	sub, err := nc.Subscribe(subject, func(msg *natsgo.Msg) { handled <- handle(context.Background(), msg) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	response, err := nc.Request(subject, data, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-handled:
		return response.Data, err
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not finish")
		return nil, nil
	}
}

func TestClientSettingsFromProtoUsesStoredNames(t *testing.T) {
	for _, tc := range []struct {
		name         string
		chatMode     playerv2.ChatMode
		mainHand     playerv2.MainHand
		wantChatMode string
		wantMainHand string
	}{
		{"enabled, right", playerv2.ChatMode_CHAT_MODE_ENABLED, playerv2.MainHand_MAIN_HAND_RIGHT, "ENABLED", "RIGHT"},
		{"commands only, left", playerv2.ChatMode_CHAT_MODE_COMMANDS_ONLY, playerv2.MainHand_MAIN_HAND_LEFT, "COMMANDS_ONLY", "LEFT"},
		{"hidden", playerv2.ChatMode_CHAT_MODE_HIDDEN, playerv2.MainHand_MAIN_HAND_RIGHT, "HIDDEN", "RIGHT"},
		{"unspecified", playerv2.ChatMode_CHAT_MODE_UNSPECIFIED, playerv2.MainHand_MAIN_HAND_UNSPECIFIED, "ENABLED", "RIGHT"},
		{"unknown", playerv2.ChatMode(99), playerv2.MainHand(99), "ENABLED", "RIGHT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reported := &playerv2.PlayerClientSettings{ChatMode: tc.chatMode, MainHand: tc.mainHand}

			settings := clientSettingsFromProto(reported)

			if settings.ChatMode != tc.wantChatMode {
				t.Fatalf("ChatMode = %q, want %q", settings.ChatMode, tc.wantChatMode)
			}
			if settings.MainHand != tc.wantMainHand {
				t.Fatalf("MainHand = %q, want %q", settings.MainHand, tc.wantMainHand)
			}
		})
	}
}

func TestClientSettingsFromProtoStoresAnOutOfRangeViewDistanceAsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reported int32
		want     int32
	}{
		{"vanilla minimum", 2, 2},
		{"vanilla value", 12, 12},
		{"vanilla maximum", 32, 32},
		{"above the maximum", 48, 0},
		{"below the minimum", 1, 0},
		{"unset", 0, 0},
		{"above 127, read as a negative byte", -56, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reported := &playerv2.PlayerClientSettings{ViewDistance: tc.reported}

			settings := clientSettingsFromProto(reported)

			if settings.ViewDistance != tc.want {
				t.Fatalf("ViewDistance = %d, want %d", settings.ViewDistance, tc.want)
			}
		})
	}
}

func TestClientSettingsFromProtoStoresALocaleTheTableCannotHoldAsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reported string
		want     string
	}{
		{"vanilla locale", "en_us", "en_us"},
		{"10 characters", "abcdefghij", "abcdefghij"},
		{"11 characters", "abcdefghijk", ""},
		{"NUL character", "en\x00us", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reported := &playerv2.PlayerClientSettings{Locale: tc.reported}

			settings := clientSettingsFromProto(reported)

			if settings.Locale != tc.want {
				t.Fatalf("Locale = %q, want %q", settings.Locale, tc.want)
			}
		})
	}
}

func TestClientSettingsFromProtoLeavesOutSkinPartsTheTableCannotStore(t *testing.T) {
	reported := &playerv2.PlayerClientSettings{SkinParts: []string{"CAPE", "HA\x00T", "JACKET"}}

	settings := clientSettingsFromProto(reported)

	want := []string{"CAPE", "JACKET"}
	if !slices.Equal(settings.SkinParts, want) {
		t.Fatalf("SkinParts = %q, want %q", settings.SkinParts, want)
	}
}

func TestAddUnstoredClientSettingsLogsWhatWasNotStored(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reported   *playerv2.PlayerClientSettings
		wantLogged map[string]any
	}{
		{
			name:       "replaced and left out",
			reported:   &playerv2.PlayerClientSettings{ViewDistance: 48, Locale: "en_US_POSIX_X", SkinParts: []string{"CAPE", "HA\x00T"}},
			wantLogged: map[string]any{"reported_view_distance": int64(48), "reported_locale": "en_US_POSIX_X", "dropped_skin_parts": int64(1)},
		},
		{
			name:       "stored as reported, view distance unset",
			reported:   &playerv2.PlayerClientSettings{Locale: "en_us", SkinParts: []string{"CAPE"}},
			wantLogged: map[string]any{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := wideevent.New("test")
			settingsToStore := clientSettingsFromProto(tc.reported)

			addUnstoredClientSettings(event, tc.reported, settingsToStore)

			logged := map[string]any{}
			for _, field := range event.ToFields() {
				switch field.Key {
				case "reported_view_distance", "dropped_skin_parts":
					logged[field.Key] = field.Integer
				case "reported_locale":
					logged[field.Key] = field.String
				}
			}
			if !reflect.DeepEqual(logged, tc.wantLogged) {
				t.Fatalf("logged %v, want %v", logged, tc.wantLogged)
			}
		})
	}
}

// Every chat mode a proxy can report reads back as itself after it is stored.
func TestStoredChatModeReadsBackAsReported(t *testing.T) {
	t.Parallel()

	reported := []playerv2.ChatMode{
		playerv2.ChatMode_CHAT_MODE_ENABLED,
		playerv2.ChatMode_CHAT_MODE_COMMANDS_ONLY,
		playerv2.ChatMode_CHAT_MODE_HIDDEN,
	}
	for _, chatMode := range reported {
		stored := toStoredChatMode(chatMode)
		readBack := fromStoredChatMode(stored)
		if readBack != chatMode {
			t.Errorf("%v stored as %q reads back as %v", chatMode, stored, readBack)
		}
	}
}

// Every main hand a proxy can report reads back as itself after it is stored.
func TestStoredMainHandReadsBackAsReported(t *testing.T) {
	t.Parallel()

	reported := []playerv2.MainHand{
		playerv2.MainHand_MAIN_HAND_LEFT,
		playerv2.MainHand_MAIN_HAND_RIGHT,
	}
	for _, mainHand := range reported {
		stored := toStoredMainHand(mainHand)
		readBack := fromStoredMainHand(stored)
		if readBack != mainHand {
			t.Errorf("%v stored as %q reads back as %v", mainHand, stored, readBack)
		}
	}
}
