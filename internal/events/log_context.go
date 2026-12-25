package events

import (
	"strings"

	controllerpb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	playerpb "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"controller-v2/internal/wideevent"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// Extract only diagnostic fields; event configs can contain credentials and session data.
func addEventContext(log *wideevent.WideEvent, event proto.Message) {
	if e, ok := event.(interface{ GetServerId() string }); ok {
		log.ServerID = e.GetServerId()
	}
	if e, ok := event.(interface{ GetServerGroupId() string }); ok {
		log.ServerGroupID = e.GetServerGroupId()
	}
	if e, ok := event.(interface{ GetPersistentServerId() string }); ok {
		log.PersistentServerID = e.GetPersistentServerId()
	}
	if e, ok := event.(interface{ GetBlueprintId() string }); ok {
		log.BlueprintID = e.GetBlueprintId()
	}
	if e, ok := event.(interface{ GetPlayerId() string }); ok {
		log.PlayerID = e.GetPlayerId()
	}
	if e, ok := event.(interface{ GetConfig() *playerpb.PlayerConfig }); ok {
		log.PlayerName = e.GetConfig().GetName()
	}
	if e, ok := event.(interface {
		GetRuntimeInfo() *controllerpb.ServerRuntimeInfo
	}); ok {
		log.ServerhostID = e.GetRuntimeInfo().GetServerhostId()
		log.Add(zap.Int32("numerical_id", e.GetRuntimeInfo().GetNumericalId()))
	}
	switch e := event.(type) {
	case *playerpb.PlayerLoginEvent:
		log.Add(zap.String("proxy_name", e.GetProxyName()))
	case *playerpb.PlayerDisconnectEvent:
		log.Add(zap.String("proxy_name", e.GetProxyName()), zap.String("server_name", e.GetServerName()))
	case *playerpb.PlayerKickEvent:
		log.Add(zap.String("server_name", e.GetServerName()))
	case *playerpb.PlayerServerSwitchEvent:
		log.Add(zap.String("previous_server_name", e.GetPreviousServerName()), zap.String("new_server_name", e.GetNewServerName()))
	case *controllerpb.ServerStateChangedEvent:
		log.SetStateTransition(strings.TrimPrefix(e.GetOldState().String(), "SERVER_STATE_"), strings.TrimPrefix(e.GetNewState().String(), "SERVER_STATE_"))
	}
}
