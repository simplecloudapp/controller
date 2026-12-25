package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/environmentvariables"
	"controller-v2/internal/models"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const environmentVariableTestEncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func TestHandleCreateEnvironmentVariableEncryptsBeforePersistence(t *testing.T) {
	const (
		networkID  = "00000000-0000-0000-0000-000000000001"
		variableID = "00000000-0000-0000-0000-000000000002"
		key        = "JAVA_TOOL_OPTIONS"
		value      = "-Xmx2G"
	)

	cipher := newEnvironmentVariableTestCipher(t)
	dbtx := &environmentVariableDBTX{
		networkID:  mustScanUUID(t, networkID),
		variableID: mustScanUUID(t, variableID),
	}
	scoped := newEnvironmentVariableTestRequest(t, networkID, dbtx, cipher)
	body := marshalEnvironmentVariableRequest(t, key, new(value))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v0/environment-variables", strings.NewReader(body))

	scoped.handleCreateEnvironmentVariable(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusCreated, recorder.Body.String())
	}
	assertEncryptedEnvironmentVariableWrite(t, cipher, dbtx.createArgs, dbtx.networkID, key, value)

	var response models.CreateEnvironmentVariableResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.EnvironmentVariableID != variableID || response.Key != key || response.Value != value {
		t.Fatalf("response = %#v", response)
	}
}

func TestHandleUpdateEnvironmentVariableReplacesEncryptedValue(t *testing.T) {
	const (
		networkID = "00000000-0000-0000-0000-000000000001"
		key       = "MOTD_SUFFIX"
		value     = "production"
	)

	cipher := newEnvironmentVariableTestCipher(t)
	dbtx := &environmentVariableDBTX{
		networkID:  mustScanUUID(t, networkID),
		variableID: mustScanUUID(t, "00000000-0000-0000-0000-000000000002"),
	}
	scoped := newEnvironmentVariableTestRequest(t, networkID, dbtx, cipher)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v0/environment-variables", strings.NewReader(marshalEnvironmentVariableRequest(t, key, new(value))))

	scoped.handleUpdateEnvironmentVariable(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	assertEncryptedEnvironmentVariableWrite(t, cipher, dbtx.updateArgs, dbtx.networkID, key, value)
	if dbtx.createArgs != nil {
		t.Fatalf("update attempted create: %#v", dbtx.createArgs)
	}
}

func TestEnvironmentVariableWritesAcceptEmptyAndRejectMissingValues(t *testing.T) {
	const networkID = "00000000-0000-0000-0000-000000000001"
	tests := []struct {
		name       string
		value      *string
		wantStatus int
	}{
		{name: "empty", value: new(""), wantStatus: http.StatusCreated},
		{name: "missing", value: nil, wantStatus: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cipher := newEnvironmentVariableTestCipher(t)
			dbtx := &environmentVariableDBTX{
				networkID:  mustScanUUID(t, networkID),
				variableID: mustScanUUID(t, "00000000-0000-0000-0000-000000000002"),
			}
			scoped := newEnvironmentVariableTestRequest(t, networkID, dbtx, cipher)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v0/environment-variables", strings.NewReader(marshalEnvironmentVariableRequest(t, "EMPTY", tt.value)))

			scoped.handleCreateEnvironmentVariable(recorder, request)

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if tt.value == nil && dbtx.createArgs != nil {
				t.Fatalf("invalid request reached database: %#v", dbtx.createArgs)
			}
		})
	}
}

func TestDecryptEnvironmentVariablesReturnsReadableValues(t *testing.T) {
	const networkID = "00000000-0000-0000-0000-000000000001"
	cipher := newEnvironmentVariableTestCipher(t)
	firstValue, err := cipher.Encrypt(networkID, "FIRST", "readable-one")
	if err != nil {
		t.Fatal(err)
	}
	secondValue, err := cipher.Encrypt(networkID, "SECOND", "readable-two")
	if err != nil {
		t.Fatal(err)
	}
	now := pgtype.Timestamptz{Time: time.Unix(10, 0).UTC(), Valid: true}
	rows := []db.NetworkEnvironmentVariable{
		{ID: mustScanUUID(t, "00000000-0000-0000-0000-000000000002"), VariableKey: "FIRST", EncryptedValue: firstValue, CreatedAt: now, UpdatedAt: now},
		{ID: mustScanUUID(t, "00000000-0000-0000-0000-000000000003"), VariableKey: "SECOND", EncryptedValue: secondValue, CreatedAt: now, UpdatedAt: now},
	}

	variables, err := decryptEnvironmentVariables(cipher, networkID, rows)
	if err != nil {
		t.Fatalf("decrypt rows: %v", err)
	}
	if len(variables) != 2 || variables[0].Value != "readable-one" || variables[1].Value != "readable-two" {
		t.Fatalf("variables = %#v", variables)
	}
}

func TestDecryptEnvironmentVariablesRejectsReboundCiphertext(t *testing.T) {
	cipher := newEnvironmentVariableTestCipher(t)
	encrypted, err := cipher.Encrypt("network-one", "ORIGINAL", "must-not-leak")
	if err != nil {
		t.Fatal(err)
	}
	rows := []db.NetworkEnvironmentVariable{{VariableKey: "RENAMED", EncryptedValue: encrypted}}

	variables, err := decryptEnvironmentVariables(cipher, "network-one", rows)
	if err == nil {
		t.Fatalf("decrypt rebound ciphertext = %#v, want error", variables)
	}
}

func TestValidEnvironmentVariableKey(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{key: "DATABASE_URL", want: true},
		{key: "lowercase_1", want: true},
		{key: "9INVALID"},
		{key: "INVALID-HYPHEN"},
		{key: strings.Repeat("A", 65)},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := validEnvironmentVariableKey(tt.key); got != tt.want {
				t.Fatalf("validEnvironmentVariableKey(%q) = %t, want %t", tt.key, got, tt.want)
			}
		})
	}
}

func assertEncryptedEnvironmentVariableWrite(
	t *testing.T,
	cipher EnvironmentVariableCipher,
	args []any,
	networkID pgtype.UUID,
	key string,
	value string,
) {
	t.Helper()
	if len(args) != 3 {
		t.Fatalf("write args = %#v, want three values", args)
	}
	if args[0] != networkID || args[1] != key {
		t.Fatalf("write args = %#v", args)
	}
	encryptedValue, ok := args[2].(string)
	if !ok || encryptedValue == value {
		t.Fatalf("stored value = %q, want ciphertext", encryptedValue)
	}
	plaintext, err := cipher.Decrypt(networkID.String(), key, encryptedValue)
	if err != nil {
		t.Fatalf("decrypt persisted value: %v", err)
	}
	if plaintext != value {
		t.Fatalf("decrypted persisted value = %q, want %q", plaintext, value)
	}
}

func marshalEnvironmentVariableRequest(t *testing.T, key string, value *string) string {
	t.Helper()
	body, err := json.Marshal(models.WriteEnvironmentVariableRequest{Key: key, Value: value})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return string(body)
}

func newEnvironmentVariableTestCipher(t *testing.T) *environmentvariables.Cipher {
	t.Helper()
	cipher, err := environmentvariables.NewCipher(environmentVariableTestEncryptionKey)
	if err != nil {
		t.Fatalf("create environment-variable cipher: %v", err)
	}
	return cipher
}

func newEnvironmentVariableTestRequest(
	t *testing.T,
	networkID string,
	dbtx db.DBTX,
	cipher EnvironmentVariableCipher,
) *HTTPNetworkScopedRequest {
	t.Helper()
	networkUUID := mustScanUUID(t, networkID)
	scope, err := networkscope.NewFactory(dbtx, nil).ForNetworkUUID(networkUUID)
	if err != nil {
		t.Fatalf("create network scope: %v", err)
	}
	return &HTTPNetworkScopedRequest{
		networkID:                 networkID,
		scope:                     scope,
		queries:                   scope.Queries(),
		txBeginner:                newPassthroughTxBeginner(dbtx),
		environmentVariableCipher: cipher,
		// Audited writes need an identifiable caller.
		authResult: AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1"}},
	}
}

type environmentVariableDBTX struct {
	networkID  pgtype.UUID
	variableID pgtype.UUID
	createArgs []any
	updateArgs []any
	createErr  error
	updateErr  error
}

func (s *environmentVariableDBTX) Exec(_ context.Context, query string, _ ...interface{}) (pgconn.CommandTag, error) {
	if strings.Contains(query, "-- name: InsertAuditEvent ") {
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (s *environmentVariableDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (s *environmentVariableDBTX) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	now := pgtype.Timestamptz{Time: time.Unix(1, 0).UTC(), Valid: true}
	switch {
	case strings.Contains(query, "-- name: GetNetworkEnvironmentVariableByKeyForUpdate "):
		return s.writeRow([]any{s.networkID, args[1], "stored-ciphertext"}, s.updateErr, now)
	case strings.Contains(query, "INSERT INTO network_environment_variables"):
		s.createArgs = append([]any(nil), args...)
		return s.writeRow(args, s.createErr, now)
	case strings.Contains(query, "UPDATE network_environment_variables"):
		s.updateArgs = append([]any(nil), args...)
		return s.writeRow(args, s.updateErr, now)
	default:
		return secretStoreRow{scan: func(...any) error { return errors.New("unexpected query row") }}
	}
}

func (s *environmentVariableDBTX) writeRow(args []any, queryErr error, now pgtype.Timestamptz) pgx.Row {
	return secretStoreRow{scan: func(dest ...any) error {
		if queryErr != nil {
			return queryErr
		}
		*dest[0].(*pgtype.UUID) = s.variableID
		*dest[1].(*pgtype.UUID) = s.networkID
		*dest[2].(*string) = args[1].(string)
		*dest[3].(*string) = args[2].(string)
		*dest[4].(*pgtype.Timestamptz) = now
		*dest[5].(*pgtype.Timestamptz) = now
		return nil
	}}
}
