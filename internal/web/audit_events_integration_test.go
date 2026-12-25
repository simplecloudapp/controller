//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"

	"github.com/stretchr/testify/require"
)

func TestListAuditEventsPagesRecordedEventsNewestFirst(t *testing.T) {
	scoped, _ := newAuditIntegrationRequest(t, AuthResult{
		AuthMethod: "jwt",
		Claims:     &auth.Claims{ID: "user-1", Email: "alice@example.com"},
	})
	record := func(at time.Time, authResult AuthResult, resourceID string) {
		scoped.clock = clock.NewFixed(at)
		// Each call stands for a request of its own, so forget the caller.
		scoped.authResult, scoped.auditActor = authResult, nil
		draft := audit.Draft{
			Action:   audit.ActionServerGroupsUpdate,
			Resource: audit.Resource{ID: resourceID},
		}
		require.NoError(t, scoped.withNetworkTransaction(t.Context(), func(queries dbscope.NetworkQueries) error {
			return scoped.recordAuditEvent(t.Context(), queries, draft)
		}))
	}
	user := AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1", Email: "alice@example.com"}}
	apiKey := AuthResult{AuthMethod: "password", IsFullAccess: true, APIKeyID: auditIntegrationKeyID}
	// Two events share a microsecond-precision time so the ID breaks the tie.
	record(auditIntegrationTime.Add(-time.Hour), user, "oldest")
	record(auditIntegrationTime, apiKey, "tied-a")
	record(auditIntegrationTime, user, "tied-b")
	scoped.authResult = user

	list := func(rawQuery string) models.ListAuditEventsResponse {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/audit-events?"+rawQuery, nil)
		scoped.handleListAuditEvents(recorder, request)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var response models.ListAuditEventsResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		return response
	}

	all := list("")
	require.Len(t, all.Events, 3)
	require.Nil(t, all.NextCursor)
	require.Equal(t, "oldest", all.Events[2].Resource.ID)

	var paged []models.AuditEvent
	query := "limit=1"
	for range 4 {
		page := list(query)
		paged = append(paged, page.Events...)
		if page.NextCursor == nil {
			break
		}
		query = "limit=1&cursor=" + *page.NextCursor
	}
	require.Equal(t, all.Events, paged, "paging one at a time returns every event once, in order")

	byKey := list("actor_id=" + auditIntegrationKeyID)
	require.Len(t, byKey.Events, 1)
	require.Equal(t, "api_key", byKey.Events[0].Actor.Type)
	require.NotNil(t, byKey.Events[0].Actor.Name)
	require.Equal(t, "CI deploy", *byKey.Events[0].Actor.Name)

	window := list("from=" + auditIntegrationTime.Add(-time.Hour).Format(time.RFC3339Nano) +
		"&to=" + auditIntegrationTime.Format(time.RFC3339Nano))
	require.Len(t, window.Events, 1, "from is inclusive and to is exclusive")
	require.Equal(t, "oldest", window.Events[0].Resource.ID)
}
