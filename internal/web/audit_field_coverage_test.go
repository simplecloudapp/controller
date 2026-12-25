package web

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/models"

	"github.com/stretchr/testify/require"
)

// Why an API field has no audit policy.
const (
	notRecordedResourceID      = "it is the event's resource ID"
	notRecordedResourceName    = "it is the event's resource name"
	notRecordedNetworkID       = "every event is scoped to its network"
	notRecordedSetByController = "the controller sets it"
	notRecordedProperties      = "properties are rewritten constantly"
	notRecordedObservation     = "a runtime observation, not a setting"
	notRecordedReported        = "the ServerHost reports it"
	notRecordedOfPlugin        = "it belongs to the plugin, whose own events record it"
	notRecordedResponseText    = "response text, not a stored value"
)

// TestAuditFieldsCoverTheirAPIModel fails when a resource's API model gains a
// field that its audit events neither record nor deliberately leave out, so
// that a new field cannot stay out of the audit log by oversight. A model
// field is covered when an audit field has its JSON path as name, or
// notRecorded gives the reason it is not recorded.
func TestAuditFieldsCoverTheirAPIModel(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields audit.FieldSpec
		// model is the API model that shows every field of the resource.
		model any
		// notRecorded gives the reason for each model field without a policy.
		notRecorded map[string]string
	}{
		{
			name:   "server groups",
			fields: serverGroupAuditFields,
			model:  models.UpdateServerGroupResponse{},
			notRecorded: map[string]string{
				"server_group_id": notRecordedResourceID,
				"properties":      notRecordedProperties,
				"created_at":      notRecordedSetByController,
				"updated_at":      notRecordedSetByController,
			},
		},
		{
			name:   "persistent servers",
			fields: persistentServerAuditFields,
			model:  models.UpdatePersistentServerResponse{},
			notRecorded: map[string]string{
				"persistent_server_id": notRecordedResourceID,
				"properties":           notRecordedProperties,
				"player_count":         notRecordedObservation,
				"created_at":           notRecordedSetByController,
				"updated_at":           notRecordedSetByController,
			},
		},
		{
			name:   "servers",
			fields: serverAuditFields,
			// The patch request holds every server field a caller can set.
			model: models.PatchServerRequest{},
			notRecorded: map[string]string{
				"properties": notRecordedProperties,
				"state":      "game plugins set it every round",
			},
		},
		{
			name:   "blueprints",
			fields: blueprintAuditFields,
			model:  models.UpdateBlueprintResponse{},
			notRecorded: map[string]string{
				"blueprint_id": notRecordedResourceID,
				"created_at":   notRecordedSetByController,
				"updated_at":   notRecordedSetByController,
			},
		},
		{
			name:   "plugins",
			fields: pluginAuditFields,
			model:  models.PluginResponse{},
			notRecorded: map[string]string{
				"id":            notRecordedResourceID,
				"mc_network_id": notRecordedNetworkID,
				"created_at":    notRecordedSetByController,
				"updated_at":    notRecordedSetByController,
			},
		},
		{
			name:   "plugin collections",
			fields: pluginCollectionAuditFields,
			model:  models.PluginCollectionResponse{},
			notRecorded: map[string]string{
				"id":            notRecordedResourceID,
				"mc_network_id": notRecordedNetworkID,
				"created_at":    notRecordedSetByController,
				"updated_at":    notRecordedSetByController,
			},
		},
		{
			name:   "plugin collection members",
			fields: pluginCollectionMemberAuditFields,
			model:  models.PluginCollectionPluginResponse{},
			notRecorded: map[string]string{
				"id":                   "recorded as plugin_collection_plugin_id",
				"mc_network_id":        notRecordedNetworkID,
				"plugin_collection_id": notRecordedResourceID,
				"source_type":          notRecordedOfPlugin,
				"source_value":         notRecordedOfPlugin,
				"created_at":           notRecordedSetByController,
				"updated_at":           notRecordedSetByController,
			},
		},
		{
			name:   "plugin assignments",
			fields: pluginAssignmentAuditFields,
			model:  models.PluginAssignmentResponse{},
			notRecorded: map[string]string{
				"id":            notRecordedResourceID,
				"mc_network_id": notRecordedNetworkID,
				"plugin_name":   notRecordedResourceName,
				"source_type":   notRecordedOfPlugin,
				"source_value":  notRecordedOfPlugin,
				"created_at":    notRecordedSetByController,
				"updated_at":    notRecordedSetByController,
			},
		},
		{
			name:   "plugin collection assignments",
			fields: pluginCollectionAssignmentAuditFields,
			model:  models.PluginCollectionAssignmentResponse{},
			notRecorded: map[string]string{
				"id":                     notRecordedResourceID,
				"mc_network_id":          notRecordedNetworkID,
				"plugin_collection_name": notRecordedResourceName,
				"created_at":             notRecordedSetByController,
				"updated_at":             notRecordedSetByController,
			},
		},
		{
			name:   "environment variables",
			fields: environmentVariableAuditFields,
			model:  models.WriteEnvironmentVariableRequest{},
		},
		{
			name:   "secrets",
			fields: secretAuditFields,
			model:  models.WriteEncryptedSecretRequest{},
			notRecorded: map[string]string{
				"key_fingerprint": "it names the network key, which is not the secret's to change",
			},
		},
		{
			name:   "networks",
			fields: networkAuditFields,
			model:  models.UpdateNetworkRequest{},
		},
		{
			name:   "serverhosts",
			fields: serverhostAuditFields,
			model:  models.UpdateServerhostResponse{},
			notRecorded: map[string]string{
				"serverhost_id":                        notRecordedResourceID,
				"network_id":                           notRecordedNetworkID,
				"targeted_version":                     "the controller's version sync sets it",
				"auto_update_targeted_version":         "no route changes it",
				"installed_java_versions":              notRecordedReported,
				"total_memory_bytes":                   notRecordedReported,
				"total_disk_space_bytes":               notRecordedReported,
				"available_disk_space_bytes":           notRecordedReported,
				"operating_system":                     notRecordedReported,
				"operating_system_version":             notRecordedReported,
				"architecture":                         notRecordedReported,
				"last_keep_alive":                      notRecordedReported,
				"started_at":                           notRecordedReported,
				"deactivated_at":                       "recorded as deactivated",
				"serverhost_gateway_slug":              notRecordedSetByController,
				"serverhost_gateway_last_connected_at": notRecordedObservation,
				"created_at":                           notRecordedSetByController,
				"updated_at":                           notRecordedSetByController,
				"message":                              notRecordedResponseText,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			modelFields := apiFieldPaths(reflect.TypeOf(test.model))
			for _, field := range modelFields {
				_, recorded := test.fields[field]
				reason, leftOut := test.notRecorded[field]
				switch {
				case recorded && leftOut:
					t.Errorf("%q has an audit policy and a reason it is not recorded; keep one", field)
				case leftOut && strings.TrimSpace(reason) == "":
					t.Errorf("%q needs a reason it is not recorded", field)
				case !recorded && !leftOut:
					t.Errorf("%q is an API field with no audit policy: add it to the audit fields, or to notRecorded with the reason", field)
				}
			}
			for field := range test.notRecorded {
				require.Contains(t, modelFields, field, "notRecorded names a field the API model does not have")
			}
		})
	}
}

// apiFieldPaths returns the JSON path of every exported field of model,
// descending into nested objects: "scaling.max_servers". Lists, maps, and
// structs without exported fields, such as time.Time, are one field. A field
// without a json tag goes by its Go name, as encoding/json names it.
func apiFieldPaths(model reflect.Type) []string {
	var paths []string
	for i := range model.NumField() {
		field := model.Field(i)
		if !field.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		var nested []string
		if fieldType.Kind() == reflect.Struct {
			nested = apiFieldPaths(fieldType)
		}
		if field.Anonymous && name == "" {
			// encoding/json promotes an embedded struct's fields.
			paths = append(paths, nested...)
			continue
		}
		if name == "" {
			name = field.Name
		}
		if len(nested) == 0 {
			paths = append(paths, name)
			continue
		}
		for _, path := range nested {
			paths = append(paths, name+"."+path)
		}
	}
	return paths
}

func TestAPIFieldPaths(t *testing.T) {
	type inner struct {
		Leaf  int      `json:"leaf"`
		Items []string `json:"items,omitempty"`
	}
	type Embedded struct {
		Promoted string `json:"promoted"`
	}
	type model struct {
		Name     string         `json:"name"`
		Nested   inner          `json:"nested"`
		Optional *inner         `json:"optional,omitempty"`
		Map      map[string]any `json:"map"`
		Hidden   string         `json:"-"`
		Untagged string
		Created  time.Time `json:"created"`
		Embedded
	}

	require.Equal(t,
		[]string{
			"name", "nested.leaf", "nested.items", "optional.leaf", "optional.items", "map",
			"Untagged", "created", "promoted",
		},
		apiFieldPaths(reflect.TypeOf(model{})))
}
