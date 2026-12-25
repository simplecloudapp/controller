package auth

import "testing"

func TestAuditLogReadPermission(t *testing.T) {
	t.Parallel()

	const networkID = "network-1"
	claimsWith := func(permissions ...Permission) *Claims {
		return &Claims{Organizations: []Organization{{NetworkID: networkID, Permissions: permissions}}}
	}
	for _, test := range []struct {
		name   string
		claims *Claims
		want   bool
	}{
		{
			name:   "wildcard resource and action",
			claims: claimsWith(Permission{Resource: "*", Action: "*"}),
			want:   true,
		},
		{
			name:   "wildcard resource with read",
			claims: claimsWith(Permission{Resource: "*", Action: "read"}),
			want:   true,
		},
		{
			name:   "explicit audit_log read",
			claims: claimsWith(Permission{Resource: "audit_log", Action: "read"}),
			want:   true,
		},
		{
			name:   "explicit audit_log wildcard action",
			claims: claimsWith(Permission{Resource: "audit_log", Action: "*"}),
			want:   true,
		},
		{
			name:   "audit_log write does not grant read",
			claims: claimsWith(Permission{Resource: "audit_log", Action: "write"}),
		},
		{
			name: "read on every other resource does not grant it",
			claims: claimsWith(
				Permission{Resource: "server_groups", Action: "*"},
				Permission{Resource: "servers", Action: "read"},
				Permission{Resource: "secrets", Action: "read"},
				Permission{Resource: "networks", Action: "*"},
			),
		},
		{
			name: "wildcard in another network does not grant it",
			claims: &Claims{Organizations: []Organization{{
				NetworkID:   "network-2",
				Permissions: []Permission{{Resource: "*", Action: "*"}},
			}}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := NewPermissionChecker().HasPermission(test.claims, networkID, ResourceAuditLog, ActionRead, "")
			if got != test.want {
				t.Fatalf("HasPermission(audit_log:read) = %v, want %v", got, test.want)
			}
		})
	}
}
