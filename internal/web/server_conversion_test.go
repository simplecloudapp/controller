package web

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const conversionScalingJSON = `{"min_servers":1,"max_servers":4,"scaling_mode":"SERVERS","available_slots":12,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}`

func TestConversionGroupSettings(t *testing.T) {
	for _, tt := range []struct {
		name, body, strategy string
		valid                bool
	}{
		{"all hosts", `{"deployment":{"hosts":[]},"scaling":` + conversionScalingJSON + `}`, "blacklist", true},
		{"one host", `{"deployment":{"hosts":[{"name":"host-a","priority":3}]},"scaling":` + conversionScalingJSON + `}`, "whitelist", true},
		{"multiple hosts", `{"deployment":{"hosts":[{"name":"host-a","priority":3},{"name":"host-b","priority":1}]},"scaling":` + conversionScalingJSON + `}`, "whitelist", true},
		{"missing deployment", `{"scaling":` + conversionScalingJSON + `}`, "", false},
		{"missing hosts", `{"deployment":{},"scaling":` + conversionScalingJSON + `}`, "", false},
		{"null hosts", `{"deployment":{"hosts":null},"scaling":` + conversionScalingJSON + `}`, "", false},
		{"missing scaling", `{"deployment":{"hosts":[]}}`, "", false},
		{"empty scaling", `{"deployment":{"hosts":[]},"scaling":{}}`, "", false},
		{"blank host", `{"deployment":{"hosts":[{"name":" "}]},"scaling":` + conversionScalingJSON + `}`, "", false},
		{"duplicate hosts", `{"deployment":{"hosts":[{"name":"a"},{"name":"a"}]},"scaling":` + conversionScalingJSON + `}`, "", false},
		{"overflow priority", `{"deployment":{"hosts":[{"name":"a","priority":2147483648}]},"scaling":` + conversionScalingJSON + `}`, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var req models.ConvertPersistentToGroupRequest
			require.NoError(t, json.Unmarshal([]byte(tt.body), &req))
			deployment, scaling, err := conversionGroupSettings(req)
			if !tt.valid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var got models.DeploymentConfig
			require.NoError(t, json.Unmarshal(deployment, &got))
			assert.Equal(t, tt.strategy, got.Strategy)
			assert.Equal(t, req.Deployment.Hosts, got.Hosts)
			assert.JSONEq(t, conversionScalingJSON, string(scaling))
		})
	}
}

func TestConversionPermissions(t *testing.T) {
	for _, source := range []auth.Resource{auth.ResourceServerGroups, auth.ResourcePersistentServers} {
		target := auth.ResourcePersistentServers
		if source == target {
			target = auth.ResourceServerGroups
		}
		t.Run(string(source), func(t *testing.T) {
			grants := []auth.Permission{
				{Resource: string(source), Action: "read", ResourceID: "source-id"},
				{Resource: string(source), Action: "delete", ResourceID: "source-id"},
				{Resource: string(target), Action: "write"},
			}
			for missing := -1; missing < len(grants); missing++ {
				permissions := append([]auth.Permission(nil), grants...)
				if missing >= 0 {
					permissions = append(permissions[:missing], permissions[missing+1:]...)
				}
				s := &HTTPNetworkScopedRequest{networkID: "network", authResult: AuthResult{Claims: claimsWithPermissions("network", permissions)}}
				w := httptest.NewRecorder()
				assert.Equal(t, missing == -1, s.requireConversionPermissions(w, source, target, "source-id"))
				if missing >= 0 {
					assert.Equal(t, http.StatusForbidden, w.Code)
				}
			}
			s := &HTTPNetworkScopedRequest{networkID: "network", authResult: AuthResult{Claims: claimsWithPermissions("network", grants)}}
			assert.False(t, s.requireConversionPermissions(httptest.NewRecorder(), source, target, "another-source"))
			s.networkID = "another-network"
			assert.False(t, s.requireConversionPermissions(httptest.NewRecorder(), source, target, "source-id"))
		})
	}
}

func TestConversionHandlersRejectInvalidRequests(t *testing.T) {
	for _, tt := range []struct {
		name, path, body string
		forward          bool
	}{
		{"missing group id", "/v0/server-groups/convert-to-persistent", `{}`, true},
		{"missing host", "/?server_group_id=61000000-0000-0000-0000-000000000091", `{}`, true},
		{"null host", "/?server_group_id=61000000-0000-0000-0000-000000000091", `{"serverhost_id":null}`, true},
		{"invalid host", "/?server_group_id=61000000-0000-0000-0000-000000000091", `{"serverhost_id":"invalid"}`, true},
		{"unknown field", "/?server_group_id=61000000-0000-0000-0000-000000000091", `{"unexpected":true}`, true},
		{"missing persistent id", "/v0/persistent-servers/convert-to-group", `{}`, false},
		{"missing deployment", "/?persistent_server_id=61000000-0000-0000-0000-000000000091", `{"scaling":` + conversionScalingJSON + `}`, false},
		{"missing scaling", "/?persistent_server_id=61000000-0000-0000-0000-000000000091", `{"deployment":{"hosts":[]}}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &HTTPNetworkScopedRequest{authResult: AuthResult{IsFullAccess: true}}
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tt.path, strings.NewReader(tt.body))
			if tt.forward {
				s.handleConvertGroupToPersistent(w, r)
			} else {
				s.handleConvertPersistentToGroup(w, r)
			}
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}
}

func TestConversionScalingInt32Bounds(t *testing.T) {
	// math.MaxInt32 fits in int32, so the scaling limits reject it instead.
	limitMessages := map[string]string{
		"min_servers":     "Min servers cannot be greater than max servers",
		"max_servers":     "Max servers cannot be greater than 1000",
		"available_slots": "Available slots cannot be greater than 1000000",
	}
	for field, limitMessage := range limitMessages {
		for _, value := range []int64{math.MaxInt32, math.MaxInt32 + 1, math.MinInt32 - 1} {
			t.Run(fmt.Sprintf("%s/%d", field, value), func(t *testing.T) {
				var req models.ConvertPersistentToGroupRequest
				require.NoError(t, json.Unmarshal([]byte(conversionScalingBoundaryBody(field, value)), &req))
				_, _, err := conversionGroupSettings(req)
				if value != math.MaxInt32 {
					require.ErrorContains(t, err, "out of range for a 32-bit integer")
					return
				}
				require.EqualError(t, err, limitMessage)
			})
		}
	}
}

func conversionScalingBoundaryBody(field string, value int64) string {
	scaling := `{"min_servers":0,"max_servers":1000,"scaling_mode":"SERVERS","available_slots":0,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}`
	original := fmt.Sprintf(`"%s":0`, field)
	if field == "max_servers" {
		original = `"max_servers":1000`
	}
	scaling = strings.Replace(scaling, original, fmt.Sprintf(`"%s":%d`, field, value), 1)
	return `{"deployment":{"hosts":[]},"scaling":` + scaling + `}`
}
