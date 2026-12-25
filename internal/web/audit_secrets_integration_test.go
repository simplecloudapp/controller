//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// newSecretsAuditRequest seeds a network and returns a request on it as an
// API key, able to encrypt environment variables.
func newSecretsAuditRequest(t *testing.T, database testsupport.DBTX) *HTTPNetworkScopedRequest {
	t.Helper()
	fixture, err := seedPatchTimestampFixture(t.Context(), database)
	require.NoError(t, err)
	scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
	scoped.environmentVariableCipher = newEnvironmentVariableTestCipher(t)
	return scoped
}

// occupyAuditEventID records an unrelated event and makes scoped reuse its
// ID, so the next audit insert fails on the primary key.
func occupyAuditEventID(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	scoped.idGenerator = &auditIDGenerator{id: auditTestEventID}
	require.NoError(t, scoped.recordAuditEvent(t.Context(), scoped.queries, audit.Draft{
		Action:   audit.Action("networks.occupy"),
		Resource: audit.Resource{ID: "occupied"},
	}))
}

func serveAuditIntegrationCall(t *testing.T, scoped *HTTPNetworkScopedRequest, call auditHandlerCall) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	call.handler(scoped, recorder, httptest.NewRequestWithContext(t.Context(), call.method, call.path, strings.NewReader(call.body)))
	return recorder
}

// storedVariables returns the network's environment variables, decrypted.
func storedVariables(t *testing.T, scoped *HTTPNetworkScopedRequest) map[string]string {
	t.Helper()
	rows, err := scoped.queries.ListNetworkEnvironmentVariables(t.Context())
	require.NoError(t, err)
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		value, err := scoped.environmentVariableCipher.Decrypt(scoped.networkID, row.VariableKey, row.EncryptedValue)
		require.NoError(t, err)
		values[row.VariableKey] = value
	}
	return values
}

func requireNoSecretsInEvents(t *testing.T, events []db.AuditEvent, secrets ...string) {
	t.Helper()
	for _, event := range events {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		requireNoneOf(t, string(encoded), secrets...)
	}
}

func TestEnvironmentVariableWritesRecordAuditEvents(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		stepTime := time.Now()

		for _, step := range []struct {
			call        auditHandlerCall
			wantStatus  int
			wantAction  string
			wantChanges string
			wantValues  map[string]string
		}{
			{
				call: createVariableCall, wantStatus: http.StatusCreated, wantAction: "environment_variables.create",
				wantChanges: `{"key": {"from": null, "to": "MOTD_SUFFIX"}, "value": {"changed": true}}`,
				wantValues:  map[string]string{auditTestVariableKey: auditTestNewVariableValue},
			},
			{
				// An update to the same value changes nothing and records nothing.
				call: updateVariableCall, wantStatus: http.StatusOK,
				wantValues: map[string]string{auditTestVariableKey: auditTestNewVariableValue},
			},
			{
				call: auditHandlerCall{
					handler: updateVariableCall.handler, method: http.MethodPut, path: updateVariableCall.path,
					body: environmentVariableWriteBody(auditTestOldVariableValue),
				},
				wantStatus: http.StatusOK, wantAction: "environment_variables.update",
				wantChanges: `{"value": {"changed": true}}`,
				wantValues:  map[string]string{auditTestVariableKey: auditTestOldVariableValue},
			},
			{
				call: deleteVariableCall, wantStatus: http.StatusOK, wantAction: "environment_variables.delete",
				wantChanges: `{"key": {"from": "MOTD_SUFFIX", "to": null}, "value": {"changed": true}}`,
				wantValues:  map[string]string{},
			},
		} {
			// Each step happens later, so the newest event is listed first.
			stepTime = stepTime.Add(time.Second)
			scoped.clock = clock.NewFixed(stepTime)
			ciphertexts := storedCiphertexts(t, scoped)
			eventsBefore := len(listAllAuditEvents(t, scoped))
			response := serveAuditIntegrationCall(t, scoped, step.call)

			require.Equal(t, step.wantStatus, response.Code, response.Body.String())
			require.Equal(t, step.wantValues, storedVariables(t, scoped))
			events := listAllAuditEvents(t, scoped)
			if step.wantAction == "" {
				require.Len(t, events, eventsBefore)
				continue
			}
			event := events[0]
			require.Equal(t, step.wantAction, event.Action)
			require.Equal(t, "environment_variables", event.ResourceType)
			require.Equal(t, auditTestVariableKey, event.ResourceID)
			require.Equal(t, "api_key", event.ActorType)
			require.JSONEq(t, step.wantChanges, string(event.Changes))
			requireNoSecretsInEvents(t, events, append(ciphertexts, auditTestOldVariableValue, auditTestNewVariableValue)...)
		}
		require.Len(t, listAllAuditEvents(t, scoped), 3)
		return nil
	}))
}

// storedCiphertexts returns the network's stored environment variable
// ciphertexts.
func storedCiphertexts(t *testing.T, scoped *HTTPNetworkScopedRequest) []string {
	t.Helper()
	rows, err := scoped.queries.ListNetworkEnvironmentVariables(t.Context())
	require.NoError(t, err)
	ciphertexts := make([]string, len(rows))
	for i, row := range rows {
		ciphertexts[i] = row.EncryptedValue
	}
	return ciphertexts
}

func TestEnvironmentVariableWritesRollBackWhenAuditFails(t *testing.T) {
	for _, test := range []struct {
		name     string
		call     auditHandlerCall
		existing bool
	}{
		{name: "create", call: createVariableCall},
		{name: "update", call: updateVariableCall, existing: true},
		{name: "delete", call: deleteVariableCall, existing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				scoped := newSecretsAuditRequest(t, database)
				if test.existing {
					response := serveAuditIntegrationCall(t, scoped, auditHandlerCall{
						handler: createVariableCall.handler, method: http.MethodPost, path: createVariableCall.path,
						body: environmentVariableWriteBody(auditTestOldVariableValue),
					})
					require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
				}
				before := storedVariables(t, scoped)
				eventsBefore := len(listAllAuditEvents(t, scoped))
				occupyAuditEventID(t, scoped)

				response := serveAuditIntegrationCall(t, scoped, test.call)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				require.Equal(t, before, storedVariables(t, scoped), "the write must roll back with the failed audit insert")
				require.Len(t, listAllAuditEvents(t, scoped), eventsBefore+1, "only the occupying event exists")
				requireNoneOf(t, response.Body.String(), auditTestOldVariableValue, auditTestNewVariableValue)
				return nil
			}))
		})
	}
}

func TestEnvironmentVariableUpdateRepairsUndecryptableStoredValue(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		_, err := scoped.queries.CreateNetworkEnvironmentVariable(t.Context(), auditTestVariableKey, auditTestCorruptStoredValue)
		require.NoError(t, err)

		response := serveAuditIntegrationCall(t, scoped, updateVariableCall)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, map[string]string{auditTestVariableKey: auditTestNewVariableValue}, storedVariables(t, scoped),
			"the write repaired the stored value")
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.JSONEq(t, `{"key": {"from": null, "to": "MOTD_SUFFIX"}, "value": {"changed": true}}`, string(events[0].Changes))
		requireNoSecretsInEvents(t, events, auditTestCorruptStoredValue, "1e400", auditTestNewVariableValue)
		return nil
	}))
}

// registerSecretAuditKey stores the test network key for secret writes.
func registerSecretAuditKey(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	pemKey, _, fingerprint := secretAuditKey(t)
	_, err := scoped.queries.ClaimNetworkEncryptionKey(t.Context(), pemKey, fingerprint, pgtype.UUID{})
	require.NoError(t, err)
}

// storedSecrets returns the network's stored secret ciphertexts by key.
func storedSecrets(t *testing.T, scoped *HTTPNetworkScopedRequest) map[string]string {
	t.Helper()
	rows, err := scoped.queries.ListNetworkSecretsWithValues(t.Context())
	require.NoError(t, err)
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.SecretKey] = row.EncryptedValue
	}
	return values
}

func TestSecretWritesRecordAuditEvents(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		registerSecretAuditKey(t, scoped)
		first, firstTail := sentinelSecretEnvelope(t, "secret-sentinel-first-61c3")
		second, secondTail := sentinelSecretEnvelope(t, "secret-sentinel-second-a5e8")
		stepTime := time.Now()

		for _, step := range []struct {
			call        auditHandlerCall
			wantStatus  int
			wantAction  string
			wantChanges string
			wantStored  map[string]string
		}{
			{
				call: secretWriteCall(t, http.MethodPost, first), wantStatus: http.StatusCreated, wantAction: "secrets.create",
				wantChanges: `{"key": {"from": null, "to": "DATABASE_PASSWORD"}, "encrypted_value": {"changed": true}}`,
				wantStored:  map[string]string{auditTestSecretKey: first},
			},
			{
				// Resending the stored envelope changes nothing and records nothing.
				call: secretWriteCall(t, http.MethodPut, first), wantStatus: http.StatusOK,
				wantStored: map[string]string{auditTestSecretKey: first},
			},
			{
				call: secretWriteCall(t, http.MethodPut, second), wantStatus: http.StatusOK, wantAction: "secrets.update",
				wantChanges: `{"encrypted_value": {"changed": true}}`,
				wantStored:  map[string]string{auditTestSecretKey: second},
			},
			{
				call: deleteSecretCall, wantStatus: http.StatusOK, wantAction: "secrets.delete",
				wantChanges: `{"key": {"from": "DATABASE_PASSWORD", "to": null}, "encrypted_value": {"changed": true}}`,
				wantStored:  map[string]string{},
			},
		} {
			stepTime = stepTime.Add(time.Second)
			scoped.clock = clock.NewFixed(stepTime)
			eventsBefore := len(listAllAuditEvents(t, scoped))

			response := serveAuditIntegrationCall(t, scoped, step.call)

			require.Equal(t, step.wantStatus, response.Code, response.Body.String())
			require.Equal(t, step.wantStored, storedSecrets(t, scoped))
			events := listAllAuditEvents(t, scoped)
			if step.wantAction == "" {
				require.Len(t, events, eventsBefore)
				continue
			}
			event := events[0]
			require.Equal(t, step.wantAction, event.Action)
			require.Equal(t, "secrets", event.ResourceType)
			require.Equal(t, auditTestSecretKey, event.ResourceID)
			require.JSONEq(t, step.wantChanges, string(event.Changes))
			requireNoSecretsInEvents(t, events, first, firstTail, second, secondTail)
		}
		require.Len(t, listAllAuditEvents(t, scoped), 3)
		return nil
	}))
}

func TestSecretWritesRollBackWhenAuditFails(t *testing.T) {
	for _, test := range []struct {
		name     string
		method   string
		existing bool
	}{
		{name: "create", method: http.MethodPost},
		{name: "update", method: http.MethodPut, existing: true},
		{name: "delete", method: http.MethodDelete, existing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				scoped := newSecretsAuditRequest(t, database)
				registerSecretAuditKey(t, scoped)
				stored, _ := sentinelSecretEnvelope(t, "secret-sentinel-stored-0c6b")
				submitted, _ := sentinelSecretEnvelope(t, "secret-sentinel-submitted-e3a9")
				if test.existing {
					_, err := scoped.queries.CreateNetworkSecret(t.Context(), auditTestSecretKey, stored)
					require.NoError(t, err)
				}
				call := deleteSecretCall
				if test.method != http.MethodDelete {
					call = secretWriteCall(t, test.method, submitted)
				}
				before := storedSecrets(t, scoped)
				occupyAuditEventID(t, scoped)

				response := serveAuditIntegrationCall(t, scoped, call)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				require.Equal(t, before, storedSecrets(t, scoped), "the write must roll back with the failed audit insert")
				require.Len(t, listAllAuditEvents(t, scoped), 1, "only the occupying event exists")
				return nil
			}))
		})
	}
}
