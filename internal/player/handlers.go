package player

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	"controller-v2/internal/logger"
	"controller-v2/internal/nats"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"strings"
	"time"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	// handlerTimeout is the default timeout for NATS handler operations
	handlerTimeout = 10 * time.Second
)

// NatsHandler handles NATS requests for player operations.
type NatsHandler struct {
	natsManager   *nats.ConnectionManager
	playerService *Service
	publisher     *events.EventPublisher
}

type playerNatsScopedRequest struct {
	networkID     string
	playerService *Service
	publisher     *events.EventPublisher
}

// NewNatsHandler creates a new NatsHandler.
func NewNatsHandler(
	natsManager *nats.ConnectionManager,
	playerService *Service,
	publisher *events.EventPublisher,
) *NatsHandler {
	return &NatsHandler{
		natsManager:   natsManager,
		playerService: playerService,
		publisher:     publisher,
	}
}

// RegisterGlobalHandlers registers player NATS handlers for ALL networks using wildcards.
// Messages are only processed if this controller is responsible for the network.
func (h *NatsHandler) RegisterGlobalHandlers(ctx context.Context) error {
	ctx = normalizeContext(ctx)

	// Subscribe to player login requests: *.player.login
	if _, err := h.natsManager.QueueSubscribe("*.player.login", "player-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.player.login", "player-handlers", "player_login", h.handleLogin())); err != nil {
		return err
	}

	// Subscribe to player disconnect requests: *.player.disconnect
	if _, err := h.natsManager.QueueSubscribe("*.player.disconnect", "player-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.player.disconnect", "player-handlers", "player_disconnect", h.handleDisconnect())); err != nil {
		return err
	}

	// Subscribe to player server switch requests: *.player.switch
	if _, err := h.natsManager.QueueSubscribe("*.player.switch", "player-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.player.switch", "player-handlers", "player_server_switch", h.handleServerSwitch())); err != nil {
		return err
	}

	// Subscribe to client settings updates: *.player.settings
	if _, err := h.natsManager.QueueSubscribe("*.player.settings", "player-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.player.settings", "player-handlers", "player_client_settings", h.handleClientSettings())); err != nil {
		return err
	}

	logger.Info("Registered global player NATS handlers")

	return nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		panic("nil context")
	}
	return ctx
}

// extractNetworkID extracts the network ID from a NATS subject
// Subject format: {networkID}.player.{action}
func extractNetworkID(subject string) string {
	parts := strings.Split(subject, ".")
	if len(parts) >= 1 {
		return parts[0]
	}
	return ""
}

func (h *NatsHandler) scopedRequestForSubject(subject string) (*playerNatsScopedRequest, error) {
	networkID := extractNetworkID(subject)
	if networkID == "" {
		return nil, fmt.Errorf("invalid subject format: %s", subject)
	}

	return &playerNatsScopedRequest{
		networkID:     networkID,
		playerService: h.playerService,
		publisher:     h.publisher,
	}, nil
}

// buildPlayerConfig builds a PlayerConfig proto message from service result
func (s *playerNatsScopedRequest) buildPlayerConfig(result *LoginResult, connectedProxy, connectedServer string) *playerv2.PlayerConfig {
	return &playerv2.PlayerConfig{
		UniqueId:            result.PlayerID, // PlayerID IS the Minecraft UUID
		Name:                result.Name,
		DisplayName:         result.DisplayName,
		FirstSeen:           result.FirstSeen.UnixMilli(),
		LastSeen:            result.LastSeen.UnixMilli(),
		OnlineTimeSeconds:   result.OnlineTimeSeconds,
		Properties:          result.Properties,
		ConnectedProxyName:  connectedProxy,
		ConnectedServerName: connectedServer,
		SessionId:           result.SessionID,
		Connection: &playerv2.PlayerConnectionConfig{
			Online: true,
		},
	}
}

// handleLogin handles player login requests
func (h *NatsHandler) handleLogin() wideevent.NATSHandlerFunc {
	return func(ctx context.Context, msg *natsgo.Msg) error {
		ctx, cancel := context.WithTimeout(ctx, handlerTimeout)
		defer cancel()

		scopedRequest, err := h.scopedRequestForSubject(msg.Subject)
		if err != nil {
			return err
		}

		return scopedRequest.handleLogin(ctx, msg)
	}
}

func (s *playerNatsScopedRequest) handleLogin(ctx context.Context, msg *natsgo.Msg) error {
	// Parse request
	var req playerv2.PlayerLoginRequest
	if err := proto.Unmarshal(msg.Data, &req); err != nil {
		respErr := s.respond(msg, playerLoginErrorResponse("failed to parse request"))
		return errors.Join(fmt.Errorf("unmarshal player login request: %w", err), respErr)
	}

	// Add business context to wide event
	if event := wideevent.FromContext(ctx); event != nil {
		event.MessageType = "PlayerLoginRequest"
		event.NetworkID = s.networkID
		event.PlayerID = req.UniqueId
		event.PlayerName = req.Name
	}

	// Process login
	result, err := s.playerService.Login(ctx, LoginParams{
		NetworkID:           s.networkID,
		PlayerID:            req.UniqueId, // UniqueId from proto IS the Minecraft UUID
		Name:                req.Name,
		DisplayName:         req.DisplayName,
		ConnectedProxyName:  req.ConnectedProxyName,
		ConnectedServerName: "",
		AddressHash:         req.AddressHash,
		ClientLanguage:      req.ClientLanguage,
		ClientVersion:       req.ClientVersion,
		OnlineMode:          req.OnlineMode,
		Texture:             req.Texture,
	})

	if err != nil {
		respErr := s.respond(msg, playerLoginErrorResponse(err.Error()))
		if respErr != nil {
			return errors.Join(err, respErr)
		}
		return err
	}

	// Update wide event with session ID from result
	if event := wideevent.FromContext(ctx); event != nil {
		event.SessionID = result.SessionID
	}

	// Build player config
	playerConfig := s.buildPlayerConfig(result, req.ConnectedProxyName, "")

	// Build response
	response := &playerv2.PlayerLoginResponse{
		Success:     true,
		Config:      playerConfig,
		SessionId:   result.SessionID,
		IsNewPlayer: result.IsNewPlayer,
		NameChanged: result.NameChanged,
	}

	if err := s.respond(msg, response); err != nil {
		return err
	}

	return nil
}

// handleDisconnect handles player disconnect requests
func (h *NatsHandler) handleDisconnect() wideevent.NATSHandlerFunc {
	return func(ctx context.Context, msg *natsgo.Msg) error {
		ctx, cancel := context.WithTimeout(ctx, handlerTimeout)
		defer cancel()

		scopedRequest, err := h.scopedRequestForSubject(msg.Subject)
		if err != nil {
			return err
		}

		return scopedRequest.handleDisconnect(ctx, msg)
	}
}

func (s *playerNatsScopedRequest) handleDisconnect(ctx context.Context, msg *natsgo.Msg) error {
	// Parse request
	var req playerv2.PlayerDisconnectRequest
	if err := proto.Unmarshal(msg.Data, &req); err != nil {
		respErr := s.respond(msg, &playerv2.PlayerDisconnectResponse{Success: false})
		return errors.Join(fmt.Errorf("unmarshal player disconnect request: %w", err), respErr)
	}

	// Add business context to wide event
	if event := wideevent.FromContext(ctx); event != nil {
		event.MessageType = "PlayerDisconnectRequest"
		event.NetworkID = s.networkID
		event.PlayerID = req.PlayerId
	}

	// Process disconnect
	result, err := s.playerService.Disconnect(ctx, DisconnectParams{
		NetworkID: s.networkID,
		PlayerID:  req.PlayerId,
	})

	if err != nil {
		respErr := s.respond(msg, playerDisconnectResponseForErr(err))
		if errors.Is(err, ErrPlayerNotOnline) {
			return respErr
		}
		return errors.Join(err, respErr)
	}

	// Update wide event with session ID from result
	if event := wideevent.FromContext(ctx); event != nil {
		event.SessionID = result.SessionID
	}

	// Build response
	response := &playerv2.PlayerDisconnectResponse{
		Success:                true,
		SessionDurationSeconds: result.SessionDurationSeconds,
	}

	if err := s.respond(msg, response); err != nil {
		return err
	}

	return nil
}

// handleServerSwitch handles player server switch requests
func (h *NatsHandler) handleServerSwitch() wideevent.NATSHandlerFunc {
	return func(ctx context.Context, msg *natsgo.Msg) error {
		ctx, cancel := context.WithTimeout(ctx, handlerTimeout)
		defer cancel()

		scopedRequest, err := h.scopedRequestForSubject(msg.Subject)
		if err != nil {
			return err
		}

		return scopedRequest.handleServerSwitch(ctx, msg)
	}
}

func (s *playerNatsScopedRequest) handleServerSwitch(ctx context.Context, msg *natsgo.Msg) error {
	// Parse request
	var req playerv2.PlayerServerSwitchRequest
	if err := proto.Unmarshal(msg.Data, &req); err != nil {
		respErr := s.respond(msg, &playerv2.PlayerServerSwitchResponse{Success: false})
		return errors.Join(fmt.Errorf("unmarshal player server switch request: %w", err), respErr)
	}

	// Add business context to wide event
	if event := wideevent.FromContext(ctx); event != nil {
		event.MessageType = "PlayerServerSwitchRequest"
		event.NetworkID = s.networkID
		event.PlayerID = req.PlayerId
		event.Add(zap.String("new_server_name", req.NewServerName))
	}

	// Get old server for event
	playerInfo, _ := s.playerService.GetPlayer(ctx, s.networkID, req.PlayerId)
	var oldServer string
	if playerInfo != nil && playerInfo.ConnectedServerName != nil {
		oldServer = *playerInfo.ConnectedServerName
	}

	// Process server switch
	err := s.playerService.SwitchServer(ctx, SwitchServerParams{
		NetworkID:     s.networkID,
		PlayerID:      req.PlayerId,
		NewServerName: req.NewServerName,
	})

	if err != nil {
		respErr := s.respond(msg, &playerv2.PlayerServerSwitchResponse{Success: false})
		return errors.Join(err, respErr)
	}

	// Build response
	response := &playerv2.PlayerServerSwitchResponse{
		Success: true,
	}

	if err := s.respond(msg, response); err != nil {
		return err
	}

	var playerConfig *playerv2.PlayerConfig
	if playerInfo != nil {
		playerConfig = playerInfo.EventConfig()
		playerConfig.ConnectedServerName = req.NewServerName
		playerConfig.Connection = &playerv2.PlayerConnectionConfig{Online: true}
	}

	s.publisher.PlayerServerSwitch(s.networkID, req.PlayerId, oldServer, req.NewServerName, playerConfig)

	return nil
}

// handleClientSettings handles client settings update requests
func (h *NatsHandler) handleClientSettings() wideevent.NATSHandlerFunc {
	return func(ctx context.Context, msg *natsgo.Msg) error {
		ctx, cancel := context.WithTimeout(ctx, handlerTimeout)
		defer cancel()

		scopedRequest, err := h.scopedRequestForSubject(msg.Subject)
		if err != nil {
			return err
		}

		return scopedRequest.handleClientSettings(ctx, msg)
	}
}

func (s *playerNatsScopedRequest) handleClientSettings(ctx context.Context, msg *natsgo.Msg) error {
	// Parse request
	var req playerv2.UpdateClientSettingsRequest
	if err := proto.Unmarshal(msg.Data, &req); err != nil {
		respErr := s.respond(msg, &playerv2.UpdateClientSettingsResponse{Success: false})
		return errors.Join(fmt.Errorf("unmarshal update client settings request: %w", err), respErr)
	}

	// Add business context to wide event
	if event := wideevent.FromContext(ctx); event != nil {
		event.MessageType = "UpdateClientSettingsRequest"
		event.NetworkID = s.networkID
		event.SessionID = req.SessionId
	}

	// Get session to find player ID
	session, err := s.playerService.GetSessionBySessionID(ctx, req.SessionId)
	if err != nil {
		respErr := s.respond(msg, &playerv2.UpdateClientSettingsResponse{Success: false})
		return errors.Join(err, respErr)
	}
	if session.NetworkID != s.networkID {
		respErr := s.respond(msg, &playerv2.UpdateClientSettingsResponse{Success: false})
		return errors.Join(fmt.Errorf("session %s does not belong to network %s", req.SessionId, s.networkID), respErr)
	}

	// Update wide event with player ID from session
	if event := wideevent.FromContext(ctx); event != nil {
		event.PlayerID = session.PlayerID
	}

	reportedSettings := req.GetSettings()
	settings := clientSettingsFromProto(reportedSettings)
	if event := wideevent.FromContext(ctx); event != nil {
		addUnstoredClientSettings(event, reportedSettings, settings)
	}

	// Update settings (PlayerID IS the Minecraft UUID)
	if err := s.playerService.UpdateClientSettings(ctx, s.networkID, session.PlayerID, settings); err != nil {
		respErr := s.respond(msg, &playerv2.UpdateClientSettingsResponse{Success: false})
		return errors.Join(err, respErr)
	}

	// Build response
	response := &playerv2.UpdateClientSettingsResponse{
		Success:  true,
		Settings: req.Settings,
	}

	if err := s.respond(msg, response); err != nil {
		return err
	}

	return nil
}

// clientSettingsFromProto converts the settings a proxy reports into the
// values that player_client_settings accepts and the HTTP API returns, such as
// "RIGHT" for MAIN_HAND_RIGHT.
func clientSettingsFromProto(settings *playerv2.PlayerClientSettings) cache.ClientSettings {
	return cache.ClientSettings{
		ChatMode:             toStoredChatMode(settings.GetChatMode()),
		Locale:               toStoredLocale(settings.GetLocale()),
		MainHand:             toStoredMainHand(settings.GetMainHand()),
		ViewDistance:         toStoredViewDistance(settings.GetViewDistance()),
		ChatColors:           settings.GetChatColors(),
		ClientListingAllowed: settings.GetClientListingAllowed(),
		SkinParts:            toStoredSkinParts(settings.GetSkinParts()),
	}
}

// addUnstoredClientSettings logs the reported values that
// clientSettingsFromProto replaced or left out because player_client_settings
// can't hold them: the view distance and locale it replaced, and how many skin
// parts it left out. The log then shows what clients send.
func addUnstoredClientSettings(event *wideevent.WideEvent, reportedSettings *playerv2.PlayerClientSettings, settingsToStore cache.ClientSettings) {
	if settingsToStore.ViewDistance != reportedSettings.GetViewDistance() {
		event.Add(zap.Int32("reported_view_distance", reportedSettings.GetViewDistance()))
	}
	if settingsToStore.Locale != reportedSettings.GetLocale() {
		event.Add(zap.String("reported_locale", reportedSettings.GetLocale()))
	}
	droppedSkinParts := len(reportedSettings.GetSkinParts()) - len(settingsToStore.SkinParts)
	if droppedSkinParts > 0 {
		event.Add(zap.Int("dropped_skin_parts", droppedSkinParts))
	}
}

// toStoredViewDistance returns a reported view distance if
// player_client_settings accepts it, and unknownViewDistance if not. A proxy
// report carries 0 when it has no view distance (an unset protobuf field), and
// a negative value for more than 127 chunks, because the proxies read the
// client's value as a signed byte. Storing a value outside 2 to 32 as unknown
// keeps the rest of the report, which the table would otherwise refuse as a
// whole.
func toStoredViewDistance(viewDistance int32) int32 {
	if !fitsViewDistanceRange(viewDistance) {
		return unknownViewDistance
	}
	return viewDistance
}

// toStoredLocale returns a reported locale if player_client_settings can hold
// it, and unknownLocale if not: one longer than 10 characters or with a NUL
// character. Locales such as "en_us" fit; one that doesn't would make the
// table refuse the rest of the report.
func toStoredLocale(locale string) string {
	if !fitsLocaleColumn(locale) {
		return unknownLocale
	}
	return locale
}

// toStoredSkinParts returns the reported skin parts that player_client_settings
// can hold, and leaves out a part with a NUL character, which would make the
// table refuse the rest of the report.
func toStoredSkinParts(skinParts []string) []string {
	var stored []string
	for _, skinPart := range skinParts {
		if fitsSkinPartsColumn(skinPart) {
			stored = append(stored, skinPart)
		}
	}
	return stored
}

// toStoredChatMode returns the name under which a chat mode is stored, such
// as "ENABLED" for CHAT_MODE_ENABLED. CHAT_MODE_UNSPECIFIED, and a value this
// controller doesn't know, become the default, because the table accepts no
// other names.
func toStoredChatMode(chatMode playerv2.ChatMode) string {
	switch chatMode {
	case playerv2.ChatMode_CHAT_MODE_ENABLED:
		return storedChatModeEnabled
	case playerv2.ChatMode_CHAT_MODE_COMMANDS_ONLY:
		return storedChatModeCommandsOnly
	case playerv2.ChatMode_CHAT_MODE_HIDDEN:
		return storedChatModeHidden
	default:
		return defaultChatMode
	}
}

// toStoredMainHand returns the name under which a main hand is stored, such
// as "RIGHT" for MAIN_HAND_RIGHT. MAIN_HAND_UNSPECIFIED, and a value this
// controller doesn't know, become the default, because the table accepts no
// other names.
func toStoredMainHand(mainHand playerv2.MainHand) string {
	switch mainHand {
	case playerv2.MainHand_MAIN_HAND_LEFT:
		return storedMainHandLeft
	case playerv2.MainHand_MAIN_HAND_RIGHT:
		return storedMainHandRight
	default:
		return defaultMainHand
	}
}

// fromStoredChatMode reverses toStoredChatMode. The table accepts only the
// names toStoredChatMode returns, so no other name can be stored.
func fromStoredChatMode(stored string) playerv2.ChatMode {
	switch stored {
	case storedChatModeEnabled:
		return playerv2.ChatMode_CHAT_MODE_ENABLED
	case storedChatModeCommandsOnly:
		return playerv2.ChatMode_CHAT_MODE_COMMANDS_ONLY
	case storedChatModeHidden:
		return playerv2.ChatMode_CHAT_MODE_HIDDEN
	default:
		return playerv2.ChatMode_CHAT_MODE_UNSPECIFIED
	}
}

// fromStoredMainHand reverses toStoredMainHand. The table accepts only the
// names toStoredMainHand returns, so no other name can be stored.
func fromStoredMainHand(stored string) playerv2.MainHand {
	switch stored {
	case storedMainHandLeft:
		return playerv2.MainHand_MAIN_HAND_LEFT
	case storedMainHandRight:
		return playerv2.MainHand_MAIN_HAND_RIGHT
	default:
		return playerv2.MainHand_MAIN_HAND_UNSPECIFIED
	}
}

func (s *playerNatsScopedRequest) respond(msg *natsgo.Msg, response proto.Message) error {
	data, err := proto.Marshal(response)
	if err != nil {
		return fmt.Errorf("marshal response: %w", err)
	}

	if err := msg.Respond(data); err != nil {
		return fmt.Errorf("send response: %w", err)
	}

	return nil
}

func playerLoginErrorResponse(errorMessage string) *playerv2.PlayerLoginResponse {
	return &playerv2.PlayerLoginResponse{
		Success:      false,
		ErrorMessage: errorMessage,
	}
}

func playerDisconnectResponseForErr(err error) *playerv2.PlayerDisconnectResponse {
	return &playerv2.PlayerDisconnectResponse{
		Success: errors.Is(err, ErrPlayerNotOnline),
	}
}
