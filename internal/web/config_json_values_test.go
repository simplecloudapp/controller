package web

import (
	"controller-v2/internal/models"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigurationWritesAcceptMixedJSONValues(t *testing.T) {
	const values = `{"string":"value","number":42,"bool":true,"nested":{"x":2},"array":["a",false],"null":null}`
	t.Run("properties replacement", func(t *testing.T) {
		// All three properties PUT handlers use this request decoder and serializer.
		req := httptest.NewRequestWithContext(t.Context(), "PUT", "/", strings.NewReader(`{"properties":`+values+`}`))
		var input models.UpdatePropertiesRequest
		require.True(t, readJSONBody(httptest.NewRecorder(), req, &input))
		stored, err := json.Marshal(input.Properties)
		require.NoError(t, err)
		assert.JSONEq(t, values, string(stored))
	})
	t.Run("blueprint runtime", func(t *testing.T) {
		req := validBlueprintCreateRequest()
		req.RuntimeConfig = models.RuntimeConfig{}
		require.NoError(t, json.Unmarshal([]byte(`{"type":"java","with":`+values+`}`), &req.RuntimeConfig))
		writer := httptest.NewRecorder()
		payload, ok := newBlueprintWriteTestRequest().buildBlueprintWritePayload(writer, req)
		require.True(t, ok, writer.Body.String())
		assert.JSONEq(t, `{"type":"java","with":`+values+`}`, string(payload.RuntimeConfig))
	})
}
