package web

import (
	"encoding/json"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
)

// Helper functions for converting database models to response models
func (s *HTTPNetworkScopedRequest) convertServerGroupToResponse(serverGroup db.ServerGroup) (models.CreateServerGroupResponse, error) {
	var properties map[string]interface{}
	var deploymentConfig models.DeploymentConfig
	var workflowsConfig models.WorkflowsConfig
	var scalingConfig models.ScalingConfig

	if err := json.Unmarshal(serverGroup.Properties, &properties); err != nil {
		return models.CreateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.DeploymentConfig, &deploymentConfig); err != nil {
		return models.CreateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.CreateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.ScalingConfig, &scalingConfig); err != nil {
		return models.CreateServerGroupResponse{}, err
	}

	var source models.SourceConfig
	source.Type = serverGroup.SourceType

	if serverGroup.BlueprintID.Valid {
		id := serverGroup.BlueprintID.String()
		source.Blueprint = &id
	}

	if serverGroup.Image.Valid {
		source.Image = &serverGroup.Image.String
	}

	return models.CreateServerGroupResponse{
		ServerGroupID: serverGroup.ID.String(),
		Name:          serverGroup.Name,
		Type:          serverGroup.Type,
		MinMemory:     int(serverGroup.MinMemory),
		MaxMemory:     int(serverGroup.MaxMemory),
		MaxPlayers:    int(serverGroup.MaxPlayers),
		Priority:      int(serverGroup.Priority),
		Tags:          serverGroup.Tags,
		Properties:    properties,
		Deployment:    deploymentConfig,
		Scaling:       scalingConfig,
		Workflows:     workflowsConfig,
		Source:        source,
		Active:        serverGroup.Active,
		CreatedAt:     formatTimestamptz(serverGroup.CreatedAt),
		UpdatedAt:     formatTimestamptz(serverGroup.UpdatedAt),
	}, nil
}

func (s *HTTPNetworkScopedRequest) convertServerGroupToUpdateResponse(serverGroup db.ServerGroup) (models.UpdateServerGroupResponse, error) {
	var properties map[string]interface{}
	var deploymentConfig models.DeploymentConfig
	var workflowsConfig models.WorkflowsConfig
	var scalingConfig models.ScalingConfig

	if err := json.Unmarshal(serverGroup.Properties, &properties); err != nil {
		return models.UpdateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.DeploymentConfig, &deploymentConfig); err != nil {
		return models.UpdateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.UpdateServerGroupResponse{}, err
	}
	if err := json.Unmarshal(serverGroup.ScalingConfig, &scalingConfig); err != nil {
		return models.UpdateServerGroupResponse{}, err
	}

	var source models.SourceConfig
	source.Type = serverGroup.SourceType

	if serverGroup.BlueprintID.Valid {
		id := serverGroup.BlueprintID.String()
		source.Blueprint = &id
	}

	if serverGroup.Image.Valid {
		source.Image = &serverGroup.Image.String
	}

	return models.UpdateServerGroupResponse{
		ServerGroupID: serverGroup.ID.String(),
		Name:          serverGroup.Name,
		Type:          serverGroup.Type,
		MinMemory:     int(serverGroup.MinMemory),
		MaxMemory:     int(serverGroup.MaxMemory),
		MaxPlayers:    int(serverGroup.MaxPlayers),
		Priority:      int(serverGroup.Priority),
		Tags:          serverGroup.Tags,
		Properties:    properties,
		Deployment:    deploymentConfig,
		Scaling:       scalingConfig,
		Workflows:     workflowsConfig,
		Source:        source,
		Active:        serverGroup.Active,
		CreatedAt:     formatTimestamptz(serverGroup.CreatedAt),
		UpdatedAt:     formatTimestamptz(serverGroup.UpdatedAt),
	}, nil
}

func (s *HTTPNetworkScopedRequest) convertServerGroupToSummary(serverGroup db.ServerGroup) (models.ServerGroupSummary, error) {
	var properties map[string]interface{}
	var deploymentConfig models.DeploymentConfig
	var workflowsConfig models.WorkflowsConfig
	var scalingConfig models.ScalingConfig

	if err := json.Unmarshal(serverGroup.Properties, &properties); err != nil {
		return models.ServerGroupSummary{}, err
	}
	if err := json.Unmarshal(serverGroup.DeploymentConfig, &deploymentConfig); err != nil {
		return models.ServerGroupSummary{}, err
	}
	if err := json.Unmarshal(serverGroup.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.ServerGroupSummary{}, err
	}
	if err := json.Unmarshal(serverGroup.ScalingConfig, &scalingConfig); err != nil {
		return models.ServerGroupSummary{}, err
	}

	var source models.SourceConfig
	source.Type = serverGroup.SourceType

	if serverGroup.BlueprintID.Valid {
		id := serverGroup.BlueprintID.String()
		source.Blueprint = &id
	}

	if serverGroup.Image.Valid {
		source.Image = &serverGroup.Image.String
	}

	return models.ServerGroupSummary{
		ServerGroupID: serverGroup.ID.String(),
		Name:          serverGroup.Name,
		Type:          serverGroup.Type,
		MinMemory:     int(serverGroup.MinMemory),
		MaxMemory:     int(serverGroup.MaxMemory),
		MaxPlayers:    int(serverGroup.MaxPlayers),
		Priority:      int(serverGroup.Priority),
		Tags:          serverGroup.Tags,
		Properties:    properties,
		Deployment:    deploymentConfig,
		Scaling:       scalingConfig,
		Workflows:     workflowsConfig,
		Source:        source,
		Active:        serverGroup.Active,
		CreatedAt:     formatTimestamptz(serverGroup.CreatedAt),
		UpdatedAt:     formatTimestamptz(serverGroup.UpdatedAt),
	}, nil
}

// Helper function to convert string pointer to string
func stringPtrToString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Helper function to convert database ServerGroup to proto ServerGroupConfig
func (s *HTTPNetworkScopedRequest) convertServerGroupToProtoConfig(serverGroup db.ServerGroup) (*pb.ServerGroupConfig, error) {
	decoded, err := decodeServerGroupProtoConfigs(serverGroup)
	if err != nil {
		return nil, err
	}

	baseConfig := &pb.BaseServerConfig{
		Name:         serverGroup.Name,
		Type:         mapServerGroupType(serverGroup.Type),
		MinMemory:    serverGroup.MinMemory,
		MaxMemory:    serverGroup.MaxMemory,
		MaxPlayers:   serverGroup.MaxPlayers,
		Tags:         serverGroup.Tags,
		Properties:   mapServerGroupProperties(decoded.properties),
		Workflows:    mapServerGroupWorkflows(decoded.workflows),
		SourceConfig: mapServerGroupSource(serverGroup),
		Active:       serverGroup.Active,
		Priority:     &serverGroup.Priority,
	}

	return &pb.ServerGroupConfig{
		BaseConfig: baseConfig,
		Deployment: mapServerGroupDeployment(decoded.deployment),
		Scaling:    mapServerGroupScaling(decoded.scaling),
	}, nil
}

type serverGroupProtoConfigs struct {
	properties map[string]interface{}
	deployment models.DeploymentConfig
	workflows  models.WorkflowsConfig
	scaling    models.ScalingConfig
}

func decodeServerGroupProtoConfigs(serverGroup db.ServerGroup) (serverGroupProtoConfigs, error) {
	var decoded serverGroupProtoConfigs
	if err := json.Unmarshal(serverGroup.Properties, &decoded.properties); err != nil {
		decoded.properties = make(map[string]interface{})
	}
	if err := json.Unmarshal(serverGroup.DeploymentConfig, &decoded.deployment); err != nil {
		return serverGroupProtoConfigs{}, err
	}
	if err := json.Unmarshal(serverGroup.WorkflowsConfig, &decoded.workflows); err != nil {
		decoded.workflows = models.WorkflowsConfig{}
	}
	if err := json.Unmarshal(serverGroup.ScalingConfig, &decoded.scaling); err != nil {
		return serverGroupProtoConfigs{}, err
	}
	return decoded, nil
}

func mapServerGroupProperties(properties map[string]interface{}) map[string]string {
	mapped := make(map[string]string)
	for key, value := range properties {
		if stringValue, ok := value.(string); ok {
			mapped[key] = stringValue
			continue
		}
		jsonValue, err := json.Marshal(value)
		if err != nil {
			mapped[key] = ""
			continue
		}
		mapped[key] = string(jsonValue)
	}
	return mapped
}

func mapServerGroupDeployment(config models.DeploymentConfig) *pb.DeploymentConfig {
	hosts := make([]*pb.DeploymentHost, 0, len(config.Hosts))
	for _, host := range config.Hosts {
		hosts = append(hosts, &pb.DeploymentHost{
			Name:     host.Name,
			Priority: int32(host.Priority),
		})
	}
	return &pb.DeploymentConfig{
		Strategy: mapServerGroupDeploymentStrategy(config.Strategy),
		Hosts:    hosts,
	}
}

func mapServerGroupDeploymentStrategy(strategy string) pb.DeploymentStrategy {
	switch strategy {
	case "whitelist":
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST
	case "blacklist":
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_BLACKLIST
	default:
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED
	}
}

func mapServerGroupScaling(config models.ScalingConfig) *pb.ScalingConfig {
	return &pb.ScalingConfig{
		MinServers:      int32(config.MinServers),
		MaxServers:      int32(config.MaxServers),
		ScalingMode:     mapServerGroupScalingMode(config.ScalingMode),
		AvailableSlots:  int32(config.AvailableSlots),
		PlayerThreshold: config.PlayerThreshold,
		ScaleDown: &pb.ScaleDownConfig{
			IdleTime:      config.ScaleDown.IdleTime,
			IgnorePlayers: config.ScaleDown.IgnorePlayers,
		},
	}
}

func mapServerGroupScalingMode(mode models.ScalingMode) pb.ScalingMode {
	switch mode {
	case models.ScalingModeSlots:
		return pb.ScalingMode_SCALING_MODE_SLOTS
	case models.ScalingModeServers:
		return pb.ScalingMode_SCALING_MODE_SERVER
	default:
		return pb.ScalingMode_SCALING_MODE_UNSPECIFIED
	}
}

func mapServerGroupWorkflows(config models.WorkflowsConfig) *pb.WorkflowConfig {
	return &pb.WorkflowConfig{
		When: &pb.WorkflowTriggers{
			Start: config.When.Start,
			Stop:  config.When.Stop,
		},
		Manual: config.Manual,
	}
}

func mapServerGroupSource(serverGroup db.ServerGroup) *pb.SourceConfig {
	switch {
	case serverGroup.SourceType == util.SourceTypeBlueprint && serverGroup.BlueprintID.Valid:
		return &pb.SourceConfig{
			SourceType: pb.SourceType_SOURCE_TYPE_BLUEPRINT,
			Source: &pb.SourceConfig_Blueprint{
				Blueprint: &pb.BlueprintConfig{
					BlueprintId: serverGroup.BlueprintID.String(),
				},
			},
		}
	case serverGroup.SourceType == util.SourceTypeImage && serverGroup.Image.Valid:
		return &pb.SourceConfig{
			SourceType: pb.SourceType_SOURCE_TYPE_IMAGE,
			Source: &pb.SourceConfig_Image{
				Image: &pb.ImageConfig{
					Image: serverGroup.Image.String,
				},
			},
		}
	default:
		return &pb.SourceConfig{
			SourceType: pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
		}
	}
}

func mapServerGroupType(serverType string) pb.ServerType {
	switch serverType {
	case "SERVER":
		return pb.ServerType_SERVER_TYPE_SERVER
	case "PROXY":
		return pb.ServerType_SERVER_TYPE_PROXY
	default:
		return pb.ServerType_SERVER_TYPE_UNSPECIFIED
	}
}

// @Summary Stop all servers in a group
// @Description Force stop all servers in a server group, ignoring minimum count
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param X-Network-Credential header string true "Network Credential (network password or JWT)"
// @Param server_group_id query string true "Server Group ID"
// @Success 200 {object} models.StopAllServersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
