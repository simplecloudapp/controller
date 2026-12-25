package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"controller-v2/internal/models"
)

func TestClientIP(t *testing.T) {
	mux := http.NewServeMux()
	registerPlainRoutes(mux, (&HTTPServer{}).plainRoutes(), func(next http.HandlerFunc) http.HandlerFunc { return next })

	for _, tt := range []struct {
		name         string
		remoteAddr   string
		cloudflareIP string
		wantIP       string
		wantStatus   int
	}{
		{
			name:         "Cloudflare IPv4",
			remoteAddr:   "192.0.2.1:443",
			cloudflareIP: "203.0.113.10",
			wantIP:       "203.0.113.10",
			wantStatus:   http.StatusOK,
		},
		{
			name:         "Cloudflare IPv6",
			remoteAddr:   "192.0.2.1:443",
			cloudflareIP: "2001:db8::10",
			wantIP:       "2001:db8::10",
			wantStatus:   http.StatusOK,
		},
		{
			name:       "direct IPv4",
			remoteAddr: "203.0.113.10:54321",
			wantIP:     "203.0.113.10",
			wantStatus: http.StatusOK,
		},
		{
			name:       "direct IPv6",
			remoteAddr: "[2001:db8::10]:54321",
			wantIP:     "2001:db8::10",
			wantStatus: http.StatusOK,
		},
		{
			name:         "invalid Cloudflare IP",
			remoteAddr:   "192.0.2.1:443",
			cloudflareIP: "not-an-ip",
			wantStatus:   http.StatusBadRequest,
		},
		{
			name:         "Cloudflare IP list rejected",
			remoteAddr:   "192.0.2.1:443",
			cloudflareIP: "203.0.113.10, 192.0.2.1",
			wantStatus:   http.StatusBadRequest,
		},
		{
			name:       "invalid socket address",
			remoteAddr: "invalid",
			wantStatus: http.StatusBadRequest,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/ip", nil)
			request.RemoteAddr = tt.remoteAddr
			request.Header.Set("CF-Connecting-IP", tt.cloudflareIP)
			request.Header.Set("X-Forwarded-For", "198.51.100.99")
			request.Header.Set("X-Real-IP", "198.51.100.99")
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d; want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("client IP responses must not be cached")
			}
			if response.Code != http.StatusOK {
				return
			}
			if response.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("unexpected content type: %s", response.Header().Get("Content-Type"))
			}
			var body models.ClientIPResponse
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.IP != tt.wantIP {
				t.Fatalf("IP = %q; want %q", body.IP, tt.wantIP)
			}
		})
	}
}
