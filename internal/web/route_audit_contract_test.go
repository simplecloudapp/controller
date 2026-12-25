package web

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"controller-v2/internal/audit"

	"github.com/stretchr/testify/require"
)

// routeAudit says what a route that is not a GET does about the audit log.
// Exactly one field is set.
type routeAudit struct {
	// actions is the audit action the route records for what it is asked to
	// do, or the actions the request chooses between. Events for what the
	// route creates along the way, such as the plugin assignments of a new
	// server group, are not listed.
	actions []audit.Action
	// notAudited is why the route records nothing.
	notAudited string
}

func audited(actions ...audit.Action) routeAudit { return routeAudit{actions: actions} }

// Why a route records nothing; docs/audit-log.md has the reasoning.
const (
	notAuditedProperties = "properties are rewritten constantly"
	notAuditedPlayers    = "player writes happen at gameplay frequency"
	notAuditedReadOnly   = "changes nothing"
	notAuditedHeartbeat  = "machine heartbeat of the serverhost gateway"
)

// routeAuditContract decides, for every route that is not a GET, whether it
// is audited. A new route fails TestEveryMutatingRouteDeclaresItsAuditAction
// until it is added here, so that leaving a route out of the audit log is a
// decision in the diff rather than an oversight. Keep entries sorted like
// expectedRouteContract.
var routeAuditContract = map[string]routeAudit{
	"DELETE /v0/networks":           audited(audit.ActionNetworksDelete),
	"DELETE /v0/networks/passwords": audited(audit.ActionNetworksDeleteAPIKey),
	"DELETE /v0/networks/secrets":   audited(audit.ActionNetworksDeleteAPIKey),
	"PATCH /v0/networks":            audited(audit.ActionNetworksUpdate),
	"POST /v0/networks/passwords":   audited(audit.ActionNetworksCreateAPIKey),
	"POST /v0/networks/register":    audited(audit.ActionNetworksCreate),
	"POST /v0/networks/secrets":     audited(audit.ActionNetworksCreateAPIKey),
	"POST /v0/networks/verify":      {notAudited: notAuditedReadOnly},

	"DELETE /v0/blueprints":                              audited(audit.ActionBlueprintsDelete),
	"DELETE /v0/environment-variables":                   audited(audit.ActionEnvironmentVariablesDelete),
	"DELETE /v0/persistent-servers":                      audited(audit.ActionPersistentServersDelete),
	"DELETE /v0/persistent-servers/properties":           {notAudited: notAuditedProperties},
	"DELETE /v0/players/properties":                      {notAudited: notAuditedPlayers},
	"DELETE /v0/plugin-assignments":                      audited(audit.ActionPluginAssignmentsDelete),
	"DELETE /v0/plugin-collection-assignments":           audited(audit.ActionPluginAssignmentsUninstallCollection),
	"DELETE /v0/plugin-collection-plugins":               audited(audit.ActionPluginsRemoveCollectionPlugin),
	"DELETE /v0/plugin-collections":                      audited(audit.ActionPluginsDeleteCollection),
	"DELETE /v0/plugins":                                 audited(audit.ActionPluginsDelete),
	"DELETE /v0/secrets":                                 audited(audit.ActionSecretsDelete),
	"DELETE /v0/secrets/encryption-key":                  audited(audit.ActionSecretsDeleteEncryptionKey),
	"DELETE /v0/server-groups":                           audited(audit.ActionServerGroupsDelete),
	"DELETE /v0/server-groups/properties":                {notAudited: notAuditedProperties},
	"DELETE /v0/server-groups/rolling-restart":           audited(audit.ActionServerGroupsCancelRollingRestart),
	"DELETE /v0/server-groups/start-queue":               audited(audit.ActionServerGroupsClearStartQueue),
	"DELETE /v0/serverhosts":                             audited(audit.ActionServerhostsDelete),
	"DELETE /v0/servers":                                 audited(audit.ActionServersStop),
	"DELETE /v0/servers/database":                        audited(audit.ActionServersDelete),
	"DELETE /v0/servers/properties":                      {notAudited: notAuditedProperties},
	"PATCH /v0/blueprints":                               audited(audit.ActionBlueprintsUpdate),
	"PATCH /v0/persistent-servers":                       audited(audit.ActionPersistentServersUpdate),
	"PATCH /v0/persistent-servers/properties":            {notAudited: notAuditedProperties},
	"PATCH /v0/players":                                  {notAudited: notAuditedPlayers},
	"PATCH /v0/players/properties":                       {notAudited: notAuditedPlayers},
	"PATCH /v0/server-groups":                            audited(audit.ActionServerGroupsUpdate),
	"PATCH /v0/server-groups/properties":                 {notAudited: notAuditedProperties},
	"PATCH /v0/serverhosts/deactivate":                   audited(audit.ActionServerhostsDeactivate, audit.ActionServerhostsReactivate),
	"PATCH /v0/servers":                                  audited(audit.ActionServersUpdate),
	"PATCH /v0/servers/properties":                       {notAudited: notAuditedProperties},
	"POST /v0/blueprints":                                audited(audit.ActionBlueprintsCreate),
	"POST /v0/environment-variables":                     audited(audit.ActionEnvironmentVariablesCreate),
	"POST /v0/metrics/logs/query":                        {notAudited: notAuditedReadOnly},
	"POST /v0/persistent-servers":                        audited(audit.ActionPersistentServersCreate),
	"POST /v0/persistent-servers/convert-to-group":       audited(audit.ActionPersistentServersConvertToGroup),
	"POST /v0/persistent-servers/workflows/manual":       audited(audit.ActionPersistentServersRunWorkflow),
	"POST /v0/players/connect":                           {notAudited: notAuditedPlayers},
	"POST /v0/players/kick":                              {notAudited: notAuditedPlayers},
	"POST /v0/plugin-assignments":                        audited(audit.ActionPluginAssignmentsCreate),
	"POST /v0/plugin-assignments/bulk-create":            audited(audit.ActionPluginAssignmentsCreate),
	"POST /v0/plugin-assignments/bulk-delete":            audited(audit.ActionPluginAssignmentsDelete),
	"POST /v0/plugin-collection-assignments":             audited(audit.ActionPluginAssignmentsInstallCollection),
	"POST /v0/plugin-collection-assignments/bulk-create": audited(audit.ActionPluginAssignmentsInstallCollection),
	"POST /v0/plugin-collection-assignments/reapply":     audited(audit.ActionPluginAssignmentsReapplyCollection),
	"POST /v0/plugin-collection-plugins":                 audited(audit.ActionPluginsAddCollectionPlugin),
	"POST /v0/plugin-collections":                        audited(audit.ActionPluginsCreateCollection),
	"POST /v0/plugins":                                   audited(audit.ActionPluginsCreate),
	"POST /v0/secrets/encrypted":                         audited(audit.ActionSecretsCreate),
	"POST /v0/secrets/encryption-key":                    audited(audit.ActionServerhostsRegisterEncryptionKey),
	"POST /v0/server-groups":                             audited(audit.ActionServerGroupsCreate),
	"POST /v0/server-groups/convert-to-persistent":       audited(audit.ActionServerGroupsConvertToPersistent),
	"POST /v0/server-groups/rolling-restart":             audited(audit.ActionServerGroupsStartRollingRestart),
	"POST /v0/server-groups/start-queue":                 audited(audit.ActionServerGroupsQueueStart),
	"POST /v0/server-groups/stop-all":                    audited(audit.ActionServerGroupsStopAll),
	"POST /v0/server-groups/workflows/manual":            audited(audit.ActionServerGroupsRunWorkflow),
	"POST /v0/serverhost-gateway/resolve":                {notAudited: notAuditedHeartbeat},
	"POST /v0/serverhosts/register":                      audited(audit.ActionServerhostsRegister),
	"POST /v0/serverhosts/restart":                       audited(audit.ActionServerhostsRestart),
	"POST /v0/serverhosts/verify":                        {notAudited: notAuditedReadOnly},
	"POST /v0/servers/command":                           audited(audit.ActionServersSendCommand),
	"POST /v0/servers/workflows/manual":                  audited(audit.ActionServersRunWorkflow),
	"PUT /v0/blueprints":                                 audited(audit.ActionBlueprintsUpdate),
	"PUT /v0/environment-variables":                      audited(audit.ActionEnvironmentVariablesUpdate),
	"PUT /v0/persistent-servers":                         audited(audit.ActionPersistentServersUpdate),
	"PUT /v0/persistent-servers/properties":              {notAudited: notAuditedProperties},
	"PUT /v0/players/properties":                         {notAudited: notAuditedPlayers},
	"PUT /v0/players/sessions/settings":                  {notAudited: notAuditedPlayers},
	"PUT /v0/plugin-assignments":                         audited(audit.ActionPluginAssignmentsUpdate),
	"PUT /v0/plugin-collections":                         audited(audit.ActionPluginsUpdateCollection),
	"PUT /v0/plugins":                                    audited(audit.ActionPluginsUpdate),
	"PUT /v0/secrets/encrypted":                          audited(audit.ActionSecretsUpdate),
	"PUT /v0/server-groups":                              audited(audit.ActionServerGroupsUpdate),
	"PUT /v0/server-groups/properties":                   {notAudited: notAuditedProperties},
	"PUT /v0/serverhosts":                                audited(audit.ActionServerhostsUpdate),
	"PUT /v0/servers/properties":                         {notAudited: notAuditedProperties},
}

func TestEveryMutatingRouteDeclaresItsAuditAction(t *testing.T) {
	mutating := make(map[string]struct{})
	for _, route := range expectedRouteContract {
		if route.method == http.MethodGet {
			continue
		}
		key := route.method + " " + route.path
		mutating[key] = struct{}{}

		decision, declared := routeAuditContract[key]
		if !declared {
			t.Errorf("route %q is not in routeAuditContract: give it its audit action, or say why it is not audited", key)
			continue
		}
		if (len(decision.actions) > 0) == (decision.notAudited != "") {
			t.Errorf("route %q must have either audit actions or a reason it is not audited", key)
		}
	}

	for key := range routeAuditContract {
		if _, exists := mutating[key]; !exists {
			t.Errorf("routeAuditContract names %q, which is not a registered mutating route", key)
		}
	}
}

// TestRouteAuditContractCoversEveryAction fails for an action no route
// declares, and for a declared action that audit.Actions does not list.
func TestRouteAuditContractCoversEveryAction(t *testing.T) {
	declared := make(map[audit.Action]struct{})
	for _, decision := range routeAuditContract {
		for _, action := range decision.actions {
			declared[action] = struct{}{}
		}
	}

	require.ElementsMatch(t, audit.Actions(), slices.Collect(maps.Keys(declared)))
}
