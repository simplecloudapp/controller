package server

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/pgutil"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"fmt"
	"strings"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// StartRequestAndHost pairs a server start request with its destination host.
type StartRequestAndHost struct {
	Request *pb.StartServerRequest
	Host    *db.Serverhost
}

// ConvertStateStringToProto maps a stored server state to its protocol representation.
func ConvertStateStringToProto(state string) pb.ServerState {
	switch state {
	case util.ServerStateQueued:
		return pb.ServerState_SERVER_STATE_PREPARING
	case util.ServerStatePreparing:
		return pb.ServerState_SERVER_STATE_PREPARING
	case util.ServerStateStarting:
		return pb.ServerState_SERVER_STATE_STARTING
	case util.ServerStateAvailable:
		return pb.ServerState_SERVER_STATE_AVAILABLE
	case util.ServerStateIngame:
		return pb.ServerState_SERVER_STATE_INGAME
	case util.ServerStateStopping:
		return pb.ServerState_SERVER_STATE_STOPPING
	case util.ServerStateCleanup:
		return pb.ServerState_SERVER_STATE_STOPPING
	case util.ServerStateStopped:
		return pb.ServerState_SERVER_STATE_UNSPECIFIED
	default:
		return pb.ServerState_SERVER_STATE_UNSPECIFIED
	}
}

// FetchAndConvertBlueprint loads a blueprint and converts it to protocol configuration.
func FetchAndConvertBlueprint(ctx context.Context, scope dbscope.NetworkQueries, blueprintID pgtype.UUID) (*pb.BlueprintConfig, error) {
	if !blueprintID.Valid {
		return nil, nil
	}

	blueprint, err := scope.GetBlueprint(ctx, blueprintID)
	if err != nil {
		return nil, err
	}

	var runtimeConfig map[string]interface{}
	if blueprint.RuntimeConfig != nil {
		if err := json.Unmarshal(blueprint.RuntimeConfig, &runtimeConfig); err != nil {
			runtimeConfig = make(map[string]interface{})
		}
	}

	runtimeType := pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED
	runtimeWith := make(map[string]string)

	if runtimeConfig != nil {
		if rt, ok := runtimeConfig["type"].(string); ok {
			switch strings.ToUpper(rt) {
			case "JAVA":
				runtimeType = pb.RuntimeType_RUNTIME_TYPE_JAVA
			case "BINARY":
				runtimeType = pb.RuntimeType_RUNTIME_TYPE_BINARY
			}
		}
		if with, ok := runtimeConfig["with"].(map[string]interface{}); ok {
			for key, value := range with {
				// Config updates have historically omitted null runtime options.
				if value != nil {
					runtimeWith[key] = convertRuntimeValueToString(value)
				}
			}
		}
	}

	return &pb.BlueprintConfig{
		BlueprintId:      blueprint.ID.String(),
		Name:             blueprint.Name,
		Configurator:     blueprint.Configurator,
		MinecraftVersion: blueprint.MinecraftVersion,
		ServerUrl:        blueprint.ServerUrl,
		ServerSoftware:   blueprint.ServerSoftware,
		SoftwareVersion:  blueprint.SoftwareVersion,
		Runtime: &pb.RuntimeConfig{
			Type: runtimeType,
			With: runtimeWith,
		},
		WorkflowSteps: blueprint.WorkflowSteps,
	}, nil
}

// FetchAndConvertServerGroupConfig converts stored group and server values to protocol configuration.
func FetchAndConvertServerGroupConfig(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, serverGroup *db.ServerGroup) (*pb.ServerGroupConfig, error) {
	minMemory, maxMemory, maxPlayers, propertiesMap := resolveServerGroupBaseConfigValues(server, serverGroup)

	workflows, err := convertWorkflowsConfig(serverGroup.WorkflowsConfig, "server group workflows config")
	if err != nil {
		return nil, err
	}

	sourceConfig, err := fetchAndConvertSourceConfig(ctx, scope, selectSourceConfig(
		serverGroup.SourceType,
		serverGroup.BlueprintID,
		serverGroup.Image,
	))
	if err != nil {
		return nil, err
	}

	deployment, err := convertDeploymentConfig(serverGroup.DeploymentConfig)
	if err != nil {
		return nil, err
	}

	scaling, err := convertScalingConfig(serverGroup.ScalingConfig)
	if err != nil {
		return nil, err
	}

	pluginAssignments, err := scope.GetPluginAssignmentsForServerGroup(ctx, serverGroup.ID)
	if err != nil {
		reportConfigEnrichmentWarning(ctx, "server_group_plugins", serverGroup.ID.String(), err)
		pluginAssignments = nil
	}

	baseConfig := &pb.BaseServerConfig{
		Name:         serverGroup.Name,
		Type:         convertServerType(serverGroup.Type),
		MinMemory:    minMemory,
		MaxMemory:    maxMemory,
		MaxPlayers:   maxPlayers,
		Tags:         serverGroup.Tags,
		Properties:   propertiesMap,
		Workflows:    workflows,
		SourceConfig: sourceConfig,
		Plugins:      mapGroupPluginsForConfig(pluginAssignments),
		Active:       serverGroup.Active,
		Priority:     &serverGroup.Priority,
	}

	return &pb.ServerGroupConfig{
		BaseConfig: baseConfig,
		Deployment: deployment,
		Scaling:    scaling,
	}, nil
}

// FetchAndConvertPersistentServerConfig converts stored persistent-server values to protocol configuration.
func FetchAndConvertPersistentServerConfig(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, persistentServer *db.PersistentServer) (*pb.PersistentServerConfig, error) {
	minMemory, maxMemory, maxPlayers, propertiesMap := resolvePersistentServerBaseConfigValues(server, persistentServer)

	workflows, err := convertWorkflowsConfig(persistentServer.WorkflowsConfig, "persistent server workflows config")
	if err != nil {
		return nil, err
	}

	sourceConfig, err := fetchAndConvertSourceConfig(ctx, scope, selectSourceConfig(
		persistentServer.SourceType,
		persistentServer.BlueprintID,
		persistentServer.Image,
	))
	if err != nil {
		return nil, err
	}

	pluginAssignments, err := scope.GetPluginAssignmentsForPersistentServer(ctx, persistentServer.ID)
	if err != nil {
		reportConfigEnrichmentWarning(ctx, "persistent_server_plugins", persistentServer.ID.String(), err)
		pluginAssignments = nil
	}

	baseConfig := &pb.BaseServerConfig{
		Name:         persistentServer.Name,
		Type:         convertServerType(strings.ToUpper(persistentServer.Type)),
		MinMemory:    minMemory,
		MaxMemory:    maxMemory,
		MaxPlayers:   maxPlayers,
		Tags:         persistentServer.Tags,
		Properties:   propertiesMap,
		Workflows:    workflows,
		SourceConfig: sourceConfig,
		Plugins:      mapPersistentPluginsForConfig(pluginAssignments),
		Active:       persistentServer.Active,
		Priority:     &persistentServer.Priority,
	}

	deploymentHost := ""
	if persistentServer.ServerhostID.Valid {
		deploymentHost = persistentServer.ServerhostID.String()
	}

	return &pb.PersistentServerConfig{
		BaseConfig:     baseConfig,
		DeploymentHost: deploymentHost,
	}, nil
}

type sourceConfigSelection struct {
	sourceType  pb.SourceType
	blueprintID pgtype.UUID
	image       string
}

func selectSourceConfig(sourceType string, blueprintID pgtype.UUID, image pgtype.Text) sourceConfigSelection {
	switch {
	case sourceType == util.SourceTypeBlueprint && blueprintID.Valid:
		return sourceConfigSelection{
			sourceType:  pb.SourceType_SOURCE_TYPE_BLUEPRINT,
			blueprintID: blueprintID,
		}
	case sourceType == util.SourceTypeImage && image.Valid:
		return sourceConfigSelection{
			sourceType: pb.SourceType_SOURCE_TYPE_IMAGE,
			image:      image.String,
		}
	default:
		return sourceConfigSelection{
			sourceType: pb.SourceType_SOURCE_TYPE_UNSPECIFIED,
		}
	}
}

func fetchAndConvertSourceConfig(
	ctx context.Context,
	scope dbscope.NetworkQueries,
	selection sourceConfigSelection,
) (*pb.SourceConfig, error) {
	switch selection.sourceType {
	case pb.SourceType_SOURCE_TYPE_BLUEPRINT:
		blueprintConfig, err := FetchAndConvertBlueprint(ctx, scope, selection.blueprintID)
		if err != nil {
			return nil, fmt.Errorf("fetch blueprint config: %w", err)
		}
		if blueprintConfig == nil {
			blueprintConfig = &pb.BlueprintConfig{
				BlueprintId: selection.blueprintID.String(),
			}
		}
		return &pb.SourceConfig{
			SourceType: selection.sourceType,
			Source: &pb.SourceConfig_Blueprint{
				Blueprint: blueprintConfig,
			},
		}, nil
	case pb.SourceType_SOURCE_TYPE_IMAGE:
		return &pb.SourceConfig{
			SourceType: selection.sourceType,
			Source: &pb.SourceConfig_Image{
				Image: &pb.ImageConfig{
					Image: selection.image,
				},
			},
		}, nil
	case pb.SourceType_SOURCE_TYPE_UNSPECIFIED:
		return &pb.SourceConfig{
			SourceType: selection.sourceType,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported source type: %s", selection.sourceType)
	}
}

func convertWorkflowsConfig(raw []byte, configName string) (*pb.WorkflowConfig, error) {
	var config models.WorkflowsConfig
	if err := decodeConfig(raw, configName, &config); err != nil {
		return nil, err
	}

	if config.When.Start == nil && config.When.Stop == nil && len(config.Manual) == 0 {
		return nil, nil
	}

	return &pb.WorkflowConfig{
		When: &pb.WorkflowTriggers{
			Start: config.When.Start,
			Stop:  config.When.Stop,
		},
		Manual: config.Manual,
	}, nil
}

func convertDeploymentConfig(raw []byte) (*pb.DeploymentConfig, error) {
	var config models.DeploymentConfig
	if err := decodeConfig(raw, "server group deployment config", &config); err != nil {
		return nil, err
	}

	strategy := pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_UNSPECIFIED
	switch config.Strategy {
	case "whitelist":
		strategy = pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_WHITELIST
	case "blacklist":
		strategy = pb.DeploymentStrategy_DEPLOYMENT_STRATEGY_BLACKLIST
	}

	hosts := make([]*pb.DeploymentHost, 0, len(config.Hosts))
	for _, host := range config.Hosts {
		hosts = append(hosts, &pb.DeploymentHost{
			Name:     host.Name,
			Priority: int32(host.Priority),
		})
	}

	return &pb.DeploymentConfig{
		Strategy: strategy,
		Hosts:    hosts,
	}, nil
}

func convertScalingConfig(raw []byte) (*pb.ScalingConfig, error) {
	var config models.ScalingConfig
	if err := decodeConfig(raw, "server group scaling config", &config); err != nil {
		return nil, err
	}

	mode := pb.ScalingMode_SCALING_MODE_UNSPECIFIED
	switch config.ScalingMode {
	case models.ScalingModeSlots:
		mode = pb.ScalingMode_SCALING_MODE_SLOTS
	case models.ScalingModeServers:
		mode = pb.ScalingMode_SCALING_MODE_SERVER
	}

	return &pb.ScalingConfig{
		MinServers:      int32(config.MinServers),
		MaxServers:      int32(config.MaxServers),
		ScalingMode:     mode,
		AvailableSlots:  int32(config.AvailableSlots),
		PlayerThreshold: config.PlayerThreshold,
		ScaleDown: &pb.ScaleDownConfig{
			IdleTime:      config.ScaleDown.IdleTime,
			IgnorePlayers: config.ScaleDown.IgnorePlayers,
		},
	}, nil
}

func decodeConfig(raw []byte, configName string, destination interface{}) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, destination); err != nil {
		return fmt.Errorf("decode %s: %w", configName, err)
	}
	return nil
}

func convertServerType(serverType string) pb.ServerType {
	switch serverType {
	case "SERVER":
		return pb.ServerType_SERVER_TYPE_SERVER
	case "PROXY":
		return pb.ServerType_SERVER_TYPE_PROXY
	default:
		return pb.ServerType_SERVER_TYPE_UNSPECIFIED
	}
}

func resolveServerGroupBaseConfigValues(server *db.Server, serverGroup *db.ServerGroup) (int32, int32, int32, map[string]string) {
	if server == nil {
		return serverGroup.MinMemory, serverGroup.MaxMemory, serverGroup.MaxPlayers, convertJSONPropertiesToStringMap(serverGroup.Properties, "null")
	}

	return int32(server.MinMemory), int32(server.MaxMemory), int32(server.MaxPlayers), convertJSONPropertiesToStringMap(server.Properties, "null")
}

func resolvePersistentServerBaseConfigValues(server *db.Server, persistentServer *db.PersistentServer) (int32, int32, int32, map[string]string) {
	if server == nil {
		return persistentServer.MinMemory, persistentServer.MaxMemory, persistentServer.MaxPlayers, convertJSONPropertiesToStringMap(persistentServer.Properties, "null")
	}

	return int32(server.MinMemory), int32(server.MaxMemory), int32(server.MaxPlayers), convertJSONPropertiesToStringMap(server.Properties, "null")
}

// convertRuntimeValueToString preserves strings and encodes other JSON values.
// Start requests retain an empty string for null; update callers omit null keys.
func convertRuntimeValueToString(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		if jsonBytes, err := json.Marshal(v); err == nil {
			return string(jsonBytes)
		}
		return fmt.Sprintf("%v", v)
	}
}

// convertJSONPropertiesToStringMap uses the caller's boundary encoding for JSON null:
// start requests retain an empty string; updates retain the literal "null".
func convertJSONPropertiesToStringMap(raw []byte, nullValue string) map[string]string {
	propertiesMap := make(map[string]string)
	if len(raw) == 0 {
		return propertiesMap
	}

	var properties map[string]interface{}
	if err := json.Unmarshal(raw, &properties); err != nil || properties == nil {
		return propertiesMap
	}

	for k, v := range properties {
		if v == nil {
			propertiesMap[k] = nullValue
			continue
		}
		if str, ok := v.(string); ok {
			propertiesMap[k] = str
			continue
		}
		if jsonBytes, err := json.Marshal(v); err == nil {
			propertiesMap[k] = string(jsonBytes)
			continue
		}
		propertiesMap[k] = ""
	}

	return propertiesMap
}

func mapGroupPluginsForConfig(rows []db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow) []*pb.Plugin {
	plugins := make([]*pb.Plugin, 0, len(rows))
	for _, row := range rows {
		plugins = append(plugins, &pb.Plugin{
			Id:          row.PluginID.String(),
			Name:        row.PluginName,
			SourceType:  row.SourceType,
			SourceValue: row.SourceValue,
			Version:     pgutil.TextPtr(row.Version),
			Required:    row.Required,
		})
	}
	return plugins
}

func mapPersistentPluginsForConfig(rows []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow) []*pb.Plugin {
	plugins := make([]*pb.Plugin, 0, len(rows))
	for _, row := range rows {
		plugins = append(plugins, &pb.Plugin{
			Id:          row.PluginID.String(),
			Name:        row.PluginName,
			SourceType:  row.SourceType,
			SourceValue: row.SourceValue,
			Version:     pgutil.TextPtr(row.Version),
			Required:    row.Required,
		})
	}
	return plugins
}

func reportConfigEnrichmentWarning(ctx context.Context, kind string, resourceID string, err error) {
	if err == nil {
		return
	}

	if event := wideevent.FromContext(ctx); event != nil {
		event.Add(
			zap.Bool("config_enrichment_warning", true),
			zap.String("config_warning_kind", kind),
			zap.String("config_warning_resource_id", resourceID),
			zap.NamedError("config_warning_error", err),
		)
		return
	}

	logger.Warn(
		"config enrichment warning",
		zap.String("kind", kind),
		zap.String("resource_id", resourceID),
		zap.Error(err),
	)
}

// Configs contains the protocol configurations resolved for a server.
type Configs struct {
	Base       *pb.BaseServerConfig
	Group      *pb.ServerGroupConfig
	Persistent *pb.PersistentServerConfig
}

// FetchConfigs resolves protocol configuration for a group or persistent server.
func FetchConfigs(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server) (*Configs, error) {
	if server.ServerGroupID.Valid {
		serverGroup, err := scope.GetServerGroup(ctx, server.ServerGroupID)
		if err != nil {
			return nil, fmt.Errorf("fetch server group: %w", err)
		}
		groupConfig, err := FetchAndConvertServerGroupConfig(ctx, scope, server, &serverGroup)
		if err != nil {
			return nil, fmt.Errorf("convert server group config: %w", err)
		}
		if groupConfig == nil {
			return nil, nil
		}
		return &Configs{
			Base:  groupConfig.BaseConfig,
			Group: groupConfig,
		}, nil
	}

	if server.PersistentServerID.Valid {
		persistentServer, err := scope.GetPersistentServer(ctx, server.PersistentServerID)
		if err != nil {
			return nil, fmt.Errorf("fetch persistent server: %w", err)
		}
		psConfig, err := FetchAndConvertPersistentServerConfig(ctx, scope, server, &persistentServer)
		if err != nil {
			return nil, fmt.Errorf("convert persistent server config: %w", err)
		}
		if psConfig == nil {
			return nil, nil
		}
		return &Configs{
			Base:       psConfig.BaseConfig,
			Persistent: psConfig,
		}, nil
	}

	return nil, nil
}
