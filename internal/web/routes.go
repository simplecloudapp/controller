package web

import (
	"controller-v2/internal/auth"
	"net/http"
	"strings"
)

type plainRoute struct {
	pattern string
	handler http.HandlerFunc
}

type scopedResourceIDResolver func(*http.Request) (resourceID string, ok bool)

type scopedRoutePermission struct {
	resource          auth.Resource
	action            auth.Action
	resolveResourceID scopedResourceIDResolver
}

type scopedRoute struct {
	pattern    string
	handler    networkScopedHandlerFunc
	operation  string
	permission *scopedRoutePermission
}

func registerPlainRoutes(mux *http.ServeMux, routes []plainRoute, wrap func(http.HandlerFunc) http.HandlerFunc) {
	for _, route := range routes {
		mux.HandleFunc(route.pattern, wrap(route.handler))
	}
}

func registerScopedRoutes(mux *http.ServeMux, routes []scopedRoute, wrap func(scopedRoute) http.HandlerFunc) {
	for _, route := range routes {
		mux.HandleFunc(route.pattern, wrap(route))
	}
}

func scopedPermission(resource auth.Resource, action auth.Action) *scopedRoutePermission {
	return &scopedRoutePermission{
		resource: resource,
		action:   action,
	}
}

func scopedPermissionWithResolver(
	resource auth.Resource,
	action auth.Action,
	resolveResourceID scopedResourceIDResolver,
) *scopedRoutePermission {
	return &scopedRoutePermission{
		resource:          resource,
		action:            action,
		resolveResourceID: resolveResourceID,
	}
}

func requiredUUIDQueryResourceID(paramName string) scopedResourceIDResolver {
	return func(r *http.Request) (string, bool) {
		raw := strings.TrimSpace(r.URL.Query().Get(paramName))
		if raw == "" {
			return "", false
		}
		if !IsValidUUID(raw) {
			return "", false
		}
		return raw, true
	}
}
