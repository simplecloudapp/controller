package web

import (
	"fmt"
	"net/http"

	"controller-v2/internal/auth"
)

// requirePermission checks if the user has the required permission
// Returns nil if authorized, error otherwise
// Password auth (IsFullAccess=true) always passes
func requirePermission(
	w http.ResponseWriter,
	authResult *AuthResult,
	networkID string,
	resource auth.Resource,
	action auth.Action,
	resourceID string,
) error {
	// Password auth skips permission checks (full access)
	if authResult.IsFullAccess {
		return nil
	}

	if authResult.Claims == nil {
		respondWithError(w, http.StatusForbidden, "No claims available")
		return fmt.Errorf("no claims")
	}

	checker := auth.NewPermissionChecker()
	if !checker.HasPermission(authResult.Claims, networkID, resource, action, resourceID) {
		respondWithError(w, http.StatusForbidden,
			fmt.Sprintf("Missing permission: %s:%s", resource, action))
		return fmt.Errorf("permission denied")
	}

	return nil
}

// requireServerPermission checks permission for server operations with inheritance
// Servers inherit permissions from their parent server_group or persistent_server
func requireServerPermission(
	w http.ResponseWriter,
	authResult *AuthResult,
	networkID string,
	action auth.Action,
	serverGroupID string,
	persistentServerID string,
) error {
	// Password auth skips permission checks (full access)
	if authResult.IsFullAccess {
		return nil
	}

	if authResult.Claims == nil {
		respondWithError(w, http.StatusForbidden, "No claims available")
		return fmt.Errorf("no claims")
	}

	checker := auth.NewPermissionChecker()
	if !checker.HasServerPermission(authResult.Claims, networkID, action, serverGroupID, persistentServerID) {
		respondWithError(w, http.StatusForbidden, "Missing server permission")
		return fmt.Errorf("permission denied")
	}

	return nil
}

// requireListPermission checks if the user can list resources.
// Returns a ResourceFilter: AllowAll=true means no filtering needed,
// otherwise AllowedIDs contains the specific IDs the user can access.
// Returns nil filter and non-nil error if the user has no access at all.
func requireListPermission(
	w http.ResponseWriter,
	authResult *AuthResult,
	networkID string,
	resource auth.Resource,
	action auth.Action,
) (*auth.ResourceFilter, error) {
	if authResult.IsFullAccess {
		return &auth.ResourceFilter{AllowAll: true}, nil
	}

	if authResult.Claims == nil {
		respondWithError(w, http.StatusForbidden, "No claims available")
		return nil, fmt.Errorf("no claims")
	}

	checker := auth.NewPermissionChecker()
	filter := checker.GetResourceFilter(authResult.Claims, networkID, resource, action)
	if filter == nil {
		respondWithError(w, http.StatusForbidden,
			fmt.Sprintf("Missing permission: %s:%s", resource, action))
		return nil, fmt.Errorf("permission denied")
	}

	return filter, nil
}
