package web

import (
	"controller-v2/internal/networkscope"
	"net/http"
)

func (s *HTTPServer) loadNetworkScope(networkID string, w http.ResponseWriter) (networkscope.NetworkScope, bool) {
	scope, err := s.scopeFactory.ForNetwork(networkID)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid network ID format")
		return networkscope.NetworkScope{}, false
	}
	return scope, true
}
