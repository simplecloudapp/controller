//go:build integration

package dbscope

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginListUsesIDAsDeterministicSameNameTieBreak(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		lowerID := fixtureUUID(t, 4001)
		higherID := fixtureUUID(t, 4002)
		f.exec(t, `INSERT INTO plugins
			(id, mc_network_id, name, source_type, source_value, created_at)
			VALUES ($1, $2, 'same-name-plugin', 'modrinth', 'higher-provider', $3),
			       ($4, $2, 'same-name-plugin', 'hangar', 'lower-provider', $3)`,
			higherID, f.ownerNetwork, fixedFixtureTime(), lowerID)

		rows, err := f.owner.ListPlugins(t.Context())
		require.NoError(t, err, "list same-name provider variants")
		want := []pluginEvidence{
			{
				id: f.ownerPluginTwo, networkID: f.ownerNetwork, name: "alpha-plugin",
				sourceType: "url", sourceValue: "owner-two",
			},
			{
				id: lowerID, networkID: f.ownerNetwork, name: "same-name-plugin",
				sourceType: "hangar", sourceValue: "lower-provider",
			},
			{
				id: higherID, networkID: f.ownerNetwork, name: "same-name-plugin",
				sourceType: "modrinth", sourceValue: "higher-provider",
			},
			{
				id: f.ownerPlugin, networkID: f.ownerNetwork, name: "shared-plugin",
				sourceType: "hangar", sourceValue: "owner",
			},
		}
		assert.Equal(t, want, pluginListEvidence(rows),
			"plugin list must preserve name order and use ID for same-name provider variants")
	})
}

func TestPluginListsForNetworksUseIDAsDeterministicSameNameTieBreak(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		lowerID := fixtureUUID(t, 4101)
		higherID := fixtureUUID(t, 4102)
		f.exec(t, `INSERT INTO plugins
			(id, mc_network_id, name, source_type, source_value, created_at)
			VALUES ($1, $2, 'same-name-plugin', 'modrinth', 'higher-provider', $3),
			       ($4, $2, 'same-name-plugin', 'hangar', 'lower-provider', $3)`,
			higherID, f.ownerNetwork, fixedFixtureTime(), lowerID)

		rows, err := db.New(f.database).GetPluginsForNetworks(
			t.Context(),
			[]pgtype.UUID{f.ownerNetwork, f.otherNetwork},
		)
		require.NoError(t, err, "list provider variants across networks")
		want := []pluginEvidence{
			{
				id: f.ownerPluginTwo, networkID: f.ownerNetwork, name: "alpha-plugin",
				sourceType: "url", sourceValue: "owner-two",
			},
			{
				id: f.otherPluginTwo, networkID: f.otherNetwork, name: "alpha-plugin",
				sourceType: "url", sourceValue: "other-two",
			},
			{
				id: lowerID, networkID: f.ownerNetwork, name: "same-name-plugin",
				sourceType: "hangar", sourceValue: "lower-provider",
			},
			{
				id: higherID, networkID: f.ownerNetwork, name: "same-name-plugin",
				sourceType: "modrinth", sourceValue: "higher-provider",
			},
			{
				id: f.ownerPlugin, networkID: f.ownerNetwork, name: "shared-plugin",
				sourceType: "hangar", sourceValue: "owner",
			},
			{
				id: f.otherPlugin, networkID: f.otherNetwork, name: "shared-plugin",
				sourceType: "hangar", sourceValue: "other",
			},
		}
		assert.Equal(t, want, pluginListEvidence(rows),
			"cross-network plugin list must preserve name order and use globally unique ID for ties")
	})
}

func TestPluginCollectionMemberListUsesPluginIDAsSameNameTieBreak(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		lowerPluginID := fixtureUUID(t, 4201)
		higherPluginID := fixtureUUID(t, 4202)
		lowerMembershipID := fixtureUUID(t, 4211)
		higherMembershipID := fixtureUUID(t, 4212)
		f.exec(t, `INSERT INTO plugins
			(id, mc_network_id, name, source_type, source_value, created_at)
			VALUES ($1, $2, 'same-name-plugin', 'modrinth', 'higher-provider', $3),
			       ($4, $2, 'same-name-plugin', 'hangar', 'lower-provider', $3)`,
			higherPluginID, f.ownerNetwork, fixedFixtureTime(), lowerPluginID)
		f.exec(t, `INSERT INTO plugin_collection_plugins
			(id, mc_network_id, plugin_collection_id, plugin_id, version, required, created_at)
			VALUES ($1, $2, $3, $4, '2.0', false, $5),
			       ($6, $2, $3, $7, '', true, $5)`,
			lowerMembershipID, f.ownerNetwork, f.ownerCollection, higherPluginID,
			fixedFixtureTime(), higherMembershipID, lowerPluginID)

		members, err := f.owner.ListPluginCollectionPlugins(t.Context(), f.ownerCollection)
		require.NoError(t, err, "list same-name collection members")
		want := []collectionMemberEvidence{
			{
				id: f.ownerCollectionPluginTwo, networkID: f.ownerNetwork,
				collectionID: f.ownerCollection, pluginID: f.ownerPluginTwo,
				version: pgtype.Text{String: "", Valid: true}, required: true,
				pluginName: "alpha-plugin", sourceType: "url", sourceValue: "owner-two",
			},
			{
				id: higherMembershipID, networkID: f.ownerNetwork,
				collectionID: f.ownerCollection, pluginID: lowerPluginID,
				version: pgtype.Text{String: "", Valid: true}, required: true,
				pluginName: "same-name-plugin", sourceType: "hangar", sourceValue: "lower-provider",
			},
			{
				id: lowerMembershipID, networkID: f.ownerNetwork,
				collectionID: f.ownerCollection, pluginID: higherPluginID,
				version:    pgtype.Text{String: "2.0", Valid: true},
				pluginName: "same-name-plugin", sourceType: "modrinth", sourceValue: "higher-provider",
			},
			{
				id: f.ownerCollectionPlugin, networkID: f.ownerNetwork,
				collectionID: f.ownerCollection, pluginID: f.ownerPlugin,
				pluginName: "shared-plugin", sourceType: "hangar", sourceValue: "owner",
			},
		}
		assert.Equal(t, want, collectionMemberListEvidence(members),
			"collection member list must use plugin ID for same-name provider variants")
	})
}
