package web

import (
	"net/http"
	"testing"

	"controller-v2/internal/events"

	"github.com/stretchr/testify/require"
)

const storedServerProperties = `{"kept": "x", "nested": {"a": 1}}`

func TestServerPropertyMutationsThatChangeNothingWriteAndPublishNothing(t *testing.T) {
	for _, test := range []struct {
		name         string
		call         serverHandlerCall
		wantResponse string
	}{
		{
			name:         "replace with the same properties",
			call:         serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties, method: http.MethodPut, query: auditTestServerQuery, body: `{"properties": {"nested": {"a": 1}, "kept": "x"}}`},
			wantResponse: `{"properties": ` + storedServerProperties + `, "message": "Properties updated successfully"}`,
		},
		{
			name:         "merge a value already stored",
			call:         serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchServerProperties, method: http.MethodPatch, query: auditTestServerQuery, body: `{"properties": {"nested": {"a": 1}}}`},
			wantResponse: `{"properties": ` + storedServerProperties + `, "message": "Properties patched successfully"}`,
		},
		{
			name:         "delete a missing key",
			call:         serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeleteServerProperties, method: http.MethodDelete, query: auditTestServerQuery, body: `{"keys": ["missing"]}`},
			wantResponse: `{"properties": ` + storedServerProperties + `, "message": "Properties deleted successfully", "deleted_keys": []}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerHandlerDB(t)
			d.server.Properties = []byte(storedServerProperties)
			recorder, manager := newRecordingCommandNATS(t)
			scoped := d.request()
			scoped.publisher = events.NewEventPublisher(manager, nil, &recordingCommitReporter{})

			response := test.call.serve(t, scoped)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.JSONEq(t, test.wantResponse, response.Body.String())
			require.Equal(t, []string{
				"GetServerByUniqueIdAndNetwork",
				"Begin", "GetServerByUniqueIdAndNetworkForUpdate", "Commit",
			}, d.log, "only the reads that show nothing changed")
			require.Empty(t, recorder.published(t))
		})
	}
}

func TestServerPropertyMutationsThatChangeAValueWriteAndPublish(t *testing.T) {
	for _, test := range []struct {
		name string
		call serverHandlerCall
	}{
		{name: "replace", call: serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties, method: http.MethodPut, query: auditTestServerQuery, body: `{"properties": {"kept": "y"}}`}},
		{name: "merge", call: serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchServerProperties, method: http.MethodPatch, query: auditTestServerQuery, body: `{"properties": {"kept": "y"}}`}},
		{name: "delete", call: serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeleteServerProperties, method: http.MethodDelete, query: auditTestServerQuery, body: `{"keys": ["kept"]}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerHandlerDB(t)
			d.server.Properties = []byte(storedServerProperties)
			recorder, manager := newRecordingCommandNATS(t)
			scoped := d.request()
			scoped.publisher = events.NewEventPublisher(manager, nil, &recordingCommitReporter{})

			response := test.call.serve(t, scoped)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, d.log, "UpdateServerPropertiesByNetwork")
			publications := recorder.published(t)
			require.Len(t, publications, 1)
			require.Equal(t, auditTestNetworkID+".event.server.updated", publications[0].subject)
		})
	}
}
