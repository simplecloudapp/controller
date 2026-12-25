//go:build integration

package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const contractJSONContentType = "application/json"

type httpContractExpectation struct {
	status      int
	contentType string
	cache       string
	error       string
	body        map[string]any
	fields      map[string]any
	absent      []string
}

type namedErrorContract struct {
	status  int
	message string
}

func successfulJSONContract(fields map[string]any) httpContractExpectation {
	return httpContractExpectation{
		status:      200,
		contentType: contractJSONContentType,
		fields:      fields,
	}
}

func cachedJSONContract(cache string, fields map[string]any) httpContractExpectation {
	expectation := successfulJSONContract(fields)
	expectation.cache = cache
	return expectation
}

func errorJSONContract(status int, message string) httpContractExpectation {
	return httpContractExpectation{
		status:      status,
		contentType: contractJSONContentType,
		error:       message,
	}
}

func assertHTTPContract(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	want httpContractExpectation,
) map[string]any {
	t.Helper()

	assert.Equal(t, want.status, recorder.Code, "HTTP status states the deliberate contract")
	assert.Equal(
		t,
		want.contentType,
		recorder.Header().Get("Content-Type"),
		"Content-Type states the deliberate contract",
	)
	assert.Equal(
		t,
		want.cache,
		recorder.Header().Get("X-Cache"),
		"X-Cache states cache hit/miss semantics independently of the body",
	)

	var body map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), "response body is a JSON object")
	if want.error != "" {
		assert.Equal(
			t,
			map[string]any{"error": want.error},
			body,
			"error response has the exact public error contract",
		)
		return body
	}

	_, hasError := body["error"]
	assert.False(t, hasError, "successful response does not contain an error")
	if want.body != nil {
		assert.Equal(t, want.body, body, "response has the exact deliberate JSON meaning")
	}
	for path, value := range want.fields {
		got, ok := contractJSONPath(body, path)
		if assert.True(t, ok, "response contains deliberate field %q", path) {
			assert.Equal(t, value, got, "response field %q has deliberate semantics", path)
		}
	}
	for _, path := range want.absent {
		_, ok := contractJSONPath(body, path)
		assert.False(t, ok, "response deliberately omits field %q", path)
	}
	return body
}

func contractJSONPath(body map[string]any, path string) (any, bool) {
	var current any = body
	for _, segment := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func jsonNumber(value int) float64 {
	return float64(value)
}
