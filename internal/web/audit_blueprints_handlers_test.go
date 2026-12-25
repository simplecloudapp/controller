package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const blueprintTestQuery = "blueprint_id=" + auditTestBlueprintID

const blueprintTestBody = `{
	"name": "paper", "configurator": "paper-configurator", "minecraft_version": "1.21.7",
	"server_url": "` + auditTestBlueprintSecretURL + `", "server_software": "PAPER", "software_version": "1.21.7-15",
	"runtime_config": {"type": "java", "with": {"token": "` + auditTestBlueprintSecretOption + `", "xmx": "2G"}},
	"workflow_steps": ["download"]
}`

// newBlueprintHandlerDB returns a fake that stores the test blueprint and
// returns it, renamed to paper-2, from updates.
func newBlueprintHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	stored := auditTestStoredBlueprint(t)
	renamed := stored
	renamed.Name = "paper-2"
	d.rows["GetBlueprintByIDAndNetwork"] = stored
	d.rows["GetBlueprintByIDAndNetworkForUpdate"] = stored
	d.rows["CreateBlueprint"] = stored
	d.rows["UpdateBlueprintByNetwork"] = renamed
	d.rows["PatchBlueprintByNetwork"] = renamed
	d.rows["GetBlueprintTotalUsageByNetwork"] = int32(0)
	return d
}

var (
	createBlueprintCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreateBlueprint, method: http.MethodPost,
		path: "/v0/blueprints", body: blueprintTestBody}
	updateBlueprintCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateBlueprint, method: http.MethodPut,
		path: "/v0/blueprints", query: blueprintTestQuery, body: strings.Replace(blueprintTestBody, `"paper"`, `"paper-2"`, 1)}
	patchBlueprintCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchBlueprint, method: http.MethodPatch,
		path: "/v0/blueprints", query: blueprintTestQuery, body: `{"name": "paper-2"}`}
	deleteBlueprintCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeleteBlueprint, method: http.MethodDelete,
		path: "/v0/blueprints", query: blueprintTestQuery}
)

func blueprintEvent(action, name, changes string) wantAudit {
	return wantAudit{action: action, resourceType: "blueprints", resourceID: auditTestBlueprintID, resourceName: name, changes: changes}
}

func TestBlueprintPatchMergesIntoTheLockedRow(t *testing.T) {
	d := newBlueprintHandlerDB(t)
	locked := auditTestStoredBlueprint(t)
	locked.SoftwareVersion = "1.21.7-99"
	d.rows["GetBlueprintByIDAndNetworkForUpdate"] = locked
	d.rows["PatchBlueprintByNetwork"] = func(args []any) any {
		require.Equal(t, "1.21.7-99", args[7], "fields the patch leaves out come from the locked row")
		written := locked
		written.Name = args[2].(string)
		return written
	}

	response := patchBlueprintCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	requireAudits(t, d, blueprintEvent("blueprints.update", "paper-2", `{"name": {"from": "paper", "to": "paper-2"}}`))
}

func TestBlueprintWriteHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "create without a name", call: scriptedHandlerCall{handler: createBlueprintCall.handler, method: http.MethodPost, path: "/v0/blueprints",
			body: strings.Replace(blueprintTestBody, `"paper"`, `""`, 1)}, wantStatus: http.StatusBadRequest},
		{name: "update to a taken name", call: updateBlueprintCall,
			setup: func(d *scriptedHandlerDB) { d.rows["UpdateBlueprintByNetwork"] = uniqueViolation() }, wantStatus: http.StatusConflict},
		{name: "patch to an empty name", call: scriptedHandlerCall{handler: patchBlueprintCall.handler, method: http.MethodPatch, path: "/v0/blueprints",
			query: blueprintTestQuery, body: `{"name": ""}`}, wantStatus: http.StatusBadRequest},
		{name: "patch a missing blueprint", call: patchBlueprintCall,
			setup: func(d *scriptedHandlerDB) { d.rows["GetBlueprintByIDAndNetworkForUpdate"] = pgx.ErrNoRows }, wantStatus: http.StatusNotFound},
		{name: "delete a blueprint in use", call: deleteBlueprintCall,
			setup: func(d *scriptedHandlerDB) { d.rows["GetBlueprintTotalUsageByNetwork"] = int32(1) }, wantStatus: http.StatusConflict},
		{name: "delete a blueprint deleted concurrently", call: deleteBlueprintCall,
			setup: func(d *scriptedHandlerDB) { d.rows["GetBlueprintByIDAndNetworkForUpdate"] = pgx.ErrNoRows }, wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newBlueprintHandlerDB(t)
			if test.setup != nil {
				test.setup(d)
			}

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
		})
	}
}

// A replace overwrites the unreadable config, so the write succeeds and still
// records. A patch that keeps the stored config cannot answer with it; that is
// covered against the database in TestBlueprintWritesRepairCorruptStoredRuntimeConfig.
func TestBlueprintReplaceRepairsCorruptRowAndStillRecords(t *testing.T) {
	d := newBlueprintHandlerDB(t)
	corrupt := auditTestStoredBlueprint(t)
	corrupt.RuntimeConfig = []byte(`{"type": "java", "with": [` + auditTestOverflowSentinel + `]}`)
	d.rows["GetBlueprintByIDAndNetwork"] = corrupt
	d.rows["GetBlueprintByIDAndNetworkForUpdate"] = corrupt
	wide := wideevent.NewHTTPEvent(updateBlueprintCall.method, "/v0/blueprints")
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide),
		updateBlueprintCall.method, "/v0/blueprints?"+updateBlueprintCall.query, strings.NewReader(updateBlueprintCall.body))

	updateBlueprintCall.handler(d.request(), recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, d.log, "Commit")
	audits := requireAudits(t, d, blueprintEvent("blueprints.update", "paper-2", ""))
	require.JSONEq(t, `{"from": null, "to": "paper-2"}`, string(decodeAuditChanges(t, audits[0].Changes)["name"]),
		"unreadable before values record the new values from null")
	requireNoAuditSecrets(t, d, auditTestOverflowSentinel, auditTestBlueprintSecretOption)
	var noted []string
	for _, field := range wide.ToFields() {
		require.NotContains(t, field.String, auditTestOverflowSentinel, "no wide event field may quote the stored config")
		if field.Key == "audit_values_unreadable" {
			noted = append(noted, field.String)
		}
	}
	require.Equal(t, []string{"audit before values are unreadable: blueprint runtime config is unreadable"}, noted)
}
