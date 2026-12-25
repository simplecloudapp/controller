package web

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"controller-v2/internal/auth"

	"github.com/jackc/pgx/v5/pgtype"
)

func claimsWithPermissions(networkID string, permissions []auth.Permission) *auth.Claims {
	return &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID:   networkID,
				Permissions: permissions,
			},
		},
	}
}

func TestResolveServerReadFilter(t *testing.T) {

	t.Run("full access", func(t *testing.T) {
		scoped := &HTTPNetworkScopedRequest{
			networkID:  "network-1",
			authResult: AuthResult{IsFullAccess: true},
		}
		rec := httptest.NewRecorder()

		filter, ok := scoped.resolveServerReadFilter(rec)
		if !ok {
			t.Fatal("expected filter resolution to succeed")
		}
		if !filter.allowAll {
			t.Fatal("expected allowAll for full access")
		}
	})

	t.Run("missing claims", func(t *testing.T) {
		scoped := &HTTPNetworkScopedRequest{
			networkID:  "network-1",
			authResult: AuthResult{},
		}
		rec := httptest.NewRecorder()

		_, ok := scoped.resolveServerReadFilter(rec)
		if ok {
			t.Fatal("expected filter resolution to fail")
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected status %d, got %d", http.StatusForbidden, rec.Code)
		}
		if rec.Body.String() != "{\"error\":\"No claims available\"}\n" {
			t.Fatalf("unexpected response body: %s", rec.Body.String())
		}
	})

	t.Run("no matching permission", func(t *testing.T) {
		scoped := &HTTPNetworkScopedRequest{
			networkID: "network-1",
			authResult: AuthResult{Claims: claimsWithPermissions("network-1", []auth.Permission{
				{Resource: string(auth.ResourceBlueprints), Action: string(auth.ActionRead)},
			})},
		}
		rec := httptest.NewRecorder()

		_, ok := scoped.resolveServerReadFilter(rec)
		if ok {
			t.Fatal("expected filter resolution to fail")
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected status %d, got %d", http.StatusForbidden, rec.Code)
		}
		if rec.Body.String() != "{\"error\":\"Missing permission: servers:read\"}\n" {
			t.Fatalf("unexpected response body: %s", rec.Body.String())
		}
	})

	t.Run("composed permissions", func(t *testing.T) {
		scoped := &HTTPNetworkScopedRequest{
			networkID: "network-1",
			authResult: AuthResult{Claims: claimsWithPermissions("network-1", []auth.Permission{
				{Resource: string(auth.ResourceServers), Action: string(auth.ActionRead), ResourceID: testUUID1},
				{Resource: string(auth.ResourceServerGroups), Action: string(auth.ActionRead)},
				{Resource: string(auth.ResourcePersistentServers), Action: string(auth.ActionRead), ResourceID: testUUID2},
			})},
		}
		rec := httptest.NewRecorder()

		filter, ok := scoped.resolveServerReadFilter(rec)
		if !ok {
			t.Fatal("expected filter resolution to succeed")
		}
		if filter.allowAll {
			t.Fatal("did not expect allowAll")
		}
		if len(filter.directServerIDs) != 1 || filter.directServerIDs[0].String() != testUUID1 {
			t.Fatalf("unexpected direct server ids: %#v", filter.directServerIDs)
		}
		if !filter.groupWildcard {
			t.Fatal("expected server-group wildcard")
		}
		if filter.persistentWildcard {
			t.Fatal("did not expect persistent wildcard")
		}
		if len(filter.allowedPSIDs) != 1 || filter.allowedPSIDs[0].String() != testUUID2 {
			t.Fatalf("unexpected persistent ids: %#v", filter.allowedPSIDs)
		}
	})

	t.Run("invalid scoped uuid", func(t *testing.T) {
		scoped := &HTTPNetworkScopedRequest{
			networkID: "network-1",
			authResult: AuthResult{Claims: claimsWithPermissions("network-1", []auth.Permission{
				{Resource: string(auth.ResourceServers), Action: string(auth.ActionRead), ResourceID: "bad-uuid"},
			})},
		}
		rec := httptest.NewRecorder()

		_, ok := scoped.resolveServerReadFilter(rec)
		if ok {
			t.Fatal("expected filter resolution to fail")
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
		}
		if rec.Body.String() != "{\"error\":\"Invalid server permission scope\"}\n" {
			t.Fatalf("unexpected response body: %s", rec.Body.String())
		}
	})
}

func TestBuildServerPermissionFilter(t *testing.T) {
	tests := []struct {
		name             string
		serverFilter     *auth.ResourceFilter
		groupFilter      *auth.ResourceFilter
		persistentFilter *auth.ResourceFilter
		want             serverPermissionFilter
		wantPermission   bool
		wantErrorMessage string
	}{
		{
			name: "no permissions",
		},
		{
			name:           "empty direct permission remains an empty filter",
			serverFilter:   &auth.ResourceFilter{},
			wantPermission: true,
			want:           serverPermissionFilter{},
		},
		{
			name:         "server wildcard dominates invalid related scopes",
			serverFilter: &auth.ResourceFilter{AllowAll: true},
			groupFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-group"},
			},
			persistentFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-persistent"},
			},
			wantPermission: true,
			want:           serverPermissionFilter{allowAll: true},
		},
		{
			name: "scoped permissions are composed",
			serverFilter: &auth.ResourceFilter{
				AllowedIDs: []string{testUUID1},
			},
			groupFilter: &auth.ResourceFilter{
				AllowedIDs: []string{testUUID2},
			},
			persistentFilter: &auth.ResourceFilter{
				AllowedIDs: []string{testUUID1, testUUID2},
			},
			wantPermission: true,
			want: serverPermissionFilter{
				directServerIDs: uuidList(t, testUUID1),
				allowedGroupIDs: uuidList(t, testUUID2),
				allowedPSIDs:    uuidList(t, testUUID1, testUUID2),
			},
		},
		{
			name:           "group wildcard",
			groupFilter:    &auth.ResourceFilter{AllowAll: true},
			wantPermission: true,
			want:           serverPermissionFilter{groupWildcard: true},
		},
		{
			name:             "persistent wildcard",
			persistentFilter: &auth.ResourceFilter{AllowAll: true},
			wantPermission:   true,
			want:             serverPermissionFilter{persistentWildcard: true},
		},
		{
			name: "invalid server scope takes precedence",
			serverFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-server"},
			},
			groupFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-group"},
			},
			persistentFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-persistent"},
			},
			wantErrorMessage: "Invalid server permission scope",
		},
		{
			name: "invalid group scope takes precedence over persistent scope",
			serverFilter: &auth.ResourceFilter{
				AllowedIDs: []string{testUUID1},
			},
			groupFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-group"},
			},
			persistentFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-persistent"},
			},
			wantErrorMessage: "Invalid server group permission scope",
		},
		{
			name: "invalid persistent scope",
			persistentFilter: &auth.ResourceFilter{
				AllowedIDs: []string{"invalid-persistent"},
			},
			wantErrorMessage: "Invalid persistent server permission scope",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, hasPermission, scopeErr := buildServerPermissionFilter(
				tt.serverFilter,
				tt.groupFilter,
				tt.persistentFilter,
			)

			if tt.wantErrorMessage != "" {
				if scopeErr == nil {
					t.Fatal("expected scope error")
				}
				if scopeErr.message != tt.wantErrorMessage {
					t.Fatalf("expected error message %q, got %q", tt.wantErrorMessage, scopeErr.message)
				}
				if scopeErr.err == nil {
					t.Fatal("expected underlying parse error")
				}
				return
			}
			if scopeErr != nil {
				t.Fatalf("unexpected scope error: %v", scopeErr.err)
			}
			if hasPermission != tt.wantPermission {
				t.Fatalf("expected permission %t, got %t", tt.wantPermission, hasPermission)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("unexpected filter:\nwant: %#v\n got: %#v", tt.want, got)
			}
		})
	}
}

func uuidList(t *testing.T, values ...string) []pgtype.UUID {
	t.Helper()

	ids := make([]pgtype.UUID, 0, len(values))
	for _, value := range values {
		id, err := parseUUID(value)
		if err != nil {
			t.Fatalf("parse test UUID %q: %v", value, err)
		}
		ids = append(ids, id)
	}
	return ids
}
