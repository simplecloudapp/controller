package web

import (
	"encoding/json"
	"strings"

	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/jackc/pgx/v5/pgtype"
)

func validateConversionSource(active, hasServers, queuedStarts, rollingRestart bool) error {
	switch {
	case active:
		return conflictOperationError("Deactivate the source before converting it")
	case hasServers:
		return conflictOperationError("Wait for all source servers to finish cleanup before converting")
	case queuedStarts:
		return conflictOperationError("Clear the group's start queue before converting")
	case rollingRestart:
		return conflictOperationError("Cancel the group's rolling restart before converting")
	default:
		return nil
	}
}

func conversionGroupSettings(req models.ConvertPersistentToGroupRequest) ([]byte, []byte, error) {
	if req.Deployment == nil || req.Deployment.Hosts == nil {
		return nil, nil, invalidOperationError("deployment.hosts is required; use [] to allow all hosts")
	}
	if req.Scaling == nil {
		return nil, nil, invalidOperationError("scaling is required")
	}
	if message := validateConversionScaling(*req.Scaling); message != "" {
		return nil, nil, invalidOperationError(message)
	}
	seen := make(map[string]bool, len(req.Deployment.Hosts))
	for _, host := range req.Deployment.Hosts {
		if strings.TrimSpace(host.Name) == "" {
			return nil, nil, invalidOperationError("Deployment host name is required")
		}
		if seen[host.Name] {
			return nil, nil, invalidOperationError("Deployment hosts must be unique")
		}
		if !fitsInt32(host.Priority) {
			return nil, nil, invalidOperationError("Deployment host priority is out of range for a 32-bit integer")
		}
		seen[host.Name] = true
	}
	deployment, err := json.Marshal(models.DeploymentConfig{Strategy: conversionDeploymentStrategy(req.Deployment.Hosts), Hosts: req.Deployment.Hosts})
	if err != nil {
		return nil, nil, err
	}
	scaling, err := json.Marshal(req.Scaling)
	return deployment, scaling, err
}

func validateConversionScaling(scaling models.ScalingConfig) string {
	switch {
	case !fitsInt32(scaling.MinServers):
		return "Min servers is out of range for a 32-bit integer"
	case !fitsInt32(scaling.MaxServers):
		return "Max servers is out of range for a 32-bit integer"
	case !fitsInt32(scaling.AvailableSlots):
		return "Available slots is out of range for a 32-bit integer"
	default:
		return validateServerGroupScaling(scaling)
	}
}

func conversionDeploymentStrategy(hosts []models.DeploymentHost) string {
	if len(hosts) == 0 {
		return "blacklist"
	}
	return "whitelist"
}

func groupToPersistentParams(source db.ServerGroup, hostID pgtype.UUID) db.CreatePersistentServerParams {
	return db.CreatePersistentServerParams{
		Name:            source.Name,
		Type:            source.Type,
		MinMemory:       source.MinMemory,
		MaxMemory:       source.MaxMemory,
		MaxPlayers:      source.MaxPlayers,
		Priority:        source.Priority,
		Tags:            source.Tags,
		Properties:      source.Properties,
		WorkflowsConfig: source.WorkflowsConfig,
		SourceType:      source.SourceType,
		BlueprintID:     source.BlueprintID,
		Image:           source.Image,
		ServerhostID:    hostID,
		Active:          false,
	}
}

func persistentToGroupParams(source db.PersistentServer, deployment, scaling []byte, strategy string) db.CreateServerGroupParams {
	return db.CreateServerGroupParams{
		Name:               source.Name,
		Type:               source.Type,
		MinMemory:          source.MinMemory,
		MaxMemory:          source.MaxMemory,
		MaxPlayers:         source.MaxPlayers,
		Priority:           source.Priority,
		Tags:               source.Tags,
		Properties:         source.Properties,
		WorkflowsConfig:    source.WorkflowsConfig,
		SourceType:         source.SourceType,
		BlueprintID:        source.BlueprintID,
		Image:              source.Image,
		DeploymentStrategy: strategy,
		DeploymentConfig:   deployment,
		ScalingConfig:      scaling,
		Active:             false,
	}
}
