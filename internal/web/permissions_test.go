package web

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"controller-v2/internal/auth"
)

func TestScopedResourcePermissionHelpers(t *testing.T) {
	restrictedClaims := claimsWithPermissions("network-1", []auth.Permission{{
		Resource:   string(auth.ResourceServerGroups),
		Action:     string(auth.ActionRead),
		ResourceID: "group-1",
	}})
	for _, test := range []struct {
		name              string
		authResult        AuthResult
		networkID         string
		groupID           string
		wantResourceError string
		wantServerError   string
	}{
		{
			name:       "full access",
			authResult: AuthResult{IsFullAccess: true},
			networkID:  "network-1",
			groupID:    "group-1",
		},
		{
			name:              "missing claims",
			networkID:         "network-1",
			groupID:           "group-1",
			wantResourceError: "No claims available",
			wantServerError:   "No claims available",
		},
		{
			name:       "group permission and inherited server permission",
			authResult: AuthResult{Claims: restrictedClaims},
			networkID:  "network-1",
			groupID:    "group-1",
		},
		{
			name:              "other group remains forbidden",
			authResult:        AuthResult{Claims: restrictedClaims},
			networkID:         "network-1",
			groupID:           "group-2",
			wantResourceError: "Missing permission: server_groups:read",
			wantServerError:   "Missing server permission",
		},
		{
			name:              "other network remains forbidden",
			authResult:        AuthResult{Claims: restrictedClaims},
			networkID:         "network-2",
			groupID:           "group-1",
			wantResourceError: "Missing permission: server_groups:read",
			wantServerError:   "Missing server permission",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			scoped := &HTTPNetworkScopedRequest{authResult: test.authResult, networkID: test.networkID}
			t.Run("resource", func(t *testing.T) {
				recorder := httptest.NewRecorder()
				err := scoped.requirePermission(recorder, auth.ResourceServerGroups, auth.ActionRead, test.groupID)
				assertPermissionResponse(t, recorder, err, test.wantResourceError)
			})
			t.Run("inherited server", func(t *testing.T) {
				recorder := httptest.NewRecorder()
				err := scoped.requireServerPermission(recorder, auth.ActionRead, test.groupID, "")
				assertPermissionResponse(t, recorder, err, test.wantServerError)
			})
		})
	}
}

func TestScopedListPermission(t *testing.T) {
	restrictedClaims := claimsWithPermissions("network-1", []auth.Permission{{
		Resource:   string(auth.ResourceServerGroups),
		Action:     string(auth.ActionRead),
		ResourceID: "group-1",
	}})
	for _, test := range []struct {
		name       string
		authResult AuthResult
		networkID  string
		wantFilter *auth.ResourceFilter
		wantError  string
	}{
		{
			name:       "full access lists all groups",
			authResult: AuthResult{IsFullAccess: true},
			networkID:  "network-1",
			wantFilter: &auth.ResourceFilter{AllowAll: true},
		},
		{
			name:      "missing claims",
			networkID: "network-1",
			wantError: "No claims available",
		},
		{
			name:       "group permission limits the list to that group",
			authResult: AuthResult{Claims: restrictedClaims},
			networkID:  "network-1",
			wantFilter: &auth.ResourceFilter{AllowedIDs: []string{"group-1"}},
		},
		{
			name:       "other network remains forbidden",
			authResult: AuthResult{Claims: restrictedClaims},
			networkID:  "network-2",
			wantError:  "Missing permission: server_groups:read",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			scoped := &HTTPNetworkScopedRequest{authResult: test.authResult, networkID: test.networkID}
			recorder := httptest.NewRecorder()
			filter, err := scoped.requireListPermission(recorder, auth.ResourceServerGroups, auth.ActionRead)
			if !reflect.DeepEqual(filter, test.wantFilter) {
				t.Fatalf("list filter = %#v, want %#v", filter, test.wantFilter)
			}
			assertPermissionResponse(t, recorder, err, test.wantError)
		})
	}
}

func assertPermissionResponse(t *testing.T, recorder *httptest.ResponseRecorder, err error, wantMessage string) {
	t.Helper()
	if wantMessage == "" {
		if err != nil {
			t.Fatalf("permission check failed: %v", err)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("successful permission check wrote %q", recorder.Body.String())
		}
		return
	}
	if err == nil {
		t.Fatal("permission check allowed a forbidden request")
	}
	assertNetworkHandlerJSON(t, recorder, http.StatusForbidden, map[string]any{"error": wantMessage})
}
