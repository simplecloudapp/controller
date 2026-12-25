package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/secrets"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestHandleCreateEncryptedSecretStoresClientEnvelope(t *testing.T) {
	const (
		networkID = "00000000-0000-0000-0000-000000000001"
		secretID  = "00000000-0000-0000-0000-000000000002"
		secretKey = "DATABASE_PASSWORD"
	)

	publicKeyPEM, publicKey := generateSecretStoreTestKey(t)
	fingerprint, err := secrets.Fingerprint(publicKey)
	if err != nil {
		t.Fatalf("fingerprint key: %v", err)
	}
	envelope := validSecretStoreTestEnvelope(publicKey, len("client-side-value"))

	networkUUID := mustScanUUID(t, networkID)
	secretUUID := mustScanUUID(t, secretID)
	dbtx := &secretStoreDBTX{
		networkID:      networkUUID,
		secretID:       secretUUID,
		publicKeyPEM:   publicKeyPEM,
		keyFingerprint: fingerprint,
	}
	scoped := newSecretStoreTestRequest(t, networkID, networkUUID, dbtx)
	body, err := json.Marshal(models.WriteEncryptedSecretRequest{
		Key:            secretKey,
		EncryptedValue: envelope,
		KeyFingerprint: fingerprint,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v0/secrets/encrypted", strings.NewReader(string(body)))
	scoped.handleCreateEncryptedSecret(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusCreated, recorder.Body.String())
	}
	if len(dbtx.createArgs) != 3 {
		t.Fatalf("create args = %#v, want three values", dbtx.createArgs)
	}
	if got := dbtx.createArgs[0]; got != networkUUID {
		t.Fatalf("create network = %v, want %v", got, networkUUID)
	}
	if got := dbtx.createArgs[1]; got != secretKey {
		t.Fatalf("create key = %v, want %q", got, secretKey)
	}
	if got := dbtx.createArgs[2]; got != envelope {
		t.Fatal("create did not preserve the client-produced envelope")
	}

	var response models.CreateEncryptedSecretResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.SecretID != secretID || response.Key != secretKey {
		t.Fatalf("response = %#v", response)
	}
}

func TestHandleCreateEncryptedSecretTreatsUnrelatedUniqueViolationAsInternalError(t *testing.T) {
	const networkID = "00000000-0000-0000-0000-000000000001"
	publicKeyPEM, publicKey := generateSecretStoreTestKey(t)
	fingerprint, err := secrets.Fingerprint(publicKey)
	if err != nil {
		t.Fatalf("fingerprint key: %v", err)
	}
	networkUUID := mustScanUUID(t, networkID)
	dbErr := fmt.Errorf("create secret: %w", &pgconn.PgError{
		Code:           uniqueViolationCode,
		ConstraintName: "network_secrets_pkey",
	})
	dbtx := &secretStoreDBTX{
		networkID:      networkUUID,
		publicKeyPEM:   publicKeyPEM,
		keyFingerprint: fingerprint,
		createErr:      dbErr,
	}
	scoped := newSecretStoreTestRequest(t, networkID, networkUUID, dbtx)
	body := marshalEncryptedSecretRequest(t, publicKey, fingerprint)
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/secrets/encrypted")
	recorder := httptest.NewRecorder()
	capture := NewResponseCapture(recorder, event)
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v0/secrets/encrypted", strings.NewReader(body))

	scoped.handleCreateEncryptedSecret(capture, request)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusInternalServerError, recorder.Body.String())
	}
	var response models.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Error != "Failed to create secret" {
		t.Fatalf("error = %q, want generic internal message", response.Error)
	}
	if event.ErrorType != wideEventErrorTypeInternal {
		t.Fatalf("wide event error type = %q, want %q", event.ErrorType, wideEventErrorTypeInternal)
	}
	if event.ErrorMessage != dbErr.Error() {
		t.Fatalf("wide event error message = %q, want %q", event.ErrorMessage, dbErr)
	}
}

func TestHandleUpdateEncryptedSecretStoresClientEnvelope(t *testing.T) {
	const (
		networkID = "00000000-0000-0000-0000-000000000001"
		secretID  = "00000000-0000-0000-0000-000000000002"
		secretKey = "DATABASE_PASSWORD"
	)

	publicKeyPEM, publicKey := generateSecretStoreTestKey(t)
	fingerprint, err := secrets.Fingerprint(publicKey)
	if err != nil {
		t.Fatalf("fingerprint key: %v", err)
	}
	envelope := validSecretStoreTestEnvelope(publicKey, len("updated-client-side-value"))

	networkUUID := mustScanUUID(t, networkID)
	secretUUID := mustScanUUID(t, secretID)
	dbtx := &secretStoreDBTX{
		networkID:      networkUUID,
		secretID:       secretUUID,
		publicKeyPEM:   publicKeyPEM,
		keyFingerprint: fingerprint,
	}
	scoped := newSecretStoreTestRequest(t, networkID, networkUUID, dbtx)
	body, err := json.Marshal(models.WriteEncryptedSecretRequest{
		Key:            secretKey,
		EncryptedValue: envelope,
		KeyFingerprint: fingerprint,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v0/secrets/encrypted", strings.NewReader(string(body)))
	scoped.handleUpdateEncryptedSecret(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if len(dbtx.updateArgs) != 3 {
		t.Fatalf("update args = %#v, want three values", dbtx.updateArgs)
	}
	if got := dbtx.updateArgs[0]; got != networkUUID {
		t.Fatalf("update network = %v, want %v", got, networkUUID)
	}
	if got := dbtx.updateArgs[1]; got != secretKey {
		t.Fatalf("update key = %v, want %q", got, secretKey)
	}
	if got := dbtx.updateArgs[2]; got != envelope {
		t.Fatal("update did not preserve the client-produced envelope")
	}
	if dbtx.createArgs != nil {
		t.Fatalf("update attempted to create a secret: %#v", dbtx.createArgs)
	}

	var response models.UpdateEncryptedSecretResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.SecretID != secretID || response.Key != secretKey {
		t.Fatalf("response = %#v", response)
	}
}

func TestEncryptedSecretWritesRejectStaleFingerprint(t *testing.T) {
	const networkID = "00000000-0000-0000-0000-000000000001"
	publicKeyPEM, publicKey := generateSecretStoreTestKey(t)
	fingerprint, err := secrets.Fingerprint(publicKey)
	if err != nil {
		t.Fatalf("fingerprint key: %v", err)
	}
	networkUUID := mustScanUUID(t, networkID)
	dbtx := &secretStoreDBTX{
		networkID:      networkUUID,
		publicKeyPEM:   publicKeyPEM,
		keyFingerprint: fingerprint,
	}
	scoped := newSecretStoreTestRequest(t, networkID, networkUUID, dbtx)
	body := `{"key":"DATABASE_PASSWORD","encrypted_value":"ignored","key_fingerprint":"stale"}`

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{name: "create", method: http.MethodPost, handler: scoped.handleCreateEncryptedSecret},
		{name: "update", method: http.MethodPut, handler: scoped.handleUpdateEncryptedSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(context.Background(), tt.method, "/v0/secrets/encrypted", strings.NewReader(body))
			tt.handler(recorder, request)

			if recorder.Code != http.StatusConflict {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusConflict, recorder.Body.String())
			}
		})
	}
	if dbtx.createArgs != nil || dbtx.updateArgs != nil {
		t.Fatalf("unexpected secret write: create=%#v update=%#v", dbtx.createArgs, dbtx.updateArgs)
	}
}

func TestEncryptedSecretWritesRejectPlaintextValueField(t *testing.T) {
	const networkID = "00000000-0000-0000-0000-000000000001"
	networkUUID := mustScanUUID(t, networkID)
	dbtx := &secretStoreDBTX{networkID: networkUUID}
	scoped := newSecretStoreTestRequest(t, networkID, networkUUID, dbtx)
	body := `{"key":"DATABASE_PASSWORD","value":"plaintext","encrypted_value":"ciphertext","key_fingerprint":"fingerprint"}`

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{name: "create", method: http.MethodPost, handler: scoped.handleCreateEncryptedSecret},
		{name: "update", method: http.MethodPut, handler: scoped.handleUpdateEncryptedSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(context.Background(), tt.method, "/v0/secrets/encrypted", strings.NewReader(body))
			tt.handler(recorder, request)

			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
			}
		})
	}
	if dbtx.createArgs != nil || dbtx.updateArgs != nil {
		t.Fatalf("unexpected secret write: create=%#v update=%#v", dbtx.createArgs, dbtx.updateArgs)
	}
}

func TestValidSecretKey(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{key: "DATABASE_PASSWORD", want: true},
		{key: "database-password", want: true},
		{key: "9INVALID"},
		{key: "nested.key"},
		{key: strings.Repeat("A", 65)},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := validSecretKey(tt.key); got != tt.want {
				t.Fatalf("validSecretKey(%q) = %t, want %t", tt.key, got, tt.want)
			}
		})
	}
}

func newSecretStoreTestRequest(t *testing.T, networkID string, networkUUID pgtype.UUID, dbtx db.DBTX) *HTTPNetworkScopedRequest {
	t.Helper()
	scope, err := networkscope.NewFactory(dbtx, nil).ForNetworkUUID(networkUUID)
	if err != nil {
		t.Fatalf("create network scope: %v", err)
	}
	return &HTTPNetworkScopedRequest{
		networkID:  networkID,
		scope:      scope,
		queries:    scope.Queries(),
		txBeginner: newPassthroughTxBeginner(dbtx),
		// Audited writes need an identifiable caller.
		authResult: AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1"}},
	}
}

func generateSecretStoreTestKey(t *testing.T) (string, *rsa.PublicKey) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	return string(encoded), &privateKey.PublicKey
}

func validSecretStoreTestEnvelope(publicKey *rsa.PublicKey, plaintextBytes int) string {
	const (
		envelopeVersion = 1
		gcmNonceSize    = 12
		gcmTagSize      = 16
	)
	envelope := make([]byte, 1+publicKey.Size()+gcmNonceSize+gcmTagSize+plaintextBytes)
	envelope[0] = envelopeVersion
	return base64.StdEncoding.EncodeToString(envelope)
}

func marshalEncryptedSecretRequest(t *testing.T, publicKey *rsa.PublicKey, fingerprint string) string {
	t.Helper()
	body, err := json.Marshal(models.WriteEncryptedSecretRequest{
		Key:            "DATABASE_PASSWORD",
		EncryptedValue: validSecretStoreTestEnvelope(publicKey, len("client-side-value")),
		KeyFingerprint: fingerprint,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return string(body)
}

func mustScanUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		t.Fatalf("scan UUID %q: %v", value, err)
	}
	return id
}

type secretStoreDBTX struct {
	networkID      pgtype.UUID
	secretID       pgtype.UUID
	publicKeyPEM   string
	keyFingerprint string
	createArgs     []any
	updateArgs     []any
	createErr      error
}

func (s *secretStoreDBTX) Exec(_ context.Context, query string, _ ...interface{}) (pgconn.CommandTag, error) {
	if strings.Contains(query, "-- name: InsertAuditEvent ") {
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (s *secretStoreDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (s *secretStoreDBTX) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	now := pgtype.Timestamptz{Time: time.Unix(1, 0).UTC(), Valid: true}
	switch {
	case strings.Contains(query, "FROM network_encryption_keys"):
		return secretStoreRow{scan: func(dest ...any) error {
			*dest[0].(*pgtype.UUID) = s.networkID
			*dest[1].(*string) = s.publicKeyPEM
			*dest[2].(*string) = s.keyFingerprint
			*dest[3].(*pgtype.UUID) = pgtype.UUID{}
			*dest[4].(*pgtype.Timestamptz) = now
			return nil
		}}
	case strings.Contains(query, "-- name: GetNetworkSecretByKeyForUpdate "):
		return s.secretWriteRow([]any{s.networkID, args[1], "stored-ciphertext"}, nil, now)
	case strings.Contains(query, "INSERT INTO network_secrets"):
		s.createArgs = append([]any(nil), args...)
		return s.secretWriteRow(args, s.createErr, now)
	case strings.Contains(query, "UPDATE network_secrets"):
		s.updateArgs = append([]any(nil), args...)
		return s.secretWriteRow(args, nil, now)
	default:
		return secretStoreRow{scan: func(...any) error { return errors.New("unexpected query row") }}
	}
}

func (s *secretStoreDBTX) secretWriteRow(args []any, queryErr error, now pgtype.Timestamptz) pgx.Row {
	return secretStoreRow{scan: func(dest ...any) error {
		if queryErr != nil {
			return queryErr
		}
		*dest[0].(*pgtype.UUID) = s.secretID
		*dest[1].(*pgtype.UUID) = s.networkID
		*dest[2].(*string) = args[1].(string)
		*dest[3].(*string) = args[2].(string)
		*dest[4].(*pgtype.Timestamptz) = now
		*dest[5].(*pgtype.Timestamptz) = now
		return nil
	}}
}

type secretStoreRow struct {
	scan func(...any) error
}

func (r secretStoreRow) Scan(dest ...any) error {
	return r.scan(dest...)
}

func TestEncryptedSecretListing(t *testing.T) {
	text := func(value string) pgtype.Text { return pgtype.Text{String: value, Valid: true} }
	for _, test := range []struct {
		name            string
		rows            []db.ListNetworkSecretsWithKeyFingerprintRow
		wantFingerprint string
		wantSecrets     []models.EncryptedSecret
	}{
		{name: "no key and no secrets", rows: []db.ListNetworkSecretsWithKeyFingerprintRow{{}}, wantSecrets: []models.EncryptedSecret{}},
		{
			name:            "a key without secrets",
			rows:            []db.ListNetworkSecretsWithKeyFingerprintRow{{KeyFingerprint: text("fingerprint")}},
			wantFingerprint: "fingerprint",
			wantSecrets:     []models.EncryptedSecret{},
		},
		{
			name: "a key with secrets",
			rows: []db.ListNetworkSecretsWithKeyFingerprintRow{
				{KeyFingerprint: text("fingerprint"), SecretKey: text("A_KEY"), EncryptedValue: text("a-ciphertext")},
				{KeyFingerprint: text("fingerprint"), SecretKey: text("B_KEY"), EncryptedValue: text("b-ciphertext")},
			},
			wantFingerprint: "fingerprint",
			wantSecrets: []models.EncryptedSecret{
				{Key: "A_KEY", EncryptedValue: "a-ciphertext"},
				{Key: "B_KEY", EncryptedValue: "b-ciphertext"},
			},
		},
		{
			name:        "secrets without a key",
			rows:        []db.ListNetworkSecretsWithKeyFingerprintRow{{SecretKey: text("A_KEY"), EncryptedValue: text("a-ciphertext")}},
			wantSecrets: []models.EncryptedSecret{{Key: "A_KEY", EncryptedValue: "a-ciphertext"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fingerprint, secrets := encryptedSecretListing(test.rows)
			if fingerprint != test.wantFingerprint {
				t.Fatalf("fingerprint = %q, want %q", fingerprint, test.wantFingerprint)
			}
			if !reflect.DeepEqual(secrets, test.wantSecrets) {
				t.Fatalf("secrets = %#v, want %#v", secrets, test.wantSecrets)
			}
		})
	}
}
