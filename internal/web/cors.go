package web

import (
	"net/http"
	"strings"
)

const (
	readOnlyCORSAllowHeaders = "Authorization, Content-Type, Last-Event-ID, X-Network-ID, " +
		networkCredentialHeaderName + ", " + deprecatedNetworkCredentialHeaderName + ", X-SC-Component"
	readOnlyCORSGetMethods  = "GET, OPTIONS"
	readOnlyCORSPostMethods = "POST, OPTIONS"
	readOnlyCORSMaxAge      = "86400"
)

var readOnlyCORSPostPaths = map[string]struct{}{
	"/v0/metrics/logs/query": {},
}

func readOnlyCORSMethods(path string) string {
	if _, ok := readOnlyCORSPostPaths[path]; ok {
		return readOnlyCORSPostMethods
	}
	return readOnlyCORSGetMethods
}

func isReadOnlyCORSMethod(path, method string) bool {
	if method == http.MethodGet {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	_, ok := readOnlyCORSPostPaths[path]
	return ok
}

func setReadOnlyCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return
	}

	header := w.Header()
	header.Set("Access-Control-Allow-Origin", origin)
	header.Set("Access-Control-Allow-Methods", readOnlyCORSMethods(r.URL.Path))
	header.Set("Access-Control-Allow-Headers", readOnlyCORSAllowHeaders)
	header.Set("Access-Control-Max-Age", readOnlyCORSMaxAge)
	header.Add("Vary", "Origin")
	header.Add("Vary", "Access-Control-Request-Method")
	header.Add("Vary", "Access-Control-Request-Headers")
}

func withReadOnlyCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v0/") || strings.TrimSpace(r.Header.Get("Origin")) == "" {
			next.ServeHTTP(w, r)
			return
		}

		if r.Method == http.MethodOptions {
			requestedMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
			if !isReadOnlyCORSMethod(r.URL.Path, requestedMethod) {
				next.ServeHTTP(w, r)
				return
			}

			setReadOnlyCORSHeaders(w, r)
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if isReadOnlyCORSMethod(r.URL.Path, r.Method) {
			setReadOnlyCORSHeaders(w, r)
		}
		next.ServeHTTP(w, r)
	})
}
