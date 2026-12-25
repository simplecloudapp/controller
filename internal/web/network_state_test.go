package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/wideevent"

	"github.com/stretchr/testify/require"
)

func TestNetworkStateRejectsAJWT(t *testing.T) {
	request := &HTTPNetworkScopedRequest{authResult: AuthResult{AuthMethod: string(auth.NetworkCredentialMethodJWT)}}
	recorder := httptest.NewRecorder()

	request.handleGetNetworkState(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/network-state", nil))

	require.Equal(t, http.StatusForbidden, recorder.Code)
}

func TestNetworkStateLogsTheLoadReasonInTheWideEvent(t *testing.T) {
	tests := []struct {
		name         string
		headerValues []string
		want         []string
	}{
		{name: "known reason", headerValues: []string{"gap"}, want: []string{"gap"}},
		{name: "another known reason", headerValues: []string{"checksum"}, want: []string{"checksum"}},
		{name: "write response without a revision", headerValues: []string{"no-revision"}, want: []string{"no-revision"}},
		{name: "reason outside the known set", headerValues: []string{"drop table"}, want: []string{"unknown"}},
		{name: "empty reason", headerValues: []string{""}, want: []string{"unknown"}},
		{name: "two reasons", headerValues: []string{"gap", "start"}, want: []string{"unknown"}},
		{name: "no reason", want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			wide := wideevent.NewHTTPEvent(http.MethodGet, "/v0/network-state")
			httpRequest := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide), http.MethodGet, "/v0/network-state", nil)
			for _, value := range test.headerValues {
				httpRequest.Header.Add(StateLoadReasonHeader, value)
			}
			request := &HTTPNetworkScopedRequest{authResult: AuthResult{AuthMethod: string(auth.NetworkCredentialMethodJWT)}}

			request.handleGetNetworkState(httptest.NewRecorder(), httpRequest)

			var logged []string
			for _, field := range wide.ToFields() {
				if field.Key == "state_load_reason" {
					logged = append(logged, field.String)
				}
			}
			require.Equal(t, test.want, logged)
		})
	}
}
