package models

import (
	"encoding/json"
	"testing"
)

// The network password API was renamed from "network secret". Every response
// carries both the current and the deprecated field spelling so pre-rename
// clients keep working. These tests pin that guarantee: the constructors must
// fill both spellings, and both keys must survive JSON marshalling.

func TestNewRegisterNetworkResponseFillsBothSpellings(t *testing.T) {
	response := NewRegisterNetworkResponse("network-1", "example-network", "generated-password")

	if response.Password != "generated-password" {
		t.Fatalf("Password = %q; want %q", response.Password, "generated-password")
	}
	if response.Secret != response.Password {
		t.Fatalf("deprecated Secret = %q; want it to match Password %q", response.Secret, response.Password)
	}

	body := marshalToMap(t, response)
	assertJSONString(t, body, "network_password", "generated-password")
	assertJSONString(t, body, "network_secret", "generated-password")
}

func TestNewCreateNetworkPasswordResponseFillsBothSpellings(t *testing.T) {
	response := NewCreateNetworkPasswordResponse("password-id-1", "api-key-1", "generated-password")

	if response.SecretID != response.PasswordID {
		t.Fatalf("deprecated SecretID = %q; want it to match PasswordID %q", response.SecretID, response.PasswordID)
	}
	if response.Secret != response.Password {
		t.Fatalf("deprecated Secret = %q; want it to match Password %q", response.Secret, response.Password)
	}

	body := marshalToMap(t, response)
	assertJSONString(t, body, "password_id", "password-id-1")
	assertJSONString(t, body, "secret_id", "password-id-1")
	assertJSONString(t, body, "password", "generated-password")
	assertJSONString(t, body, "secret", "generated-password")
}

func TestNewNetworkPasswordSummaryFillsBothSpellings(t *testing.T) {
	summary := NewNetworkPasswordSummary("password-id-1", "api-key-1", "2023-01-01T12:00:00Z")

	if summary.SecretID != summary.PasswordID {
		t.Fatalf("deprecated SecretID = %q; want it to match PasswordID %q", summary.SecretID, summary.PasswordID)
	}

	body := marshalToMap(t, summary)
	assertJSONString(t, body, "password_id", "password-id-1")
	assertJSONString(t, body, "secret_id", "password-id-1")
}

func TestNewListNetworkPasswordsResponseFillsBothSpellings(t *testing.T) {
	summaries := []NetworkPasswordSummary{
		NewNetworkPasswordSummary("password-id-1", "api-key-1", "2023-01-01T12:00:00Z"),
		NewNetworkPasswordSummary("password-id-2", "api-key-2", "2023-01-02T12:00:00Z"),
	}
	response := NewListNetworkPasswordsResponse(summaries)

	if response.Count != len(summaries) {
		t.Fatalf("Count = %d; want %d", response.Count, len(summaries))
	}
	if len(response.Secrets) != len(response.Passwords) {
		t.Fatalf("deprecated Secrets has %d entries; want %d", len(response.Secrets), len(response.Passwords))
	}

	body := marshalToMap(t, response)
	for _, key := range []string{"passwords", "secrets"} {
		entries, ok := body[key].([]any)
		if !ok {
			t.Fatalf("key %q missing or not an array in %v", key, body)
		}
		if len(entries) != len(summaries) {
			t.Fatalf("key %q has %d entries; want %d", key, len(entries), len(summaries))
		}
	}
}

func TestNewListNetworkPasswordsResponseWithNoPasswords(t *testing.T) {
	response := NewListNetworkPasswordsResponse(nil)

	if response.Count != 0 {
		t.Fatalf("Count = %d; want 0", response.Count)
	}

	body := marshalToMap(t, response)
	for _, key := range []string{"passwords", "secrets"} {
		if _, exists := body[key]; !exists {
			t.Fatalf("key %q must be present even when empty, got %v", key, body)
		}
	}
}

func TestNewDeleteNetworkPasswordResponseFillsBothSpellings(t *testing.T) {
	response := NewDeleteNetworkPasswordResponse("password-id-1", "Password deleted successfully")

	if response.SecretID != response.PasswordID {
		t.Fatalf("deprecated SecretID = %q; want it to match PasswordID %q", response.SecretID, response.PasswordID)
	}

	body := marshalToMap(t, response)
	assertJSONString(t, body, "password_id", "password-id-1")
	assertJSONString(t, body, "secret_id", "password-id-1")
}

func TestVerifyNetworkRequestCredential(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "current field only",
			body: `{"network_id":"network-1","network_password":"current-value"}`,
			want: "current-value",
		},
		{
			name: "deprecated field only",
			body: `{"network_id":"network-1","network_secret":"deprecated-value"}`,
			want: "deprecated-value",
		},
		{
			name: "both fields prefers current",
			body: `{"network_id":"network-1","network_password":"current-value","network_secret":"deprecated-value"}`,
			want: "current-value",
		},
		{
			name: "neither field",
			body: `{"network_id":"network-1"}`,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req VerifyNetworkRequest
			if err := json.Unmarshal([]byte(tt.body), &req); err != nil {
				t.Fatalf("unmarshal request: %v", err)
			}
			if got := req.Credential(); got != tt.want {
				t.Fatalf("Credential() = %q; want %q", got, tt.want)
			}
		})
	}
}

func marshalToMap(t *testing.T, value any) map[string]any {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return body
}

func assertJSONString(t *testing.T, body map[string]any, key, want string) {
	t.Helper()

	got, ok := body[key].(string)
	if !ok {
		t.Fatalf("key %q missing or not a string in %v", key, body)
	}
	if got != want {
		t.Fatalf("key %q = %q; want %q", key, got, want)
	}
}
