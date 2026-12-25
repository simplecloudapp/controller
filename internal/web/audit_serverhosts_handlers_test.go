package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// pemSecrets returns the PEM and a chunk of its body, neither of which may
// be recorded.
func pemSecrets(pemKey string) []string {
	body := strings.Split(pemKey, "\n")[1]
	return []string{pemKey, body}
}

// encryptionKeyHandlerDB returns a database holding the test serverhost and
// no encryption key.
func encryptionKeyHandlerDB(t *testing.T) *auditHandlerDB {
	t.Helper()
	return newAuditHandlerDB(t, map[string]pgx.Row{
		"GetServerhostByIDAndNetwork": reflectRow{value: auditTestServerhost(t)},
		"ClaimNetworkEncryptionKey":   reflectRow{value: db.NetworkEncryptionKey{McNetworkID: mustScanUUID(t, auditTestNetworkID)}},
	})
}

func registerKeyCall(t *testing.T, serverhostID string) auditHandlerCall {
	t.Helper()
	pemKey, _, _ := secretAuditKey(t)
	body, err := json.Marshal(models.RegisterEncryptionKeyRequest{PublicKeyPem: pemKey, ServerhostID: serverhostID})
	require.NoError(t, err)
	return auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleRegisterEncryptionKey,
		method:  http.MethodPost, path: "/v0/secrets/encryption-key", body: string(body),
	}
}

func TestRegisterEncryptionKeyRecordsAuditEventWhenStored(t *testing.T) {
	pemKey, _, _ := secretAuditKey(t)
	for _, test := range []struct {
		name         string
		serverhostID string
		wantLog      []string
		wantID       string
		wantName     string
	}{
		{
			name:         "by a serverhost",
			serverhostID: auditSecretsTestServerhostID,
			wantLog:      []string{"GetServerhostByIDAndNetwork", "Begin", "ClaimNetworkEncryptionKey", "InsertAuditEvent", "Commit"},
			wantID:       auditSecretsTestServerhostID,
			wantName:     "host-a",
		},
		{
			name:    "without a serverhost",
			wantLog: []string{"Begin", "ClaimNetworkEncryptionKey", "InsertAuditEvent", "Commit"},
			wantID:  auditTestNetworkID,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := encryptionKeyHandlerDB(t)

			response, wide := registerKeyCall(t, test.serverhostID).serve(t, d.request())

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), `"accepted":true`)
			require.Equal(t, test.wantLog, d.log)
			event := requireAuditEvent(t, d, "serverhosts.register_encryption_key", "serverhosts", test.wantID, test.wantName)
			require.JSONEq(t, `{"public_key_pem": {"changed": true}}`, string(event.Changes))
			requireNoSecretsRecorded(t, d, wide, pemSecrets(pemKey)...)
		})
	}
}

func TestRegisterEncryptionKeyRecordsNothingWhenNothingIsStored(t *testing.T) {
	pemKey, _, fingerprint := secretAuditKey(t)
	for _, test := range []struct {
		name         string
		call         auditHandlerCall
		existing     string
		wantStatus   int
		wantAccepted string
	}{
		{name: "another key is registered", call: registerKeyCall(t, auditSecretsTestServerhostID), existing: "other-fingerprint",
			wantStatus: http.StatusOK, wantAccepted: `"accepted":false`},
		{name: "the same key is registered", call: registerKeyCall(t, auditSecretsTestServerhostID), existing: fingerprint,
			wantStatus: http.StatusOK, wantAccepted: `"accepted":true`},
		{name: "invalid public key", call: auditHandlerCall{
			handler: (*HTTPNetworkScopedRequest).handleRegisterEncryptionKey, method: http.MethodPost,
			path: "/v0/secrets/encryption-key", body: `{"public_key_pem": "not a key"}`,
		}, wantStatus: http.StatusBadRequest},
		{name: "invalid serverhost ID", call: registerKeyCall(t, "not-a-uuid"), wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := encryptionKeyHandlerDB(t)
			if test.existing != "" {
				d.rows["ClaimNetworkEncryptionKey"] = reflectRow{err: pgx.ErrNoRows}
				d.rows["GetNetworkEncryptionKey"] = reflectRow{value: db.NetworkEncryptionKey{KeyFingerprint: test.existing}}
			}

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), test.wantAccepted)
			require.Empty(t, d.audits, "only a stored key is audited")
			require.NotContains(t, d.log, "Commit")
			requireNoSecretsRecorded(t, d, wide, pemSecrets(pemKey)...)
		})
	}
}

// rowSequence returns its rows in order, repeating the last one.
type rowSequence struct {
	rows []pgx.Row
}

func (r *rowSequence) Scan(dest ...any) error {
	row := r.rows[0]
	if len(r.rows) > 1 {
		r.rows = r.rows[1:]
	}
	return row.Scan(dest...)
}

// TestRegisterEncryptionKeyClaimsAgainWhenTheWinningKeyIsDeleted covers a
// registration that loses its claim to a key deleted before it is read.
func TestRegisterEncryptionKeyClaimsAgainWhenTheWinningKeyIsDeleted(t *testing.T) {
	d := encryptionKeyHandlerDB(t)
	d.rows["ClaimNetworkEncryptionKey"] = &rowSequence{rows: []pgx.Row{reflectRow{err: pgx.ErrNoRows}, d.rows["ClaimNetworkEncryptionKey"]}}
	d.rows["GetNetworkEncryptionKey"] = reflectRow{err: pgx.ErrNoRows}

	response, _ := registerKeyCall(t, "").serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"accepted":true`)
	require.Equal(t, []string{
		"Begin", "ClaimNetworkEncryptionKey", "Rollback", "GetNetworkEncryptionKey",
		"Begin", "ClaimNetworkEncryptionKey", "InsertAuditEvent", "Commit",
	}, d.log)
	require.Len(t, d.audits, 1)
}

func TestRegisterEncryptionKeyGivesUpOnAKeyDeletedAfterEveryClaim(t *testing.T) {
	d := encryptionKeyHandlerDB(t)
	d.rows["ClaimNetworkEncryptionKey"] = reflectRow{err: pgx.ErrNoRows}
	d.rows["GetNetworkEncryptionKey"] = reflectRow{err: pgx.ErrNoRows}

	response, _ := registerKeyCall(t, "").serve(t, d.request())

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	claims := 0
	for _, query := range d.log {
		if query == "ClaimNetworkEncryptionKey" {
			claims++
		}
	}
	require.Equal(t, encryptionKeyClaimAttempts, claims)
	require.Empty(t, d.audits)
}

const (
	auditTestServerhostQuery = "?serverhost_id=" + auditSecretsTestServerhostID
	// auditTestNewCustomURL is a submitted custom URL that must never be
	// recorded.
	auditTestNewCustomURL = "https://host-user:host-sentinel-new-password-0e4a@files.example.com"
)

var serverhostSecrets = []string{auditTestCustomURL, auditTestNewCustomURL, "host-sentinel", "files.example.com"}

// serverhostHandlerDB returns a database holding the test serverhost, whose
// writes return written.
func serverhostHandlerDB(t *testing.T, written db.Serverhost) *auditHandlerDB {
	t.Helper()
	stored := auditTestServerhost(t)
	return newAuditHandlerDB(t, map[string]pgx.Row{
		"GetServerhostByIDAndNetwork":          reflectRow{value: stored},
		"GetServerhostByIDAndNetworkForUpdate": reflectRow{value: stored},
		"RegisterServerhost":                   reflectRow{value: written},
		"UpdateServerhostByNetwork":            reflectRow{value: written},
		"DeactivateServerhostByNetwork":        reflectRow{value: written},
		"ReactivateServerhostByNetwork":        reflectRow{value: written},
		"GetServerhostUsageCountByNetwork":     reflectRow{value: int64(0)},
	})
}

func serverhostUpdateBody(hostName, customURL string) string {
	return `{"host_name": "` + hostName + `", "maximum_memory": 8192, "serverhost_access_mode": "CUSTOM_DIRECT", "serverhost_custom_url": "` + customURL + `"}`
}

var (
	registerServerhostCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).RegisterServerhost,
		method:  http.MethodPost, path: "/v0/serverhosts/register",
		body: `{"host_name": "host-a", "maximum_memory": 8192}`,
	}
	updateServerhostCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleUpdateServerhost,
		method:  http.MethodPut, path: "/v0/serverhosts" + auditTestServerhostQuery,
		body: serverhostUpdateBody("host-b", auditTestNewCustomURL),
	}
	deactivateServerhostCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).DeactivateServerhost,
		method:  http.MethodPatch, path: "/v0/serverhosts/deactivate" + auditTestServerhostQuery,
		body: `{"deactivated": true}`,
	}
	reactivateServerhostCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).DeactivateServerhost,
		method:  http.MethodPatch, path: "/v0/serverhosts/deactivate" + auditTestServerhostQuery,
		body: `{"deactivated": false}`,
	}
	deleteServerhostCall = auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleDeleteServerhost,
		method:  http.MethodDelete, path: "/v0/serverhosts" + auditTestServerhostQuery,
	}
)

func TestServerhostHandlersRecordAuditEvents(t *testing.T) {
	stored := auditTestServerhost(t)
	registered := stored
	registered.ServerhostAccessMode = "MANAGED_GATEWAY"
	registered.ServerhostCustomUrl = pgtype.Text{}
	updated := stored
	updated.HostName = "host-b"
	updated.ServerhostCustomUrl = pgtype.Text{String: auditTestNewCustomURL, Valid: true}
	deactivated := stored
	deactivated.DeactivatedAt = pgtype.Timestamptz{Time: auditTestTime, Valid: true}
	unchanged := updateServerhostCall
	unchanged.body = serverhostUpdateBody("host-a", auditTestCustomURL)
	locked := []string{"GetServerhostByIDAndNetwork", "Begin", "GetServerhostByIDAndNetworkForUpdate"}
	for _, test := range []struct {
		name        string
		call        auditHandlerCall
		stored      *db.Serverhost
		written     db.Serverhost
		wantStatus  int
		wantLog     []string
		wantAction  string
		wantName    string
		wantChanges string
	}{
		{
			name: "register", call: registerServerhostCall, written: registered, wantStatus: http.StatusCreated,
			wantLog:    []string{"Begin", "RegisterServerhost", "InsertAuditEvent", "Commit"},
			wantAction: "serverhosts.register", wantName: "host-a",
			wantChanges: `{
				"host_name": {"from": null, "to": "host-a"},
				"maximum_memory": {"from": null, "to": 8192},
				"serverhost_access_mode": {"from": null, "to": "MANAGED_GATEWAY"},
				"deactivated": {"from": null, "to": false}
			}`,
		},
		{
			name: "update", call: updateServerhostCall, written: updated, wantStatus: http.StatusOK,
			wantLog:    append(slices.Clone(locked), "UpdateServerhostByNetwork", "InsertAuditEvent", "Commit"),
			wantAction: "serverhosts.update", wantName: "host-b",
			wantChanges: `{"host_name": {"from": "host-a", "to": "host-b"}, "serverhost_custom_url": {"changed": true}}`,
		},
		{
			name: "update that changes nothing", call: unchanged, written: stored, wantStatus: http.StatusOK,
			// Nothing changed, so nothing is recorded.
			wantLog: append(slices.Clone(locked), "UpdateServerhostByNetwork", "Commit"),
		},
		{
			name: "deactivate", call: deactivateServerhostCall, written: deactivated, wantStatus: http.StatusOK,
			wantLog:    append(slices.Clone(locked), "DeactivateServerhostByNetwork", "InsertAuditEvent", "Commit"),
			wantAction: "serverhosts.deactivate", wantName: "host-a",
			wantChanges: `{"deactivated": {"from": false, "to": true}}`,
		},
		{
			name: "reactivate", call: reactivateServerhostCall, stored: &deactivated, written: stored, wantStatus: http.StatusOK,
			wantLog:    append(slices.Clone(locked), "ReactivateServerhostByNetwork", "InsertAuditEvent", "Commit"),
			wantAction: "serverhosts.reactivate", wantName: "host-a",
			wantChanges: `{"deactivated": {"from": true, "to": false}}`,
		},
		{
			name: "deactivate again", call: deactivateServerhostCall, stored: &deactivated, written: deactivated, wantStatus: http.StatusOK,
			wantLog: append(slices.Clone(locked), "DeactivateServerhostByNetwork", "Commit"),
		},
		{
			name: "delete", call: deleteServerhostCall, wantStatus: http.StatusOK,
			wantLog: append(slices.Clone(locked), "GetServerhostUsageCountByNetwork", "GetServerhostPasswordsByNetworkForUpdate",
				"DeleteServerhostByNetwork", "InsertAuditEvent", "Commit"),
			wantAction: "serverhosts.delete", wantName: "host-a",
			wantChanges: `{
				"host_name": {"from": "host-a", "to": null},
				"maximum_memory": {"from": 8192, "to": null},
				"serverhost_access_mode": {"from": "CUSTOM_DIRECT", "to": null},
				"serverhost_custom_url": {"changed": true},
				"deactivated": {"from": false, "to": null}
			}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := serverhostHandlerDB(t, test.written)
			if test.stored != nil {
				d.rows["GetServerhostByIDAndNetwork"] = reflectRow{value: *test.stored}
				d.rows["GetServerhostByIDAndNetworkForUpdate"] = reflectRow{value: *test.stored}
			}

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			if test.wantAction == "" {
				require.Empty(t, d.audits)
			} else {
				event := requireAuditEvent(t, d, test.wantAction, "serverhosts", auditSecretsTestServerhostID, test.wantName)
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			requireNoSecretsRecorded(t, d, wide, serverhostSecrets...)
		})
	}
}

func TestServerhostHandlersRecordNothingOnRejection(t *testing.T) {
	invalidRegistration := registerServerhostCall
	invalidRegistration.body = `{"host_name": "host-a", "maximum_memory": 0}`
	invalidURL := updateServerhostCall
	invalidURL.body = serverhostUpdateBody("host-b", "ftp://host-user:host-sentinel-bad-scheme@files.example.com")
	missingServerhost := deactivateServerhostCall
	missingServerhost.path = "/v0/serverhosts/deactivate?serverhost_id=00000000-0000-0000-0000-0000000000ff"
	for _, test := range []struct {
		name       string
		call       auditHandlerCall
		rows       map[string]pgx.Row
		wantStatus int
	}{
		{name: "register without memory", call: invalidRegistration, wantStatus: http.StatusBadRequest},
		{name: "update with an invalid custom URL", call: invalidURL, wantStatus: http.StatusBadRequest},
		{
			name: "deactivate an unknown serverhost", call: missingServerhost, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"GetServerhostByIDAndNetwork": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "update a serverhost deleted meanwhile", call: updateServerhostCall, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"GetServerhostByIDAndNetworkForUpdate": reflectRow{err: pgx.ErrNoRows}},
		},
		{
			name: "delete a serverhost in use", call: deleteServerhostCall, wantStatus: http.StatusConflict,
			rows: map[string]pgx.Row{"GetServerhostUsageCountByNetwork": reflectRow{value: int64(1)}},
		},
		{
			name: "delete a serverhost deleted meanwhile", call: deleteServerhostCall, wantStatus: http.StatusNotFound,
			rows: map[string]pgx.Row{"GetServerhostByIDAndNetworkForUpdate": reflectRow{err: pgx.ErrNoRows}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := serverhostHandlerDB(t, auditTestServerhost(t))
			for name, row := range test.rows {
				d.rows[name] = row
			}

			response, wide := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
			requireNoSecretsRecorded(t, d, wide, serverhostSecrets...)
			requireNoneOf(t, response.Body.String(), serverhostSecrets...)
		})
	}
}

func TestServerhostDeleteRecordsAndDeletesItsPasswordsBeforeCommit(t *testing.T) {
	d := serverhostHandlerDB(t, auditTestServerhost(t))
	d.rows["GetMcNetworkById"] = reflectRow{value: db.McNetwork{ID: mustScanUUID(t, auditTestNetworkID), Name: "network-a"}}
	passwordName := "serverhost-" + auditSecretsTestServerhostID
	d.serverhostPasswords = []db.McNetworkPassword{
		{ID: mustScanUUID(t, "00000000-0000-0000-0000-0000000000b1"), Name: pgtype.Text{String: passwordName, Valid: true}},
		{ID: mustScanUUID(t, "00000000-0000-0000-0000-0000000000b2"), Name: pgtype.Text{String: passwordName + "-mh8x2k1c", Valid: true}},
	}
	passwordDeleteQueries := []string{"GetMcNetworkById", "InsertAuditEvent", "DeleteNetworkPasswordByNetwork"}

	response, _ := deleteServerhostCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	wantLog := []string{"GetServerhostByIDAndNetwork", "Begin", "GetServerhostByIDAndNetworkForUpdate",
		"GetServerhostUsageCountByNetwork", "GetServerhostPasswordsByNetworkForUpdate",
		"DeleteServerhostByNetwork", "InsertAuditEvent"}
	wantLog = append(wantLog, passwordDeleteQueries...)
	wantLog = append(wantLog, passwordDeleteQueries...)
	wantLog = append(wantLog, "Commit")
	require.Equal(t, wantLog, d.log)
	var actions []string
	for _, event := range d.audits {
		actions = append(actions, event.Action)
	}
	require.Equal(t, []string{"serverhosts.delete", "networks.delete_api_key", "networks.delete_api_key"}, actions)
}

func TestServerhostDeleteKeepsUsageFailureReport(t *testing.T) {
	d := serverhostHandlerDB(t, auditTestServerhost(t))
	d.rows["GetServerhostUsageCountByNetwork"] = reflectRow{err: errors.New("usage query failed")}

	response, wide := deleteServerhostCall.serve(t, d.request())

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), "Failed to check serverhost usage")
	require.Equal(t, "get_serverhost_usage_failed", wide.ErrorType)
	require.Equal(t, "usage query failed", wide.ErrorMessage)
	require.Empty(t, d.audits)
}
