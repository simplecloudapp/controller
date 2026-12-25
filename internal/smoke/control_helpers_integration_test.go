//go:build integration && smoke

package smoke

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func registerNetwork(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	bootstrap networkCredential,
) networkCredential {
	t.Helper()
	var response models.RegisterNetworkResponse
	err := requestJSON(
		ctx, http.MethodPost, process.baseURL+"/v0/networks/register",
		scopedHeaders(bootstrap),
		models.RegisterNetworkRequest{Name: "release-smoke-network"},
		http.StatusCreated, &response,
	)
	if err != nil {
		t.Fatal(err)
	}
	if response.NetworkID == "" || response.Password == "" ||
		response.Secret != response.Password {
		t.Fatalf("network registration response missing exact credential fields: %+v", response)
	}
	return networkCredential{networkID: response.NetworkID, password: response.Password}
}

func verifyNetwork(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	credential networkCredential,
) {
	t.Helper()
	var response models.VerifyNetworkResponse
	err := requestJSON(
		ctx, http.MethodPost, process.baseURL+"/v0/networks/verify", nil,
		models.VerifyNetworkRequest{
			NetworkID:       credential.networkID,
			NetworkPassword: credential.password,
		},
		http.StatusOK, &response,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !response.Valid {
		t.Fatalf("network verification response = %+v; want valid", response)
	}
}

func registerServerhost(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	credential networkCredential,
) string {
	t.Helper()
	var response models.RegisterServerhostResponse
	err := requestJSON(
		ctx, http.MethodPost, process.baseURL+"/v0/serverhosts/register",
		scopedHeaders(credential),
		models.RegisterServerhostRequest{
			HostName:      "release-smoke-host",
			MaximumMemory: 4096,
		},
		http.StatusCreated, &response,
	)
	if err != nil {
		t.Fatal(err)
	}
	if response.ServerhostID == "" || response.NetworkID != credential.networkID {
		t.Fatalf("serverhost registration response = %+v; want target network", response)
	}
	return response.ServerhostID
}

func createActiveServerGroup(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	credential networkCredential,
) models.CreateServerGroupResponse {
	t.Helper()
	image := "ghcr.io/simplecloud/release-smoke:latest"
	request := activeServerGroupRequest(image)
	var response models.CreateServerGroupResponse
	if err := requestJSON(
		ctx, http.MethodPost, process.baseURL+"/v0/server-groups",
		scopedHeaders(credential), request, http.StatusCreated, &response,
	); err != nil {
		t.Fatal(err)
	}
	if response.ServerGroupID == "" || !response.Active || response.Name != request.Name {
		t.Fatalf("server-group creation response = %+v; want active created group", response)
	}
	return response
}

func activeServerGroupRequest(image string) models.CreateServerGroupRequest {
	return models.CreateServerGroupRequest{
		Name:       "release-smoke-group",
		Type:       "SERVER",
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 20,
		Priority:   7,
		Tags:       []string{"release-smoke"},
		Properties: map[string]any{"motd": "release-smoke"},
		Deployment: models.DeploymentConfig{
			Strategy: "whitelist",
			Hosts: []models.DeploymentHost{{
				Name:     "release-smoke-host",
				Priority: 1,
			}},
		},
		Scaling: models.ScalingConfig{
			MinServers:      1,
			MaxServers:      1,
			ScalingMode:     models.ScalingModeServers,
			PlayerThreshold: 0.8,
			ScaleDown:       models.ScaleDownConfig{IdleTime: "1m"},
		},
		Source: models.SourceConfig{Type: "image", Image: &image},
		Active: true,
	}
}

func assertExactStartRequest(
	t testing.TB,
	command testsupport.ServerhostCommand,
	networkID string,
	serverhostID string,
) string {
	t.Helper()
	if command.DecodeError != nil || command.Start == nil {
		t.Fatalf("decode start command: %v", command.DecodeError)
	}
	serverID := command.Start.GetServerId()
	if _, err := uuid.Parse(serverID); err != nil {
		t.Fatalf("start server ID %q is not a UUID: %v", serverID, err)
	}
	wantSubject := fmt.Sprintf("%s.serverhost.%s.start", networkID, serverhostID)
	if command.Subject != wantSubject {
		t.Errorf("start subject = %q; want %q", command.Subject, wantSubject)
	}
	want := expectedStartRequest(networkID, serverID)
	if !proto.Equal(command.Start, want) {
		t.Errorf("decoded start payload = %v; want exact %v", command.Start, want)
	}
	return serverID
}

func expectedStartRequest(networkID, serverID string) *pb.StartServerRequest {
	return &pb.StartServerRequest{
		McNetworkId: networkID,
		NetworkSlug: "release-smoke-network",
		ServerId:    serverID,
		NumericalId: 1,
		Properties:  map[string]string{"motd": "release-smoke"},
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: &pb.ServerGroupConfig{
				BaseConfig: expectedBaseServerConfig(),
				Deployment: &pb.DeploymentConfig{
					Strategy: pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST,
					Hosts: []*pb.DeploymentHost{{
						Name:     "release-smoke-host",
						Priority: 1,
					}},
				},
				Scaling: &pb.ScalingConfig{
					MinServers:      1,
					MaxServers:      1,
					ScalingMode:     pb.ScalingMode_SCALING_MODE_SERVER,
					PlayerThreshold: 0.8,
					ScaleDown:       &pb.ScaleDownConfig{IdleTime: "1m"},
				},
			},
		},
	}
}

func expectedBaseServerConfig() *pb.BaseServerConfig {
	priority := int32(7)
	return &pb.BaseServerConfig{
		Name:       "release-smoke-group",
		Type:       pb.ServerType_SERVER_TYPE_SERVER,
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 20,
		Tags:       []string{"release-smoke"},
		Properties: map[string]string{"motd": "release-smoke"},
		Workflows:  &pb.WorkflowConfig{When: &pb.WorkflowTriggers{}},
		SourceConfig: &pb.SourceConfig{
			SourceType: pb.SourceType_SOURCE_TYPE_IMAGE,
			Source: &pb.SourceConfig_Image{
				Image: &pb.ImageConfig{
					Image: "ghcr.io/simplecloud/release-smoke:latest",
				},
			},
		},
		Active:   true,
		Priority: &priority,
	}
}

func driveObservedLifecycle(
	t testing.TB,
	ctx context.Context,
	database testsupport.DBTX,
	fake *testsupport.FakeServerhost,
	serverID string,
) {
	t.Helper()
	if err := fake.PublishStarting(ctx, &pb.InternalServerStartingEvent{
		ServerId: serverID,
		Ip:       "127.0.0.1",
		Port:     25565,
	}); err != nil {
		t.Fatal(err)
	}
	if err := waitForServerState(ctx, database, serverID, util.ServerStateStarting); err != nil {
		t.Fatal(err)
	}
	assertObservedServerEndpoint(t, ctx, database, serverID)
	ack, err := fake.SendStatus(ctx, &pb.ServerStatusEvent{
		ServerId: serverID,
		Ping:     &pb.PingStatus{Successful: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ack.Accepted || ack.ServerId != serverID {
		t.Fatalf("status acknowledgment = %v; want accepted for %s", ack, serverID)
	}
	if err := waitForServerState(ctx, database, serverID, util.ServerStateAvailable); err != nil {
		t.Fatal(err)
	}
}

func assertObservedServerEndpoint(
	t testing.TB,
	ctx context.Context,
	database testsupport.DBTX,
	serverID string,
) {
	t.Helper()
	var ip *string
	var port *int64
	if err := database.QueryRow(
		ctx, "SELECT ip, port FROM servers WHERE id = $1", serverID,
	).Scan(&ip, &port); err != nil {
		t.Fatal(err)
	}
	if ip == nil || *ip != "127.0.0.1" || port == nil || *port != 25565 {
		t.Errorf("observed endpoint = %v:%v; want 127.0.0.1:25565", ip, port)
	}
}

func deactivateServerGroup(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	credential networkCredential,
	serverGroupID string,
) {
	t.Helper()
	var response models.UpdateServerGroupResponse
	url := process.baseURL + "/v0/server-groups?server_group_id=" + serverGroupID
	if err := requestJSON(
		ctx, http.MethodPatch, url, scopedHeaders(credential),
		map[string]bool{"active": false}, http.StatusOK, &response,
	); err != nil {
		t.Fatal(err)
	}
	if response.Active {
		t.Fatalf("patched server group remains active: %+v", response)
	}
}

func assertExactStopRequest(
	t testing.TB,
	command testsupport.ServerhostCommand,
	networkID string,
	serverID string,
) {
	t.Helper()
	wantSubject := fmt.Sprintf("%s.server.%s.stop", networkID, serverID)
	if command.Subject != wantSubject {
		t.Errorf("stop subject = %q; want %q", command.Subject, wantSubject)
	}
	if command.Stop == nil || command.Stop.ServerID != serverID {
		t.Errorf("decoded stop = %+v; want server ID %s", command.Stop, serverID)
	}
	if len(command.Payload) != 0 || len(command.Stop.Payload) != 0 {
		t.Errorf("stop payload = %x/%x; want exact empty wire payload", command.Payload, command.Stop.Payload)
	}
}

func assertNoDuplicateCommands(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	fake *testsupport.FakeServerhost,
) {
	t.Helper()
	initialTicks := process.logCount(`"msg":"reconciler_tick"`)
	if err := process.waitForLogCount(
		ctx, initialTicks+2, `"msg":"reconciler_tick"`,
	); err != nil {
		t.Fatal(err)
	}
	if got := len(fake.Received(testsupport.ServerhostCommandStop)); got != 1 {
		t.Errorf("stop command count after two further reconciliations = %d; want 1", got)
	}
	if got := len(fake.Received(testsupport.ServerhostCommandStart)); got != 0 {
		t.Errorf("unexpected start command count after rebind = %d; want 0", got)
	}
}
