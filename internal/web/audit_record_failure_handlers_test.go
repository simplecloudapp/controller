package web

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAuditUniqueViolationIsNotTheCallersConflict checks that a unique
// violation raised by the audit insert, for example a reused event ID, fails
// the request with 500 instead of passing for a name conflict of the write.
func TestAuditUniqueViolationIsNotTheCallersConflict(t *testing.T) {
	for _, test := range []struct {
		name  string
		newDB func(*testing.T) *scriptedHandlerDB
		call  scriptedHandlerCall
	}{
		{name: "create plugin", newDB: newPluginHandlerDB, call: createPluginCall},
		{name: "update plugin", newDB: newPluginHandlerDB, call: updatePluginCall},
		{name: "create plugin collection", newDB: newPluginCollectionHandlerDB, call: createPluginCollectionCall},
		{name: "update plugin collection", newDB: newPluginCollectionHandlerDB, call: updatePluginCollectionCall},
		{name: "add a plugin to a collection", newDB: newCollectionMemberHandlerDB, call: addCollectionPluginByIDCall},
		{name: "create plugin assignment", newDB: newPluginAssignmentHandlerDB, call: createPluginAssignmentCall},
		{name: "bulk create plugin assignments", newDB: newPluginAssignmentHandlerDB, call: bulkCreatePluginAssignmentsCall},
		{name: "install collection", newDB: newCollectionAssignmentHandlerDB, call: installCollectionCall},
		{name: "create blueprint", newDB: newBlueprintHandlerDB, call: createBlueprintCall},
		{name: "update blueprint", newDB: newBlueprintHandlerDB, call: updateBlueprintCall},
		{name: "patch blueprint", newDB: newBlueprintHandlerDB, call: patchBlueprintCall},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := test.newDB(t)
			d.errs["InsertAuditEvent"] = uniqueViolation()
			d.errs["InsertAuditEvents"] = uniqueViolation()

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			requireRolledBackAfterAudit(t, d)
		})
	}
}
