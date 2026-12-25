package web

import (
	"controller-v2/internal/auth"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

type serverPermissionFilter struct {
	allowAll           bool
	directServerIDs    []pgtype.UUID
	allowedGroupIDs    []pgtype.UUID
	allowedPSIDs       []pgtype.UUID
	groupWildcard      bool
	persistentWildcard bool
}

type serverPermissionScopeError struct {
	err     error
	message string
}

func (s *HTTPNetworkScopedRequest) resolveServerReadFilter(writer http.ResponseWriter) (serverPermissionFilter, bool) {
	if s.authResult.IsFullAccess {
		return serverPermissionFilter{allowAll: true}, true
	}

	if s.authResult.Claims == nil {
		respondWithError(writer, http.StatusForbidden, "No claims available")
		return serverPermissionFilter{}, false
	}

	checker := auth.NewPermissionChecker()
	serverFilter := checker.GetResourceFilter(s.authResult.Claims, s.networkID, auth.ResourceServers, auth.ActionRead)
	groupFilter := checker.GetResourceFilter(s.authResult.Claims, s.networkID, auth.ResourceServerGroups, auth.ActionRead)
	psFilter := checker.GetResourceFilter(s.authResult.Claims, s.networkID, auth.ResourcePersistentServers, auth.ActionRead)

	result, hasPermission, scopeErr := buildServerPermissionFilter(serverFilter, groupFilter, psFilter)
	if scopeErr != nil {
		respondWithInternalError(writer, scopeErr.err, scopeErr.message)
		return serverPermissionFilter{}, false
	}
	if !hasPermission {
		respondWithError(writer, http.StatusForbidden, "Missing permission: servers:read")
		return serverPermissionFilter{}, false
	}

	return result, true
}

func buildServerPermissionFilter(
	serverFilter *auth.ResourceFilter,
	groupFilter *auth.ResourceFilter,
	psFilter *auth.ResourceFilter,
) (serverPermissionFilter, bool, *serverPermissionScopeError) {
	if serverFilter != nil && serverFilter.AllowAll {
		return serverPermissionFilter{allowAll: true}, true, nil
	}
	if serverFilter == nil && groupFilter == nil && psFilter == nil {
		return serverPermissionFilter{}, false, nil
	}

	result := serverPermissionFilter{}

	if serverFilter != nil {
		ids, scopeErr := parseServerPermissionScope(serverFilter.AllowedIDs, "Invalid server permission scope")
		if scopeErr != nil {
			return serverPermissionFilter{}, false, scopeErr
		}
		result.directServerIDs = ids
	}

	if groupFilter != nil {
		if groupFilter.AllowAll {
			result.groupWildcard = true
		} else {
			ids, scopeErr := parseServerPermissionScope(groupFilter.AllowedIDs, "Invalid server group permission scope")
			if scopeErr != nil {
				return serverPermissionFilter{}, false, scopeErr
			}
			result.allowedGroupIDs = ids
		}
	}

	if psFilter != nil {
		if psFilter.AllowAll {
			result.persistentWildcard = true
		} else {
			ids, scopeErr := parseServerPermissionScope(psFilter.AllowedIDs, "Invalid persistent server permission scope")
			if scopeErr != nil {
				return serverPermissionFilter{}, false, scopeErr
			}
			result.allowedPSIDs = ids
		}
	}

	return result, true, nil
}

func parseServerPermissionScope(ids []string, errorMessage string) ([]pgtype.UUID, *serverPermissionScopeError) {
	var parsedIDs []pgtype.UUID
	for _, id := range ids {
		parsed, err := parseUUID(id)
		if err != nil {
			return nil, &serverPermissionScopeError{err: err, message: errorMessage}
		}
		parsedIDs = append(parsedIDs, parsed)
	}
	return parsedIDs, nil
}
