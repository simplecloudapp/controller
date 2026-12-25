package presence

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/player"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

type lifecycleStub struct {
	reconciled []cache.OnlinePlayerData
	forced     []player.DisconnectParams
}

func (s *lifecycleStub) ReconcileOnlinePlayer(_ context.Context, _ string, data cache.OnlinePlayerData) (*player.ReconcileOnlinePlayerResult, error) {
	s.reconciled = append(s.reconciled, data)
	return &player.ReconcileOnlinePlayerResult{}, nil
}

func (s *lifecycleStub) ForceDisconnect(_ context.Context, params player.DisconnectParams) error {
	s.forced = append(s.forced, params)
	return nil
}

func TestApplyProxySnapshotsSkipsDisconnectWhenAnotherProxyClaimsPlayer(t *testing.T) {
	t.Parallel()

	stub := &lifecycleStub{}
	executor := &Executor{playerService: stub}

	snapshots := []proxySnapshot{
		{
			target: proxyTarget{name: "proxy-a"},
			localPlayers: []cache.OnlinePlayerData{
				{PlayerID: "player-1", ConnectedProxyName: "proxy-a", LoginTimestamp: time.Unix(1, 0).UTC()},
			},
		},
		{
			target: proxyTarget{name: "proxy-b"},
			remotePlayers: []cache.OnlinePlayerData{
				{PlayerID: "player-1", ConnectedProxyName: "proxy-b", LoginTimestamp: time.Unix(1, 0).UTC()},
			},
		},
	}

	if err := executor.applyProxySnapshots(context.Background(), "network-1", snapshots); err != nil {
		t.Fatalf("applyProxySnapshots() error = %v", err)
	}

	if len(stub.reconciled) != 1 || stub.reconciled[0].PlayerID != "player-1" {
		t.Fatalf("reconciled = %+v, want one claim for player-1", stub.reconciled)
	}
	if len(stub.forced) != 0 {
		t.Fatalf("forced disconnects = %+v, want none", stub.forced)
	}
}

func TestApplyProxySnapshotsForcesDisconnectWhenPlayerDisappears(t *testing.T) {
	t.Parallel()

	stub := &lifecycleStub{}
	executor := &Executor{playerService: stub}

	snapshots := []proxySnapshot{
		{
			target: proxyTarget{name: "proxy-a"},
			localPlayers: []cache.OnlinePlayerData{
				{PlayerID: "player-1", ConnectedProxyName: "proxy-a", LoginTimestamp: time.Unix(1, 0).UTC()},
			},
			remotePlayers: []cache.OnlinePlayerData{},
		},
	}

	if err := executor.applyProxySnapshots(context.Background(), "network-1", snapshots); err != nil {
		t.Fatalf("applyProxySnapshots() error = %v", err)
	}

	if len(stub.reconciled) != 0 {
		t.Fatalf("reconciled = %+v, want none", stub.reconciled)
	}
	if len(stub.forced) != 1 || stub.forced[0].PlayerID != "player-1" {
		t.Fatalf("forced disconnects = %+v, want one for player-1", stub.forced)
	}
}

func TestOnlinePlayerFromProtoLeavesMissingLoginTimestampZero(t *testing.T) {
	t.Parallel()

	player := onlinePlayerFromProto(&controllerv2.ProxyPresencePlayerSnapshot{
		PlayerId:                 "player-1",
		ConnectedProxyName:       "",
		LoginTimestampUnixMillis: 0,
		SessionId:                "session-1",
		ConnectedServerName:      "server-1",
		Name:                     "PlayerOne",
		DisplayName:              "PlayerOne",
		ClientLanguage:           "en_US",
		ClientVersion:            765,
		OnlineMode:               true,
	}, "proxy-a")

	if !player.LoginTimestamp.IsZero() {
		t.Fatalf("LoginTimestamp = %v, want zero", player.LoginTimestamp)
	}
	if player.ConnectedProxyName != "proxy-a" {
		t.Fatalf("ConnectedProxyName = %q, want fallback proxy", player.ConnectedProxyName)
	}
}
