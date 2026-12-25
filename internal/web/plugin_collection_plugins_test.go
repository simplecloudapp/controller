package web

import (
	"net/http"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const (
	pluginTestCollectionID = "00000000-0000-0000-0000-0000000000c1"
	pluginTestPluginID     = "00000000-0000-0000-0000-0000000000c2"
	pluginTestMemberID     = "00000000-0000-0000-0000-0000000000c3"
)

// addCollectionPluginByDetailsCall adds a plugin that does not exist yet, so
// the handler creates it.
var addCollectionPluginByDetailsCall = scriptedHandlerCall{
	handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollectionPlugin,
	method:  http.MethodPost,
	path:    "/v0/plugin-collection-plugins",
	body: `{"plugin_collection_id": "` + pluginTestCollectionID + `",
		"plugin_name": "LuckPerms", "source_type": "MODRINTH", "source_value": "luckperms", "required": true}`,
}

func TestAddingAPluginToACollectionCreatesThePluginAtomically(t *testing.T) {
	d := newScriptedHandlerDB(t)
	d.rows["GetPluginCollectionByIDAndNetwork"] = db.PluginCollection{ID: mustScanUUID(t, pluginTestCollectionID), Name: "essentials"}
	d.rows["GetPluginByDetails"] = pgx.ErrNoRows
	d.rows["CreatePlugin"] = db.Plugin{ID: mustScanUUID(t, pluginTestPluginID), Name: "LuckPerms"}
	d.rows["CreatePluginCollectionPlugin"] = uniqueViolation()

	response := addCollectionPluginByDetailsCall.serve(t, d.request())

	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	require.Equal(t, []string{
		"GetPluginCollectionByIDAndNetwork",
		"Begin", "GetPluginByDetails", "CreatePlugin", "CreatePluginCollectionPlugin", "Rollback",
	}, d.log, "a failed link must roll back the plugin it created")
}
