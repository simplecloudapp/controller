package server

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/pgutil"
	"encoding/json"
	"fmt"
	"strings"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"

	"github.com/jackc/pgx/v5/pgtype"
)

// RequestCreator builds serverhost start requests from stored server configuration.
type RequestCreator struct {
	networkInfo *util.NetworkInfo
}

// NewRequestCreator creates a start-request builder for a network.
func NewRequestCreator(networkInfo *util.NetworkInfo) *RequestCreator {
	return &RequestCreator{
		networkInfo: networkInfo,
	}
}

// CreateStartRequestForPersistentServer builds a start request for a persistent server.
func (c *RequestCreator) CreateStartRequestForPersistentServer(server *db.Server, persistentServer *db.PersistentServer) (*pb.StartServerRequest, error) {
	properties := convertJSONPropertiesToStringMap(server.Properties, "")

	var workflows *pb.WorkflowConfig
	if persistentServer.WorkflowsConfig != nil {
		workflows = &pb.WorkflowConfig{}
		if err := json.Unmarshal(persistentServer.WorkflowsConfig, workflows); err != nil {
			workflows = nil
		}
	}

	source, err := c.createSourceForPersistentServer(persistentServer)
	if err != nil {
		return nil, err
	}

	plugins := c.createPluginsForPersistentServer(persistentServer.ID)

	network := c.networkInfo.GetNetwork()
	return &pb.StartServerRequest{
		McNetworkId:        server.McNetworkID.String(),
		ServerId:           server.ID.String(),
		NumericalId:        server.NumericalID,
		Properties:         properties,
		NetworkDisplayName: network.DisplayName.String,
		NetworkSlug:        network.Name,
		ServerConfig: &pb.StartServerRequest_PersistentServer{
			PersistentServer: &pb.PersistentServerConfig{
				DeploymentHost: persistentServer.ServerhostID.String(),
				BaseConfig: &pb.BaseServerConfig{
					Name:         persistentServer.Name,
					Type:         c.convertTypeStringToType(persistentServer.Type),
					MinMemory:    int32(persistentServer.MinMemory),
					MaxMemory:    int32(persistentServer.MaxMemory),
					MaxPlayers:   int32(persistentServer.MaxPlayers),
					Tags:         persistentServer.Tags,
					Properties:   properties,
					Workflows:    workflows,
					SourceConfig: source,
					Plugins:      plugins,
					Active:       persistentServer.Active,
					Priority:     &persistentServer.Priority,
				},
			},
		},
	}, nil
}

// CreateStartRequestForGroup builds a start request for a server-group instance.
func (c *RequestCreator) CreateStartRequestForGroup(server *db.Server, group *db.ServerGroup) (*pb.StartServerRequest, error) {
	properties := convertJSONPropertiesToStringMap(server.Properties, "")

	serverGroupType := c.convertTypeStringToType(group.Type)

	var workflows = &pb.WorkflowConfig{}
	if group.WorkflowsConfig != nil {
		if err := json.Unmarshal(group.WorkflowsConfig, workflows); err != nil {
			workflows = nil
		}
	}

	source, err := c.createSourceForGroup(group)
	if err != nil {
		return nil, err
	}

	deploymentConfig, err := c.createDeploymentConfig(group)
	if err != nil {
		return nil, err
	}

	scalingConfig, err := c.createScalingConfig(group)
	if err != nil {
		return nil, err
	}

	plugins := c.createPluginsForGroup(group.ID)

	network := c.networkInfo.GetNetwork()
	return &pb.StartServerRequest{
		McNetworkId:        server.McNetworkID.String(),
		ServerId:           server.ID.String(),
		NumericalId:        server.NumericalID,
		Properties:         properties,
		NetworkDisplayName: network.DisplayName.String,
		NetworkSlug:        network.Name,
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: &pb.ServerGroupConfig{
				BaseConfig: &pb.BaseServerConfig{
					Name:         group.Name,
					Type:         serverGroupType,
					MinMemory:    int32(server.MinMemory),
					MaxMemory:    int32(server.MaxMemory),
					MaxPlayers:   int32(server.MaxPlayers),
					Tags:         group.Tags,
					Properties:   properties,
					Workflows:    workflows,
					SourceConfig: source,
					Plugins:      plugins,
					Active:       group.Active,
					Priority:     &group.Priority,
				},
				Deployment: deploymentConfig,
				Scaling:    scalingConfig,
			},
		},
	}, nil
}

func (c *RequestCreator) createScalingConfig(group *db.ServerGroup) (*pb.ScalingConfig, error) {
	var scalingConfig models.ScalingConfig
	if group.ScalingConfig != nil {
		err := json.Unmarshal(group.ScalingConfig, &scalingConfig)
		if err != nil {
			return nil, err
		}
	}

	return &pb.ScalingConfig{
		MinServers:      int32(scalingConfig.MinServers),
		MaxServers:      int32(scalingConfig.MaxServers),
		ScalingMode:     c.convertScalingModeToEnum(scalingConfig.ScalingMode),
		AvailableSlots:  int32(scalingConfig.AvailableSlots),
		PlayerThreshold: scalingConfig.PlayerThreshold,
		ScaleDown: &pb.ScaleDownConfig{
			IdleTime:      scalingConfig.ScaleDown.IdleTime,
			IgnorePlayers: scalingConfig.ScaleDown.IgnorePlayers,
		},
	}, nil
}

func (c *RequestCreator) convertScalingModeToEnum(mode models.ScalingMode) pb.ScalingMode {
	switch mode {
	case models.ScalingModeServers:
		return pb.ScalingMode_SCALING_MODE_SERVER
	case models.ScalingModeSlots:
		return pb.ScalingMode_SCALING_MODE_SLOTS
	default:
		return pb.ScalingMode_SCALING_MODE_UNSPECIFIED
	}
}

func (c *RequestCreator) createDeploymentConfig(group *db.ServerGroup) (*pb.DeploymentConfig, error) {
	var deploymentConfig models.DeploymentConfig
	err := json.Unmarshal(group.DeploymentConfig, &deploymentConfig)
	if err != nil {
		return nil, err
	}

	deploymentStrategy := c.convertDeploymentStrategyStringToEnum(deploymentConfig.Strategy)
	deploymentHosts, err := c.createDeploymentHosts(deploymentConfig)
	if err != nil {
		return nil, err
	}

	return &pb.DeploymentConfig{
		Strategy: deploymentStrategy,
		Hosts:    deploymentHosts,
	}, nil
}

func (c *RequestCreator) createDeploymentHosts(config models.DeploymentConfig) ([]*pb.DeploymentHost, error) {
	var hosts []*pb.DeploymentHost
	for _, h := range config.Hosts {
		hosts = append(hosts, &pb.DeploymentHost{
			Name:     h.Name,
			Priority: int32(h.Priority),
		})
	}
	return hosts, nil
}

func (c *RequestCreator) convertDeploymentStrategyStringToEnum(strategy string) pb.DeploymentStrategy {
	switch strategy {
	case "whitelist":
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST
	case "blacklist":
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_BLACKLIST
	default:
		return pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED
	}
}

func (c *RequestCreator) createSourceForGroup(group *db.ServerGroup) (*pb.SourceConfig, error) {
	if group.SourceType == util.SourceTypeBlueprint {
		return c.createSourceBlueprint(group.BlueprintID)
	}
	if group.SourceType == util.SourceTypeImage {
		return c.createSourceImage(group.Image.String)
	}
	return nil, fmt.Errorf("invalid source type: %s", group.SourceType)
}

func (c *RequestCreator) createSourceForPersistentServer(server *db.PersistentServer) (*pb.SourceConfig, error) {
	if server.SourceType == util.SourceTypeBlueprint {
		return c.createSourceBlueprint(server.BlueprintID)
	}
	if server.SourceType == util.SourceTypeImage {
		return c.createSourceImage(server.Image.String)
	}
	return nil, fmt.Errorf("invalid source type: %s", server.SourceType)
}

func (c *RequestCreator) createSourceImage(imageName string) (*pb.SourceConfig, error) {
	return &pb.SourceConfig{
		SourceType: pb.SourceType_SOURCE_TYPE_IMAGE,
		Source: &pb.SourceConfig_Image{
			Image: &pb.ImageConfig{
				Image: imageName,
			},
		},
	}, nil
}

func (c *RequestCreator) createSourceBlueprint(blueprintID pgtype.UUID) (*pb.SourceConfig, error) {
	blueprint := c.getBlueprintByID(blueprintID)
	if blueprint == nil {
		return nil, fmt.Errorf("blueprint with ID %s not found", blueprintID.String())
	}

	return &pb.SourceConfig{
		SourceType: pb.SourceType_SOURCE_TYPE_BLUEPRINT,
		Source: &pb.SourceConfig_Blueprint{
			Blueprint: &pb.BlueprintConfig{
				BlueprintId:      blueprint.ID.String(),
				Name:             blueprint.Name,
				Configurator:     blueprint.Configurator,
				MinecraftVersion: blueprint.MinecraftVersion,
				ServerUrl:        blueprint.ServerUrl,
				ServerSoftware:   blueprint.ServerSoftware,
				SoftwareVersion:  blueprint.SoftwareVersion,
				Runtime:          c.createRuntimeConfig(blueprint),
				WorkflowSteps:    blueprint.WorkflowSteps,
			},
		},
	}, nil
}

func (c *RequestCreator) createRuntimeConfig(blueprint *db.Blueprint) *pb.RuntimeConfig {
	var runtimeConfig models.RuntimeConfig
	if blueprint.RuntimeConfig != nil {
		if err := json.Unmarshal(blueprint.RuntimeConfig, &runtimeConfig); err != nil {
			return nil
		}
	}

	runtimeType := c.convertRuntimeConfigStringToType(runtimeConfig.Type)
	runtimeWith := make(map[string]string, len(runtimeConfig.With))
	for key, value := range runtimeConfig.With {
		runtimeWith[key] = convertRuntimeValueToString(value)
	}

	return &pb.RuntimeConfig{
		Type: runtimeType,
		With: runtimeWith,
	}
}

func (c *RequestCreator) convertRuntimeConfigStringToType(typeString string) pb.RuntimeType {
	switch strings.ToUpper(typeString) {
	case "JAVA":
		return pb.RuntimeType_RUNTIME_TYPE_JAVA
	case "BINARY":
		return pb.RuntimeType_RUNTIME_TYPE_BINARY
	default:
		return pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED
	}
}

func (c *RequestCreator) convertTypeStringToType(typeString string) pb.ServerType {
	switch typeString {
	case "PROXY":
		return pb.ServerType_SERVER_TYPE_PROXY
	case "SERVER":
		return pb.ServerType_SERVER_TYPE_SERVER
	default:
		return pb.ServerType_SERVER_TYPE_UNSPECIFIED
	}
}

func (c *RequestCreator) getBlueprintByID(blueprintID pgtype.UUID) *db.Blueprint {
	for _, blueprint := range c.networkInfo.GetBlueprints() {
		if blueprint.ID == blueprintID {
			return &blueprint
		}
	}
	return nil
}

func (c *RequestCreator) createPluginsForGroup(groupID pgtype.UUID) []*pb.Plugin {
	dbPlugins := c.networkInfo.GetResolvedPluginsForServerGroup(groupID)
	return c.convertPluginsToProto(dbPlugins)
}

func (c *RequestCreator) createPluginsForPersistentServer(persistentServerID pgtype.UUID) []*pb.Plugin {
	dbPlugins := c.networkInfo.GetResolvedPluginsForPersistentServer(persistentServerID)
	return c.convertPluginsToProto(dbPlugins)
}

func (c *RequestCreator) convertPluginsToProto(dbPlugins []util.ResolvedPlugin) []*pb.Plugin {
	var plugins []*pb.Plugin
	for _, dbPlugin := range dbPlugins {
		plugins = append(plugins, &pb.Plugin{
			Id:          dbPlugin.ID.String(),
			Name:        dbPlugin.Name,
			SourceType:  dbPlugin.SourceType,
			SourceValue: dbPlugin.SourceValue,
			Version:     pgutil.TextPtr(dbPlugin.Version),
			Required:    dbPlugin.Required,
		})
	}
	return plugins
}
