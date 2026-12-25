//go:build integration

package dbscope

import (
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

type pluginEvidence struct {
	id, networkID                 pgtype.UUID
	name, sourceType, sourceValue string
}

func pluginListEvidence(rows []db.Plugin) []pluginEvidence {
	evidence := make([]pluginEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, pluginEvidence{
			id: row.ID, networkID: row.McNetworkID, name: row.Name,
			sourceType: row.SourceType, sourceValue: row.SourceValue,
		})
	}
	return evidence
}

type pluginAssignmentEvidence struct {
	id, networkID, pluginID             pgtype.UUID
	serverGroupID, persistentServerID   pgtype.UUID
	version                             pgtype.Text
	required                            bool
	pluginName, sourceType, sourceValue string
}

func pluginAssignmentListEvidence(
	rows []db.ListPluginAssignmentsWithDetailsForNetworkRow,
) []pluginAssignmentEvidence {
	evidence := make([]pluginAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, pluginAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, pluginID: row.PluginID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			version: row.Version, required: row.Required, pluginName: row.PluginName,
			sourceType: row.SourceType, sourceValue: row.SourceValue,
		})
	}
	return evidence
}

func pluginAssignmentGroupEvidence(
	rows []db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow,
) []pluginAssignmentEvidence {
	evidence := make([]pluginAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, pluginAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, pluginID: row.PluginID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			version: row.Version, required: row.Required, pluginName: row.PluginName,
			sourceType: row.SourceType, sourceValue: row.SourceValue,
		})
	}
	return evidence
}

func pluginAssignmentPersistentEvidence(
	rows []db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow,
) []pluginAssignmentEvidence {
	evidence := make([]pluginAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, pluginAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, pluginID: row.PluginID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			version: row.Version, required: row.Required, pluginName: row.PluginName,
			sourceType: row.SourceType, sourceValue: row.SourceValue,
		})
	}
	return evidence
}

type collectionMemberEvidence struct {
	id, networkID, collectionID, pluginID pgtype.UUID
	version                               pgtype.Text
	required                              bool
	pluginName, sourceType, sourceValue   string
}

func collectionMemberListEvidence(
	rows []db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow,
) []collectionMemberEvidence {
	evidence := make([]collectionMemberEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, collectionMemberEvidence{
			id: row.ID, networkID: row.McNetworkID, collectionID: row.PluginCollectionID,
			pluginID: row.PluginID, version: row.Version, required: row.Required,
			pluginName: row.PluginName, sourceType: row.SourceType, sourceValue: row.SourceValue,
		})
	}
	return evidence
}

type collectionAssignmentEvidence struct {
	id, networkID, collectionID       pgtype.UUID
	serverGroupID, persistentServerID pgtype.UUID
	collectionName                    string
}

func ownerCollectionAssignmentEvidence(f *queryFixture) []collectionAssignmentEvidence {
	return []collectionAssignmentEvidence{
		{
			id: f.ownerCollectionGroup, networkID: f.ownerNetwork, collectionID: f.ownerCollection,
			serverGroupID: f.ownerGroup, collectionName: "shared-collection",
		},
		{
			id: f.ownerCollectionPersist, networkID: f.ownerNetwork, collectionID: f.ownerCollection,
			persistentServerID: f.ownerPersistent, collectionName: "shared-collection",
		},
	}
}

func collectionAssignmentListEvidence(
	rows []db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow,
) []collectionAssignmentEvidence {
	evidence := make([]collectionAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, collectionAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, collectionID: row.PluginCollectionID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			collectionName: row.PluginCollectionName,
		})
	}
	return evidence
}

func collectionAssignmentGroupEvidence(
	rows []db.GetPluginCollectionAssignmentsForServerGroupByNetworkRow,
) []collectionAssignmentEvidence {
	evidence := make([]collectionAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, collectionAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, collectionID: row.PluginCollectionID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			collectionName: row.PluginCollectionName,
		})
	}
	return evidence
}

func collectionAssignmentPersistentEvidence(
	rows []db.GetPluginCollectionAssignmentsForPersistentServerByNetworkRow,
) []collectionAssignmentEvidence {
	evidence := make([]collectionAssignmentEvidence, 0, len(rows))
	for _, row := range rows {
		evidence = append(evidence, collectionAssignmentEvidence{
			id: row.ID, networkID: row.McNetworkID, collectionID: row.PluginCollectionID,
			serverGroupID: row.ServerGroupID, persistentServerID: row.PersistentServerID,
			collectionName: row.PluginCollectionName,
		})
	}
	return evidence
}
