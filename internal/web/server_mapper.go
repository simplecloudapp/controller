package web

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"

	"github.com/jackc/pgx/v5/pgtype"
)

func formatOptionalTimestamp(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return formatTimestamp(value)
}

func (s *HTTPNetworkScopedRequest) convertServerToSummary(ctx context.Context, server db.Server) (models.ServerSummary, error) {
	core := serverSummaryCore{
		ID:                 server.ID,
		McNetworkID:        server.McNetworkID,
		ServerGroupID:      server.ServerGroupID,
		PersistentServerID: server.PersistentServerID,
		ServerhostID:       server.ServerhostID,
		NumericalID:        server.NumericalID,
		IP:                 server.Ip,
		Port:               server.Port,
		MinMemory:          server.MinMemory,
		MaxMemory:          server.MaxMemory,
		MaxPlayers:         server.MaxPlayers,
		Properties:         server.Properties,
		State:              server.State,
		CreatedAt:          server.CreatedAt,
		UpdatedAt:          server.UpdatedAt,
	}

	return s.buildServerSummary(ctx, core, nil)
}

func (s *HTTPNetworkScopedRequest) convertServerRowToSummary(ctx context.Context, row db.ListServersWithFiltersRow) (models.ServerSummary, error) {
	core, details := adaptListServersWithFiltersRow(row)
	return s.buildServerSummary(ctx, core, &details)
}

func (s *HTTPNetworkScopedRequest) convertServerWithDetailsToSummary(ctx context.Context, row db.GetServerWithDetailsRow) (models.ServerSummary, error) {
	core, details := adaptGetServerWithDetailsRow(row)
	return s.buildServerSummary(ctx, core, &details)
}

func (s *HTTPNetworkScopedRequest) buildServerSummary(
	ctx context.Context,
	core serverSummaryCore,
	details *serverSummaryDetails,
) (models.ServerSummary, error) {
	properties, err := pgutil.DecodeJSONObject(core.Properties, "server properties")
	if err != nil {
		return models.ServerSummary{}, err
	}

	serverID := core.ID.String()
	metrics, metricsFresh, err := cache.LoadFreshServerMetrics(ctx, s.metricsStore, serverID, currentTime(s.clock))
	if err != nil {
		return models.ServerSummary{}, err
	}

	var playerCount int64
	var cpuUsage, memoryUsage float64
	var lastActivity time.Time
	if metricsFresh {
		playerCount = metrics.PlayerCount
		cpuUsage = metrics.CPUUsage
		memoryUsage = metrics.MemoryUsage
		lastActivity = metrics.LastActivity
	}

	heapUsage, err := s.metricsStore.GetServerHeapUsage(ctx, serverID)
	if err != nil {
		return models.ServerSummary{}, err
	}

	summary := models.ServerSummary{
		ServerID:           serverID,
		NetworkID:          core.McNetworkID.String(),
		ServerGroupID:      pgutil.UUIDPtr(core.ServerGroupID),
		PersistentServerID: pgutil.UUIDPtr(core.PersistentServerID),
		ServerhostID:       pgutil.UUIDPtr(core.ServerhostID),
		NumericalID:        core.NumericalID,
		IP:                 pgutil.TextPtr(core.IP),
		Port:               pgutil.Int8Ptr(core.Port),
		MinMemory:          int(core.MinMemory),
		MaxMemory:          int(core.MaxMemory),
		MaxPlayers:         int(core.MaxPlayers),
		PlayerCount:        int(playerCount),
		State:              core.State,
		CPUUsage:           cpuUsage,
		MemoryUsage:        memoryUsage,
		HeapUsage:          heapUsage,
		Properties:         properties,
		LastActivity:       formatOptionalTimestamp(lastActivity),
		CreatedAt:          formatTimestamptz(core.CreatedAt),
		UpdatedAt:          formatTimestamptz(core.UpdatedAt),
	}

	if details == nil {
		return summary, nil
	}

	serverGroup, err := buildServerGroupInfo(*details)
	if err != nil {
		return models.ServerSummary{}, err
	}
	summary.ServerGroup = serverGroup

	persistentServer, err := buildPersistentServerInfo(*details)
	if err != nil {
		return models.ServerSummary{}, err
	}
	summary.PersistentServer = persistentServer

	return summary, nil
}

func buildServerGroupInfo(details serverSummaryDetails) (*models.ServerGroupInfo, error) {
	if !details.ServerGroupIDFull.Valid {
		return nil, nil
	}

	serverGroupProperties, err := pgutil.DecodeJSONObject(details.ServerGroupProperties, "server group properties")
	if err != nil {
		return nil, err
	}
	deploymentConfig, err := pgutil.DecodeJSONObject(details.ServerGroupDeploymentConfig, "server group deployment config")
	if err != nil {
		return nil, err
	}
	scalingConfig, err := pgutil.DecodeJSONObject(details.ServerGroupScalingConfig, "server group scaling config")
	if err != nil {
		return nil, err
	}
	workflowsConfig, err := pgutil.DecodeJSONObject(details.ServerGroupWorkflowsConfig, "server group workflows config")
	if err != nil {
		return nil, err
	}

	var sourceInfo *models.SourceInfo
	if details.ServerGroupSourceType.Valid {
		sourceType := details.ServerGroupSourceType.String
		sourceInfo = &models.SourceInfo{Type: &sourceType}

		if details.BlueprintIDFull.Valid {
			runtimeConfig, decodeErr := pgutil.DecodeJSONObject(details.BlueprintRuntimeConfig, "blueprint runtime config")
			if decodeErr != nil {
				return nil, decodeErr
			}

			blueprint := &models.BlueprintInfo{
				ID:               pgutil.UUIDPtr(details.BlueprintIDFull),
				Name:             pgutil.TextPtr(details.BlueprintName),
				Configurator:     pgutil.TextPtr(details.BlueprintConfigurator),
				MinecraftVersion: pgutil.TextPtr(details.BlueprintMinecraftVersion),
				ServerURL:        pgutil.TextPtr(details.BlueprintServerURL),
				ServerSoftware:   pgutil.TextPtr(details.BlueprintServerSoftware),
				SoftwareVersion:  pgutil.TextPtr(details.BlueprintSoftwareVersion),
				RuntimeConfig:    runtimeConfig,
				WorkflowSteps:    details.BlueprintWorkflowSteps,
				CreatedAt:        timestamptzPtr(details.BlueprintCreatedAt),
				UpdatedAt:        timestamptzPtr(details.BlueprintUpdatedAt),
			}
			sourceInfo.Blueprint = blueprint
		}

		if details.ServerGroupImage.Valid {
			image := details.ServerGroupImage.String
			sourceInfo.Image = &image
		}
	}

	return &models.ServerGroupInfo{
		ID:                 pgutil.UUIDPtr(details.ServerGroupIDFull),
		Name:               pgutil.TextPtr(details.ServerGroupName),
		Type:               pgutil.TextPtr(details.ServerGroupType),
		Tags:               details.ServerGroupTags,
		Properties:         serverGroupProperties,
		DeploymentStrategy: pgutil.TextPtr(details.ServerGroupDeploymentStrategy),
		DeploymentConfig:   deploymentConfig,
		ScalingConfig:      scalingConfig,
		WorkflowsConfig:    workflowsConfig,
		Source:             sourceInfo,
		CreatedAt:          timestamptzPtr(details.ServerGroupCreatedAt),
		UpdatedAt:          timestamptzPtr(details.ServerGroupUpdatedAt),
	}, nil
}

func buildPersistentServerInfo(details serverSummaryDetails) (*models.PersistentServerInfo, error) {
	if !details.PersistentServerIDFull.Valid {
		return nil, nil
	}

	persistentServerProperties, err := pgutil.DecodeJSONObject(details.PersistentServerProperties, "persistent server properties")
	if err != nil {
		return nil, err
	}

	workflows, err := decodeWorkflows(details.PersistentServerWorkflowsConfig, "persistent server workflows config")
	if err != nil {
		return nil, err
	}

	var source *models.SourceConfig
	if details.PersistentServerSourceType.Valid {
		sourceType := details.PersistentServerSourceType.String
		source = &models.SourceConfig{Type: sourceType}

		if details.PersistentServerBlueprintID.Valid {
			blueprintID := details.PersistentServerBlueprintID.String()
			source.Blueprint = &blueprintID
		}
		if details.PersistentServerImage.Valid {
			image := details.PersistentServerImage.String
			source.Image = &image
		}
	}

	return &models.PersistentServerInfo{
		ID:           pgutil.UUIDPtr(details.PersistentServerIDFull),
		Name:         pgutil.TextPtr(details.PersistentServerName),
		Type:         pgutil.TextPtr(details.PersistentServerType),
		MinMemory:    int4Ptr(details.PersistentServerMinMemory),
		MaxMemory:    int4Ptr(details.PersistentServerMaxMemory),
		MaxPlayers:   int4Ptr(details.PersistentServerMaxPlayers),
		Tags:         details.PersistentServerTags,
		Properties:   persistentServerProperties,
		ServerhostID: pgutil.UUIDPtr(details.PersistentServerServerhostID),
		Workflows:    workflows,
		Source:       source,
		Active:       boolPtr(details.PersistentServerActive),
		CreatedAt:    timestamptzPtr(details.PersistentServerCreatedAt),
		UpdatedAt:    timestamptzPtr(details.PersistentServerUpdatedAt),
	}, nil
}

func decodeWorkflows(raw []byte, fieldName string) (*models.WorkflowsConfig, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var workflows models.WorkflowsConfig
	if err := json.Unmarshal(raw, &workflows); err != nil {
		return nil, fmt.Errorf("failed to decode %s: %w", fieldName, err)
	}
	return &workflows, nil
}

func int4Ptr(value pgtype.Int4) *int {
	if !value.Valid {
		return nil
	}
	intValue := int(value.Int32)
	return &intValue
}

func boolPtr(value pgtype.Bool) *bool {
	if !value.Valid {
		return nil
	}
	boolValue := value.Bool
	return &boolValue
}

func adaptListServersWithFiltersRow(row db.ListServersWithFiltersRow) (serverSummaryCore, serverSummaryDetails) {
	core := serverSummaryCore{
		ID:                 row.ID,
		McNetworkID:        row.McNetworkID,
		ServerGroupID:      row.ServerGroupID,
		PersistentServerID: row.PersistentServerID,
		ServerhostID:       row.ServerhostID,
		NumericalID:        row.NumericalID,
		IP:                 row.Ip,
		Port:               row.Port,
		MinMemory:          row.MinMemory,
		MaxMemory:          row.MaxMemory,
		MaxPlayers:         row.MaxPlayers,
		Properties:         row.Properties,
		State:              row.State,
		CreatedAt:          row.CreatedAt,
		UpdatedAt:          row.UpdatedAt,
	}
	details := serverSummaryDetails{
		ServerGroupIDFull:             row.ServerGroupIDFull,
		ServerGroupName:               row.ServerGroupName,
		ServerGroupType:               row.ServerGroupType,
		ServerGroupTags:               row.ServerGroupTags,
		ServerGroupProperties:         row.ServerGroupProperties,
		ServerGroupDeploymentStrategy: row.ServerGroupDeploymentStrategy,
		ServerGroupDeploymentConfig:   row.ServerGroupDeploymentConfig,
		ServerGroupScalingConfig:      row.ServerGroupScalingConfig,
		ServerGroupWorkflowsConfig:    row.ServerGroupWorkflowsConfig,
		ServerGroupSourceType:         row.ServerGroupSourceType,
		ServerGroupImage:              row.ServerGroupImage,
		ServerGroupCreatedAt:          row.ServerGroupCreatedAt,
		ServerGroupUpdatedAt:          row.ServerGroupUpdatedAt,

		BlueprintIDFull:           row.BlueprintIDFull,
		BlueprintName:             row.BlueprintName,
		BlueprintConfigurator:     row.BlueprintConfigurator,
		BlueprintMinecraftVersion: row.BlueprintMinecraftVersion,
		BlueprintServerURL:        row.BlueprintServerUrl,
		BlueprintServerSoftware:   row.BlueprintServerSoftware,
		BlueprintSoftwareVersion:  row.BlueprintSoftwareVersion,
		BlueprintRuntimeConfig:    row.BlueprintRuntimeConfig,
		BlueprintWorkflowSteps:    row.BlueprintWorkflowSteps,
		BlueprintCreatedAt:        row.BlueprintCreatedAt,
		BlueprintUpdatedAt:        row.BlueprintUpdatedAt,

		PersistentServerIDFull:          row.PersistentServerIDFull,
		PersistentServerName:            row.PersistentServerName,
		PersistentServerType:            row.PersistentServerType,
		PersistentServerMinMemory:       row.PersistentServerMinMemory,
		PersistentServerMaxMemory:       row.PersistentServerMaxMemory,
		PersistentServerMaxPlayers:      row.PersistentServerMaxPlayers,
		PersistentServerTags:            row.PersistentServerTags,
		PersistentServerProperties:      row.PersistentServerProperties,
		PersistentServerServerhostID:    row.PersistentServerServerhostID,
		PersistentServerWorkflowsConfig: row.PersistentServerWorkflowsConfig,
		PersistentServerSourceType:      row.PersistentServerSourceType,
		PersistentServerBlueprintID:     row.PersistentServerBlueprintID,
		PersistentServerImage:           row.PersistentServerImage,
		PersistentServerActive:          row.PersistentServerActive,
		PersistentServerCreatedAt:       row.PersistentServerCreatedAt,
		PersistentServerUpdatedAt:       row.PersistentServerUpdatedAt,
	}
	return core, details
}

func adaptGetServerWithDetailsRow(row db.GetServerWithDetailsRow) (serverSummaryCore, serverSummaryDetails) {
	core := serverSummaryCore{
		ID:                 row.ID,
		McNetworkID:        row.McNetworkID,
		ServerGroupID:      row.ServerGroupID,
		PersistentServerID: row.PersistentServerID,
		ServerhostID:       row.ServerhostID,
		NumericalID:        row.NumericalID,
		IP:                 row.Ip,
		Port:               row.Port,
		MinMemory:          row.MinMemory,
		MaxMemory:          row.MaxMemory,
		MaxPlayers:         row.MaxPlayers,
		Properties:         row.Properties,
		State:              row.State,
		CreatedAt:          row.CreatedAt,
		UpdatedAt:          row.UpdatedAt,
	}
	details := serverSummaryDetails{
		ServerGroupIDFull:             row.ServerGroupIDFull,
		ServerGroupName:               row.ServerGroupName,
		ServerGroupType:               row.ServerGroupType,
		ServerGroupTags:               row.ServerGroupTags,
		ServerGroupProperties:         row.ServerGroupProperties,
		ServerGroupDeploymentStrategy: row.ServerGroupDeploymentStrategy,
		ServerGroupDeploymentConfig:   row.ServerGroupDeploymentConfig,
		ServerGroupScalingConfig:      row.ServerGroupScalingConfig,
		ServerGroupWorkflowsConfig:    row.ServerGroupWorkflowsConfig,
		ServerGroupSourceType:         row.ServerGroupSourceType,
		ServerGroupImage:              row.ServerGroupImage,
		ServerGroupCreatedAt:          row.ServerGroupCreatedAt,
		ServerGroupUpdatedAt:          row.ServerGroupUpdatedAt,

		BlueprintIDFull:           row.BlueprintIDFull,
		BlueprintName:             row.BlueprintName,
		BlueprintConfigurator:     row.BlueprintConfigurator,
		BlueprintMinecraftVersion: row.BlueprintMinecraftVersion,
		BlueprintServerURL:        row.BlueprintServerUrl,
		BlueprintServerSoftware:   row.BlueprintServerSoftware,
		BlueprintSoftwareVersion:  row.BlueprintSoftwareVersion,
		BlueprintRuntimeConfig:    row.BlueprintRuntimeConfig,
		BlueprintWorkflowSteps:    row.BlueprintWorkflowSteps,
		BlueprintCreatedAt:        row.BlueprintCreatedAt,
		BlueprintUpdatedAt:        row.BlueprintUpdatedAt,

		PersistentServerIDFull:          row.PersistentServerIDFull,
		PersistentServerName:            row.PersistentServerName,
		PersistentServerType:            row.PersistentServerType,
		PersistentServerMinMemory:       row.PersistentServerMinMemory,
		PersistentServerMaxMemory:       row.PersistentServerMaxMemory,
		PersistentServerMaxPlayers:      row.PersistentServerMaxPlayers,
		PersistentServerTags:            row.PersistentServerTags,
		PersistentServerProperties:      row.PersistentServerProperties,
		PersistentServerServerhostID:    row.PersistentServerServerhostID,
		PersistentServerWorkflowsConfig: row.PersistentServerWorkflowsConfig,
		PersistentServerSourceType:      row.PersistentServerSourceType,
		PersistentServerBlueprintID:     row.PersistentServerBlueprintID,
		PersistentServerImage:           row.PersistentServerImage,
		PersistentServerActive:          row.PersistentServerActive,
		PersistentServerCreatedAt:       row.PersistentServerCreatedAt,
		PersistentServerUpdatedAt:       row.PersistentServerUpdatedAt,
	}
	return core, details
}
