package web

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/secrets"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

// auditHandlerDB fakes the database for the secret, environment variable, and
// serverhost handlers. Its transactions share its log, so log shows every
// statement by its sqlc query name in order, together with Begin, Commit, and
// Rollback. It rejects an audit event recorded outside a transaction, which
// would survive the write's rollback.
type auditHandlerDB struct {
	pgx.Tx
	t *testing.T

	// rows holds what each QueryRow returns, by sqlc query name.
	rows                map[string]pgx.Row
	serverhostPasswords []db.McNetworkPassword
	auditErr            error

	log    []string
	args   map[string][]any
	audits []db.InsertAuditEventParams
}

func newAuditHandlerDB(t *testing.T, rows map[string]pgx.Row) *auditHandlerDB {
	t.Helper()
	return &auditHandlerDB{t: t, rows: rows, args: map[string][]any{}}
}

// request returns a scoped request on d for a JWT user with full permissions.
func (d *auditHandlerDB) request() *HTTPNetworkScopedRequest {
	d.t.Helper()
	scope, err := networkscope.NewFactory(d, nil).ForNetwork(auditTestNetworkID)
	require.NoError(d.t, err)
	claims := claimsWithPermissions(auditTestNetworkID, []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}})
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	return &HTTPNetworkScopedRequest{
		networkID:                 auditTestNetworkID,
		scope:                     scope,
		queries:                   scope.Queries(),
		txBeginner:                d,
		publisher:                 events.NewEventPublisher(nil, nil, nil),
		authResult:                AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: claims},
		clock:                     clock.NewFixed(auditTestTime),
		idGenerator:               &auditIDGenerator{id: auditTestEventID},
		requestID:                 "request-1",
		environmentVariableCipher: newEnvironmentVariableTestCipher(d.t),
	}
}

func (d *auditHandlerDB) Begin(context.Context) (pgx.Tx, error) {
	d.log = append(d.log, "Begin")
	return auditHandlerTx{db: d}, nil
}

// auditHandlerTx is a transaction on an auditHandlerDB.
type auditHandlerTx struct {
	pgx.Tx
	db *auditHandlerDB
}

func (tx auditHandlerTx) Commit(context.Context) error {
	tx.db.log = append(tx.db.log, "Commit")
	return nil
}

func (tx auditHandlerTx) Rollback(context.Context) error {
	tx.db.log = append(tx.db.log, "Rollback")
	return nil
}

func (tx auditHandlerTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return tx.db.exec(true, query, args)
}

func (tx auditHandlerTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	return tx.db.Query(ctx, query, args...)
}

func (tx auditHandlerTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return tx.db.QueryRow(ctx, query, args...)
}

func (d *auditHandlerDB) logQuery(query string, args []any) string {
	match := sqlcQueryName.FindStringSubmatch(query)
	if match == nil {
		d.t.Errorf("query without a sqlc name: %s", query)
		return ""
	}
	d.log = append(d.log, match[1])
	d.args[match[1]] = append([]any(nil), args...)
	return match[1]
}

func (d *auditHandlerDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return d.exec(false, query, args)
}

func (d *auditHandlerDB) exec(inTransaction bool, query string, args []any) (pgconn.CommandTag, error) {
	switch name := d.logQuery(query, args); name {
	case "InsertAuditEvent":
		if !inTransaction {
			d.t.Errorf("audit event recorded outside the write's transaction")
			return pgconn.CommandTag{}, errors.New("audit event recorded outside a transaction")
		}
		var params db.InsertAuditEventParams
		setFieldsFromArgs(d.t, &params, args)
		d.audits = append(d.audits, params)
		return pgconn.NewCommandTag("INSERT 0 1"), d.auditErr
	case "DeleteServerhostByNetwork", "DeleteNetworkPasswordByNetwork":
		return pgconn.NewCommandTag("DELETE 1"), nil
	default:
		d.t.Errorf("unexpected exec %s", name)
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", name)
	}
}

func (d *auditHandlerDB) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	name := d.logQuery(query, args)
	if name == "GetServerhostPasswordsByNetworkForUpdate" {
		values := make([]any, len(d.serverhostPasswords))
		for i, password := range d.serverhostPasswords {
			values[i] = password
		}
		return &reflectRows{values: values}, nil
	}
	d.t.Errorf("unexpected query %s", name)
	return nil, fmt.Errorf("unexpected query %s", name)
}

func (d *auditHandlerDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: errors.New("the tests use a JWT user")}
	}
	name := d.logQuery(query, args)
	if row, ok := d.rows[name]; ok {
		return row
	}
	d.t.Errorf("unexpected query row %s", name)
	return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
}

// scalarRow scans a single value, which may itself be a struct such as
// pgtype.UUID.
type scalarRow struct {
	value any
}

func (r scalarRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan %T into %d columns", r.value, len(dest))
	}
	reflect.ValueOf(dest[0]).Elem().Set(reflect.ValueOf(r.value))
	return nil
}

type auditHandlerCall struct {
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	method  string
	path    string
	body    string
}

// serve runs the call with a wide event on both the request context and the
// response writer, as the HTTP middleware sets it up, and returns both.
func (c auditHandlerCall) serve(t *testing.T, s *HTTPNetworkScopedRequest) (*httptest.ResponseRecorder, *wideevent.WideEvent) {
	t.Helper()
	wide := wideevent.NewHTTPEvent(c.method, c.path)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide), c.method, c.path, strings.NewReader(c.body))
	c.handler(s, NewResponseCapture(recorder, wide), request)
	return recorder, wide
}

// requireAuditFailureReported serves call, whose audit insert fails, and
// checks that the response is a 500 and that the wide event carries the
// insert's error as an internal error.
func requireAuditFailureReported(t *testing.T, s *HTTPNetworkScopedRequest, call auditHandlerCall) {
	t.Helper()

	recorder, wide := call.serve(t, s)

	require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
	require.Equal(t, wideEventErrorTypeInternal, wide.ErrorType)
	require.Contains(t, wide.ErrorMessage, "audit insert failed")
}

// wideEventText returns every field of wide as JSON.
func wideEventText(t *testing.T, wide *wideevent.WideEvent) string {
	t.Helper()
	encoder := zapcore.NewMapObjectEncoder()
	for _, field := range wide.ToFields() {
		field.AddTo(encoder)
	}
	encoded, err := json.Marshal(encoder.Fields)
	require.NoError(t, err)
	return string(encoded)
}

// wideEventField returns the string field key of wide, or "".
func wideEventField(wide *wideevent.WideEvent, key string) string {
	for _, field := range wide.ToFields() {
		if field.Key == key {
			return field.String
		}
	}
	return ""
}

// requireNoSecretsRecorded checks that none of secrets reached a recorded
// event or the request's wide event.
func requireNoSecretsRecorded(t *testing.T, d *auditHandlerDB, wide *wideevent.WideEvent, secrets ...string) {
	t.Helper()
	for _, event := range d.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		requireNoneOf(t, string(encoded), secrets...)
	}
	requireNoneOf(t, wideEventText(t, wide), secrets...)
}

// requireAuditEvent checks that exactly one event was recorded, by the
// request's caller, for action on resource, and returns it.
func requireAuditEvent(t *testing.T, d *auditHandlerDB, action, resourceType, resourceID, resourceName string) db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, 1)
	event := d.audits[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, resourceType, event.ResourceType)
	require.Equal(t, resourceID, event.ResourceID)
	require.Equal(t, pgtype.Text{String: resourceName, Valid: resourceName != ""}, event.ResourceName)
	require.Equal(t, "user", event.ActorType)
	require.Equal(t, "user-1", event.ActorID)
	require.Equal(t, "request-1", event.RequestID)
	return event
}

// environmentVariableHandlerDB returns a database holding the test variable
// with auditTestOldVariableValue.
func environmentVariableHandlerDB(t *testing.T) (*auditHandlerDB, db.NetworkEnvironmentVariable) {
	t.Helper()
	stored := auditTestStoredVariable(t, auditTestOldVariableValue)
	return newAuditHandlerDB(t, map[string]pgx.Row{
		"GetNetworkEnvironmentVariableByKeyForUpdate": reflectRow{value: stored},
		"CreateNetworkEnvironmentVariable":            reflectRow{value: stored},
		"UpdateNetworkEnvironmentVariable":            reflectRow{value: stored},
		"DeleteNetworkEnvironmentVariableByKey":       scalarRow{value: stored.ID},
	}), stored
}

func environmentVariableWriteBody(value string) string {
	return `{"key": "` + auditTestVariableKey + `", "value": "` + value + `"}`
}

var (
	createVariableCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleCreateEnvironmentVariable,
		method:  http.MethodPost, path: "/v0/environment-variables",
		body: environmentVariableWriteBody(auditTestNewVariableValue),
	}
	updateVariableCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleUpdateEnvironmentVariable,
		method:  http.MethodPut, path: "/v0/environment-variables",
		body: environmentVariableWriteBody(auditTestNewVariableValue),
	}
	deleteVariableCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleDeleteEnvironmentVariable,
		method:  http.MethodDelete, path: "/v0/environment-variables?key=" + auditTestVariableKey,
	}
)

// variableSecrets returns every value of the test variable that must stay
// out of audit events and wide events: both plaintexts and both ciphertexts.
func variableSecrets(d *auditHandlerDB, stored db.NetworkEnvironmentVariable) []string {
	secrets := []string{auditTestOldVariableValue, auditTestNewVariableValue, stored.EncryptedValue}
	for _, write := range []string{"CreateNetworkEnvironmentVariable", "UpdateNetworkEnvironmentVariable"} {
		if args := d.args[write]; len(args) == 3 {
			secrets = append(secrets, args[2].(string))
		}
	}
	return secrets
}

func TestEnvironmentVariableHandlersRecordAuditEvents(t *testing.T) {
	sameValue := updateVariableCall
	sameValue.body = environmentVariableWriteBody(auditTestOldVariableValue)
	for _, test := range []struct {
		name        string
		call        auditHandlerCall
		wantStatus  int
		wantLog     []string
		wantAction  string
		wantChanges string
	}{
		{
			name:        "create",
			call:        createVariableCall,
			wantStatus:  http.StatusCreated,
			wantLog:     []string{"Begin", "CreateNetworkEnvironmentVariable", "InsertAuditEvent", "Commit"},
			wantAction:  "environment_variables.create",
			wantChanges: `{"key": {"from": null, "to": "MOTD_SUFFIX"}, "value": {"changed": true}}`,
		},
		{
			name:       "update",
			call:       updateVariableCall,
			wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetNetworkEnvironmentVariableByKeyForUpdate", "UpdateNetworkEnvironmentVariable", "InsertAuditEvent", "Commit",
			},
			wantAction:  "environment_variables.update",
			wantChanges: `{"value": {"changed": true}}`,
		},
		{
			name:       "update to the same value",
			call:       sameValue,
			wantStatus: http.StatusOK,
			// An update to the same value changes nothing, so it records nothing.
			wantLog: []string{"Begin", "GetNetworkEnvironmentVariableByKeyForUpdate", "UpdateNetworkEnvironmentVariable", "Commit"},
		},
		{
			name:        "delete",
			call:        deleteVariableCall,
			wantStatus:  http.StatusOK,
			wantLog:     []string{"Begin", "DeleteNetworkEnvironmentVariableByKey", "InsertAuditEvent", "Commit"},
			wantAction:  "environment_variables.delete",
			wantChanges: `{"key": {"from": "MOTD_SUFFIX", "to": null}, "value": {"changed": true}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, stored := environmentVariableHandlerDB(t)

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			if test.wantAction == "" {
				require.Empty(t, d.audits)
			} else {
				event := requireAuditEvent(t, d, test.wantAction, "environment_variables", auditTestVariableKey, auditTestVariableKey)
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			requireNoSecretsRecorded(t, d, wide, variableSecrets(d, stored)...)
		})
	}
}

func TestEnvironmentVariableHandlersRecordNothingOnRejection(t *testing.T) {
	existing := &pgconn.PgError{Code: uniqueViolationCode, ConstraintName: networkEnvironmentVariableKeyConstraint}
	invalidKey := createVariableCall
	invalidKey.body = `{"key": "1-invalid", "value": "` + auditTestNewVariableValue + `"}`
	missingValue := updateVariableCall
	missingValue.body = `{"key": "` + auditTestVariableKey + `"}`
	invalidDeleteKey := deleteVariableCall
	invalidDeleteKey.path = "/v0/environment-variables?key=1-invalid"
	for _, test := range []struct {
		name       string
		call       auditHandlerCall
		rows       map[string]pgx.Row
		wantStatus int
	}{
		{name: "create with an invalid key", call: invalidKey, wantStatus: http.StatusBadRequest},
		{name: "update without a value", call: missingValue, wantStatus: http.StatusBadRequest},
		{name: "delete with an invalid key", call: invalidDeleteKey, wantStatus: http.StatusBadRequest},
		{
			name: "create an existing key", call: createVariableCall, wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"CreateNetworkEnvironmentVariable": reflectRow{err: existing}},
		},
		{
			name: "update a missing key", call: updateVariableCall, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"GetNetworkEnvironmentVariableByKeyForUpdate": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "delete a missing key", call: deleteVariableCall, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"DeleteNetworkEnvironmentVariableByKey": reflectRow{err: pgx.ErrNoRows}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, stored := environmentVariableHandlerDB(t)
			for name, row := range test.rows {
				d.rows[name] = row
			}

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
			requireNoSecretsRecorded(t, d, wide, variableSecrets(d, stored)...)
			requireNoneOf(t, response.Body.String(), variableSecrets(d, stored)...)
		})
	}
}

func TestEnvironmentVariableUpdateRepairsUndecryptableValuesAndStillRecords(t *testing.T) {
	d, stored := environmentVariableHandlerDB(t)
	stored.EncryptedValue = auditTestCorruptStoredValue
	d.rows["GetNetworkEnvironmentVariableByKeyForUpdate"] = reflectRow{value: stored}

	response, wide := updateVariableCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, d.log, "Commit")
	event := requireAuditEvent(t, d, "environment_variables.update", "environment_variables", auditTestVariableKey, auditTestVariableKey)
	require.JSONEq(t, `{"key": {"from": null, "to": "MOTD_SUFFIX"}, "value": {"changed": true}}`, string(event.Changes),
		"an undecryptable stored value records the new values from null")
	require.Equal(t, "audit before values are unreadable: stored environment variable value cannot be decrypted",
		wideEventField(wide, "audit_values_unreadable"))
	requireNoSecretsRecorded(t, d, wide, append(variableSecrets(d, stored), "1e400", "corrupt-value")...)
}

const auditTestSecretKey = "DATABASE_PASSWORD"

// secretAuditTestKey is one network key for every secret handler test, as
// generating RSA keys is slow.
var secretAuditTestKey = struct {
	once        sync.Once
	pem         string
	publicKey   *rsa.PublicKey
	fingerprint string
}{}

func secretAuditKey(t *testing.T) (pemKey string, publicKey *rsa.PublicKey, fingerprint string) {
	t.Helper()
	key := &secretAuditTestKey
	key.once.Do(func() {
		key.pem, key.publicKey = generateSecretStoreTestKey(t)
		var err error
		key.fingerprint, err = secrets.Fingerprint(key.publicKey)
		require.NoError(t, err)
	})
	require.NotNil(t, key.publicKey)
	return key.pem, key.publicKey, key.fingerprint
}

// sentinelSecretEnvelope returns a structurally valid envelope whose
// ciphertext is sentinel, and the tail of its encoding, which spells the
// sentinel in base64 and must never be recorded.
func sentinelSecretEnvelope(t *testing.T, sentinel string) (envelope, tail string) {
	t.Helper()
	_, publicKey, _ := secretAuditKey(t)
	raw := make([]byte, 1+publicKey.Size()+12+16, 1+publicKey.Size()+12+16+len(sentinel))
	raw[0] = 1
	raw = append(raw, sentinel...)
	envelope = base64.StdEncoding.EncodeToString(raw)
	return envelope, envelope[len(envelope)-24:]
}

type secretAuditTestValues struct {
	stored, storedTail    string
	submitted, submitTail string
}

func (v secretAuditTestValues) secrets() []string {
	return []string{v.stored, v.storedTail, v.submitted, v.submitTail}
}

// secretHandlerDB returns a database holding the network key and the test
// secret, and the envelopes the tests store and submit.
func secretHandlerDB(t *testing.T) (*auditHandlerDB, secretAuditTestValues) {
	t.Helper()
	pemKey, _, fingerprint := secretAuditKey(t)
	var values secretAuditTestValues
	values.stored, values.storedTail = sentinelSecretEnvelope(t, "secret-sentinel-stored-31f0")
	values.submitted, values.submitTail = sentinelSecretEnvelope(t, "secret-sentinel-submitted-8d7c")
	stored := db.NetworkSecret{
		ID:             mustScanUUID(t, "00000000-0000-0000-0000-0000000000c2"),
		McNetworkID:    mustScanUUID(t, auditTestNetworkID),
		SecretKey:      auditTestSecretKey,
		EncryptedValue: values.stored,
	}
	encryptionKey := db.NetworkEncryptionKey{
		McNetworkID:    mustScanUUID(t, auditTestNetworkID),
		PublicKeyPem:   pemKey,
		KeyFingerprint: fingerprint,
	}
	return newAuditHandlerDB(t, map[string]pgx.Row{
		"GetNetworkEncryptionKey":         reflectRow{value: encryptionKey},
		"GetNetworkEncryptionKeyForShare": reflectRow{value: encryptionKey},
		"GetNetworkSecretByKeyForUpdate":  reflectRow{value: stored},
		"CreateNetworkSecret":             reflectRow{value: stored},
		"UpdateNetworkSecret":             reflectRow{value: stored},
		"DeleteNetworkSecretByKey":        scalarRow{value: stored.ID},
	}), values
}

func secretWriteCall(t *testing.T, method, envelope string) auditHandlerCall {
	t.Helper()
	_, _, fingerprint := secretAuditKey(t)
	handler := (*HTTPNetworkScopedRequest).handleCreateEncryptedSecret
	if method == http.MethodPut {
		handler = (*HTTPNetworkScopedRequest).handleUpdateEncryptedSecret
	}
	body, err := json.Marshal(map[string]string{"key": auditTestSecretKey, "encrypted_value": envelope, "key_fingerprint": fingerprint})
	require.NoError(t, err)
	return auditHandlerCall{handler: handler, method: method, path: "/v0/secrets/encrypted", body: string(body)}
}

var deleteSecretCall = auditHandlerCall{
	handler: (*HTTPNetworkScopedRequest).handleDeleteSecret,
	method:  http.MethodDelete, path: "/v0/secrets?key=" + auditTestSecretKey,
}

func TestSecretHandlersRecordAuditEvents(t *testing.T) {
	_, values := secretHandlerDB(t)
	for _, test := range []struct {
		name        string
		call        auditHandlerCall
		wantStatus  int
		wantLog     []string
		wantAction  string
		wantChanges string
	}{
		{
			name:        "create",
			call:        secretWriteCall(t, http.MethodPost, values.submitted),
			wantStatus:  http.StatusCreated,
			wantLog:     []string{"GetNetworkEncryptionKey", "Begin", "GetNetworkEncryptionKeyForShare", "CreateNetworkSecret", "InsertAuditEvent", "Commit"},
			wantAction:  "secrets.create",
			wantChanges: `{"key": {"from": null, "to": "DATABASE_PASSWORD"}, "encrypted_value": {"changed": true}}`,
		},
		{
			name:       "update",
			call:       secretWriteCall(t, http.MethodPut, values.submitted),
			wantStatus: http.StatusOK,
			wantLog: []string{
				"GetNetworkEncryptionKey", "Begin", "GetNetworkEncryptionKeyForShare", "GetNetworkSecretByKeyForUpdate", "UpdateNetworkSecret", "InsertAuditEvent", "Commit",
			},
			wantAction:  "secrets.update",
			wantChanges: `{"encrypted_value": {"changed": true}}`,
		},
		{
			name:       "update with the stored envelope",
			call:       secretWriteCall(t, http.MethodPut, values.stored),
			wantStatus: http.StatusOK,
			// Resending the stored envelope changes nothing, so it records nothing.
			wantLog: []string{"GetNetworkEncryptionKey", "Begin", "GetNetworkEncryptionKeyForShare", "GetNetworkSecretByKeyForUpdate", "UpdateNetworkSecret", "Commit"},
		},
		{
			name:        "delete",
			call:        deleteSecretCall,
			wantStatus:  http.StatusOK,
			wantLog:     []string{"Begin", "DeleteNetworkSecretByKey", "InsertAuditEvent", "Commit"},
			wantAction:  "secrets.delete",
			wantChanges: `{"key": {"from": "DATABASE_PASSWORD", "to": null}, "encrypted_value": {"changed": true}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, values := secretHandlerDB(t)

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			if test.wantAction == "" {
				require.Empty(t, d.audits)
			} else {
				event := requireAuditEvent(t, d, test.wantAction, "secrets", auditTestSecretKey, auditTestSecretKey)
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			requireNoSecretsRecorded(t, d, wide, values.secrets()...)
			requireNoneOf(t, response.Body.String(), values.secrets()...)
		})
	}
}

func TestSecretHandlersRecordNothingOnRejection(t *testing.T) {
	_, values := secretHandlerDB(t)
	staleFingerprint := secretWriteCall(t, http.MethodPost, values.submitted)
	staleFingerprint.body = strings.Replace(staleFingerprint.body, `"key_fingerprint":"`, `"key_fingerprint":"stale`, 1)
	plaintextField := secretWriteCall(t, http.MethodPut, values.submitted)
	plaintextField.body = strings.Replace(plaintextField.body, `{`, `{"value":"secret-sentinel-plaintext-5e21",`, 1)
	invalidDeleteKey := deleteSecretCall
	invalidDeleteKey.path = "/v0/secrets?key=1.invalid"
	existing := &pgconn.PgError{Code: uniqueViolationCode, ConstraintName: networkSecretKeyUniqueConstraint}
	for _, test := range []struct {
		name       string
		call       auditHandlerCall
		rows       map[string]pgx.Row
		wantStatus int
	}{
		{name: "write with a stale fingerprint", call: staleFingerprint, wantStatus: http.StatusConflict},
		{name: "write with an invalid envelope", call: secretWriteCall(t, http.MethodPost, "secret-sentinel-invalid-envelope-0b9a!"), wantStatus: http.StatusBadRequest},
		{name: "write with a plaintext value", call: plaintextField, wantStatus: http.StatusBadRequest},
		{name: "delete with an invalid key", call: invalidDeleteKey, wantStatus: http.StatusBadRequest},
		{
			name: "create an existing key", call: secretWriteCall(t, http.MethodPost, values.submitted), wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"CreateNetworkSecret": reflectRow{err: existing}},
		},
		{
			name: "create after the key was deleted", call: secretWriteCall(t, http.MethodPost, values.submitted), wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"GetNetworkEncryptionKeyForShare": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "create after the key was replaced", call: secretWriteCall(t, http.MethodPost, values.submitted), wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"GetNetworkEncryptionKeyForShare": reflectRow{value: db.NetworkEncryptionKey{KeyFingerprint: "replaced"}}},
		},
		{
			name: "update after the key was deleted", call: secretWriteCall(t, http.MethodPut, values.submitted), wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"GetNetworkEncryptionKeyForShare": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "update after the key was replaced", call: secretWriteCall(t, http.MethodPut, values.submitted), wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"GetNetworkEncryptionKeyForShare": reflectRow{value: db.NetworkEncryptionKey{KeyFingerprint: "replaced"}}},
		},
		{
			name: "update a missing key", call: secretWriteCall(t, http.MethodPut, values.submitted), wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"GetNetworkSecretByKeyForUpdate": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "delete a missing key", call: deleteSecretCall, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"DeleteNetworkSecretByKey": reflectRow{err: pgx.ErrNoRows}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, values := secretHandlerDB(t)
			for name, row := range test.rows {
				d.rows[name] = row
			}

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
			secrets := append(values.secrets(), "secret-sentinel-plaintext", "secret-sentinel-invalid-envelope")
			requireNoSecretsRecorded(t, d, wide, secrets...)
			requireNoneOf(t, response.Body.String(), secrets...)
		})
	}
}

// encryptionKeyDeleteHandlerDB returns a database holding the network key and
// no secrets.
func encryptionKeyDeleteHandlerDB(t *testing.T) *auditHandlerDB {
	t.Helper()
	pemKey, _, fingerprint := secretAuditKey(t)
	return newAuditHandlerDB(t, map[string]pgx.Row{
		"DeleteNetworkEncryptionKey": reflectRow{value: db.NetworkEncryptionKey{
			McNetworkID:    mustScanUUID(t, auditTestNetworkID),
			PublicKeyPem:   pemKey,
			KeyFingerprint: fingerprint,
		}},
		"NetworkHasSecrets": scalarRow{value: false},
	})
}

var deleteEncryptionKeyCall = auditHandlerCall{
	handler: (*HTTPNetworkScopedRequest).handleDeleteEncryptionKey,
	method:  http.MethodDelete, path: "/v0/secrets/encryption-key",
}

func TestDeleteEncryptionKeyRecordsAuditEvent(t *testing.T) {
	pemKey, _, fingerprint := secretAuditKey(t)
	d := encryptionKeyDeleteHandlerDB(t)

	response, wide := deleteEncryptionKeyCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{"key_fingerprint": "`+fingerprint+`", "message": "Encryption key deleted successfully"}`, response.Body.String())
	require.Equal(t, []string{"Begin", "DeleteNetworkEncryptionKey", "NetworkHasSecrets", "InsertAuditEvent", "Commit"}, d.log)
	event := requireAuditEvent(t, d, "secrets.delete_encryption_key", "secrets", auditTestNetworkID, "")
	require.JSONEq(t, `{"key_fingerprint": {"from": "`+fingerprint+`", "to": null}, "public_key_pem": {"changed": true}}`, string(event.Changes))
	requireNoSecretsRecorded(t, d, wide, pemSecrets(pemKey)...)
	requireNoneOf(t, response.Body.String(), pemSecrets(pemKey)...)
}

func TestDeleteEncryptionKeyRecordsNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		rows       map[string]pgx.Row
		auditErr   error
		wantStatus int
	}{
		{
			name: "no key is registered", wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"DeleteNetworkEncryptionKey": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "the network stores secrets", wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"NetworkHasSecrets": scalarRow{value: true}},
		},
		{
			name: "the secret check fails", wantStatus: http.StatusInternalServerError,
			rows: map[string]pgx.Row{"NetworkHasSecrets": reflectRow{err: errors.New("connection lost")}},
		},
		{name: "the audit insert fails", auditErr: errors.New("audit insert failed"), wantStatus: http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := encryptionKeyDeleteHandlerDB(t)
			for name, row := range test.rows {
				d.rows[name] = row
			}
			d.auditErr = test.auditErr

			response, _ := deleteEncryptionKeyCall.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.NotContains(t, d.log, "Commit")
			require.Contains(t, d.log, "Rollback")
		})
	}
}
