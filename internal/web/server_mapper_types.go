package web

import "github.com/jackc/pgx/v5/pgtype"

type serverSummaryCore struct {
	ID                 pgtype.UUID
	McNetworkID        pgtype.UUID
	ServerGroupID      pgtype.UUID
	PersistentServerID pgtype.UUID
	ServerhostID       pgtype.UUID
	NumericalID        int32
	IP                 pgtype.Text
	Port               pgtype.Int8
	MinMemory          int64
	MaxMemory          int64
	MaxPlayers         int64
	Properties         []byte
	State              string
	CreatedAt          pgtype.Timestamptz
	UpdatedAt          pgtype.Timestamptz
}

type serverSummaryDetails struct {
	ServerGroupIDFull             pgtype.UUID
	ServerGroupName               pgtype.Text
	ServerGroupType               pgtype.Text
	ServerGroupTags               []string
	ServerGroupProperties         []byte
	ServerGroupDeploymentStrategy pgtype.Text
	ServerGroupDeploymentConfig   []byte
	ServerGroupScalingConfig      []byte
	ServerGroupWorkflowsConfig    []byte
	ServerGroupSourceType         pgtype.Text
	ServerGroupImage              pgtype.Text
	ServerGroupCreatedAt          pgtype.Timestamptz
	ServerGroupUpdatedAt          pgtype.Timestamptz

	BlueprintIDFull           pgtype.UUID
	BlueprintName             pgtype.Text
	BlueprintConfigurator     pgtype.Text
	BlueprintMinecraftVersion pgtype.Text
	BlueprintServerURL        pgtype.Text
	BlueprintServerSoftware   pgtype.Text
	BlueprintSoftwareVersion  pgtype.Text
	BlueprintRuntimeConfig    []byte
	BlueprintWorkflowSteps    []string
	BlueprintCreatedAt        pgtype.Timestamptz
	BlueprintUpdatedAt        pgtype.Timestamptz

	PersistentServerIDFull          pgtype.UUID
	PersistentServerName            pgtype.Text
	PersistentServerType            pgtype.Text
	PersistentServerMinMemory       pgtype.Int4
	PersistentServerMaxMemory       pgtype.Int4
	PersistentServerMaxPlayers      pgtype.Int4
	PersistentServerTags            []string
	PersistentServerProperties      []byte
	PersistentServerServerhostID    pgtype.UUID
	PersistentServerWorkflowsConfig []byte
	PersistentServerSourceType      pgtype.Text
	PersistentServerBlueprintID     pgtype.UUID
	PersistentServerImage           pgtype.Text
	PersistentServerActive          pgtype.Bool
	PersistentServerCreatedAt       pgtype.Timestamptz
	PersistentServerUpdatedAt       pgtype.Timestamptz
}
