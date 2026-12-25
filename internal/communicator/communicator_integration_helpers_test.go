//go:build integration

package communicator

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"controller-v2/internal/network/util"
	"controller-v2/internal/server"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type startIntegrationFixture struct {
	networkID     uuid.UUID
	serverhostID  uuid.UUID
	serverGroupID uuid.UUID
	serverID      uuid.UUID
}

func newStartIntegrationFixture() startIntegrationFixture {
	return startIntegrationFixture{
		networkID:     uuid.New(),
		serverhostID:  uuid.New(),
		serverGroupID: uuid.New(),
		serverID:      uuid.New(),
	}
}

func (f startIntegrationFixture) identity() testsupport.ServerhostIdentity {
	return testsupport.ServerhostIdentity{
		NetworkID:    f.networkID.String(),
		ServerhostID: f.serverhostID.String(),
		ServerID:     f.serverID.String(),
	}
}

func (f startIntegrationFixture) startRequest() *pb.StartServerRequest {
	return &pb.StartServerRequest{
		McNetworkId: f.networkID.String(),
		ServerId:    f.serverID.String(),
		NumericalId: 7,
		Properties:  map[string]string{"motd": "integration"},
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: &pb.ServerGroupConfig{
				BaseConfig: &pb.BaseServerConfig{Name: "integration-group"},
			},
		},
	}
}

func (f startIntegrationFixture) seed(ctx context.Context, database testsupport.DBTX) error {
	statements := []struct {
		query string
		args  []any
	}{
		{"INSERT INTO mc_networks (id, name) VALUES ($1, $2)", []any{f.networkID, "integration-network"}},
		{`INSERT INTO serverhosts
			(id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
			VALUES ($1, $2, $3, $4, $5)`,
			[]any{f.serverhostID, f.networkID, "integration-host", 4096, f.serverhostID.String()}},
		{`INSERT INTO server_groups
			(id, mc_network_id, name, type, min_memory, max_memory, max_players,
			 deployment_strategy, source_type, image)
			VALUES ($1, $2, $3, 'SERVER', 512, 1024, 20, 'STATIC', 'image', 'server:latest')`,
			[]any{f.serverGroupID, f.networkID, "integration-group"}},
		{`INSERT INTO servers
			(id, mc_network_id, server_group_id, serverhost_id, numerical_id,
			 min_memory, max_memory, max_players, state)
			VALUES ($1, $2, $3, $4, 7, 512, 1024, 20, $5)`,
			[]any{f.serverID, f.networkID, f.serverGroupID, f.serverhostID, util.ServerStateQueued}},
	}
	for _, statement := range statements {
		if _, err := database.Exec(ctx, statement.query, statement.args...); err != nil {
			return fmt.Errorf("seed communicator start fixture: %w", err)
		}
	}
	return nil
}

func manualWorkflowRequest(identity testsupport.ServerhostIdentity) server.ManualWorkflowDispatchRequest {
	start := &pb.StartServerRequest{
		McNetworkId: identity.NetworkID,
		ServerId:    identity.ServerID,
		NumericalId: 4,
		Properties:  map[string]string{"key": "value"},
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: &pb.ServerGroupConfig{
				BaseConfig: &pb.BaseServerConfig{Name: "workflow-group"},
			},
		},
	}
	return server.ManualWorkflowDispatchRequest{
		ServerID:     identity.ServerID,
		ServerhostID: identity.ServerhostID,
		WorkflowID:   "manual.cleanup",
		Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP,
		StartRequest: start,
	}
}

func assertWorkflowStartRequest(
	t testing.TB,
	got *pb.StartServerRequest,
	want *pb.StartServerRequest,
) {
	t.Helper()
	if got == nil {
		t.Fatal("nested start request = nil; want populated workflow start request")
	}
	if got.GetMcNetworkId() != want.GetMcNetworkId() ||
		got.GetServerId() != want.GetServerId() ||
		got.GetNumericalId() != want.GetNumericalId() {
		t.Errorf("nested start IDs/numerical ID = %s/%s/%d; want %s/%s/%d",
			got.GetMcNetworkId(), got.GetServerId(), got.GetNumericalId(),
			want.GetMcNetworkId(), want.GetServerId(), want.GetNumericalId())
	}
	if !maps.Equal(got.GetProperties(), want.GetProperties()) {
		t.Errorf("nested start properties = %v; want %v", got.GetProperties(), want.GetProperties())
	}
	if got.GetServerGroup().GetBaseConfig().GetName() !=
		want.GetServerGroup().GetBaseConfig().GetName() {
		t.Errorf("nested start server-group name = %q; want %q",
			got.GetServerGroup().GetBaseConfig().GetName(),
			want.GetServerGroup().GetBaseConfig().GetName())
	}
}

func uuidToPG(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}
