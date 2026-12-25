package web

import (
	"net/http"

	"controller-v2/internal/models"
)

// handleClientIP godoc
// @Summary Get your IP address
// @Description Returns the caller's IP address. Production ingress must restrict traffic to Cloudflare because CF-Connecting-IP is trusted. Direct requests without that header use the socket address. No authentication is required.
// @Tags network
// @Produce json
// @Success 200 {object} models.ClientIPResponse
// @Failure 400 {object} models.ErrorResponse
// @ID get_client_ip
// @Router /v0/ip [get]
func (s *HTTPServer) handleClientIP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	// Production ingress trusts Cloudflare to set this header.
	address, err := resolveClientIP(r.Header.Get("CF-Connecting-IP"), r.RemoteAddr)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, models.ClientIPResponse{IP: address})
}
