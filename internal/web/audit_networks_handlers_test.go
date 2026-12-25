package web

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// networkAuditServer returns a server on d for the JWT user "user-1", who has
// the given permissions in the test network.
func networkAuditServer(t *testing.T, d *scriptedHandlerDB, permissions ...auth.Permission) *HTTPServer {
	t.Helper()
	claims := claimsWithPermissions(auditTestNetworkID, permissions)
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	return &HTTPServer{
		txBeginner:           d,
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(nil, nil, &passwordHandlerTokenVerifier{claims: claims}),
		clock:                clock.NewFixed(auditTestTime),
		idGenerator:          &auditIDGenerator{id: auditTestEventID},
	}
}

// allNetworkPermissions grants everything in the test network.
var allNetworkPermissions = auth.Permission{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}

// networkAuditCall is one call to a network or API key handler, which
// authenticates itself rather than going through the network-scoped wrapper.
type networkAuditCall struct {
	handler func(*HTTPServer, http.ResponseWriter, *http.Request)
	method  string
	path    string
	body    string
}

// serve runs the call for the test network as the server's JWT user, with a
// wide event as the HTTP middleware sets it up, and returns both.
func (c networkAuditCall) serve(t *testing.T, s *HTTPServer) (*httptest.ResponseRecorder, *wideevent.WideEvent) {
	t.Helper()
	wide := wideevent.NewHTTPEvent(c.method, c.path)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide), c.method, c.path, strings.NewReader(c.body))
	request.Header.Set("X-Network-ID", auditTestNetworkID)
	request.Header.Set("Authorization", "Bearer signed-token")
	c.handler(s, NewResponseCapture(recorder, wide), request)
	return recorder, wide
}

// requireNetworkAuditEvent checks that d recorded exactly one event, by the
// server's JWT user in the test network, for action on the test network
// named resourceName, and returns it.
func requireNetworkAuditEvent(t *testing.T, d *scriptedHandlerDB, wide *wideevent.WideEvent, action, resourceName string) db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, 1)
	event := d.audits[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, "networks", event.ResourceType)
	require.Equal(t, auditTestNetworkID, event.ResourceID)
	require.Equal(t, pgtype.Text{String: resourceName, Valid: true}, event.ResourceName)
	require.Equal(t, mustScanUUID(t, auditTestNetworkID), event.NetworkID)
	require.Equal(t, "user", event.ActorType)
	require.Equal(t, "user-1", event.ActorID)
	require.Equal(t, pgtype.Text{String: "alice@example.com", Valid: true}, event.ActorName)
	require.Equal(t, wide.RequestID, event.RequestID)
	return event
}

// networkHandlerDB returns a database holding the test network named
// "lobby-network". Renames return the requested name.
func networkHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	stored := auditTestNetwork(t, "lobby-network")
	d.rows["GetMcNetworkByIdForNoKeyUpdate"] = stored
	d.rows["GetMcNetworkByIdForUpdate"] = stored
	d.rows["GetMcNetworkById"] = stored
	d.rows["RenameMCNetwork"] = func(args []any) any {
		renamed := stored
		renamed.Name = args[0].(string)
		if displayName := args[1].(pgtype.Text); displayName.Valid {
			renamed.DisplayName = displayName
		}
		return renamed
	}
	return d
}

var (
	renameNetworkCall = networkAuditCall{
		handler: (*HTTPServer).HandleUpdateNetwork,
		method:  http.MethodPatch, path: "/v0/networks", body: `{"name": "  hub-network  "}`,
	}
	deleteNetworkCall = networkAuditCall{
		handler: (*HTTPServer).HandleDeleteNetwork,
		method:  http.MethodDelete, path: "/v0/networks",
	}
)

func TestNetworkHandlersRecordAuditEvents(t *testing.T) {
	sameName := renameNetworkCall
	sameName.body = `{"name": "lobby-network"}`
	displayName := renameNetworkCall
	displayName.body = `{"name": "lobby-network", "display_name": "  Lobby Network  "}`
	blankDisplayName := renameNetworkCall
	blankDisplayName.body = `{"name": "lobby-network", "display_name": "   "}`
	for _, test := range []struct {
		name         string
		call         networkAuditCall
		wantStatus   int
		wantLog      []string
		wantAction   string
		wantResource string
		wantChanges  string
	}{
		{
			name:       "rename",
			call:       renameNetworkCall,
			wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetMcNetworkByIdForNoKeyUpdate", "RenameMCNetwork", "InsertAuditEvent", "Commit",
			},
			wantAction:   "networks.update",
			wantResource: "hub-network",
			wantChanges:  `{"name": {"from": "lobby-network", "to": "hub-network"}}`,
		},
		{
			name:       "rename to the same name",
			call:       sameName,
			wantStatus: http.StatusOK,
			// A rename to the same name changes nothing, so it records nothing.
			wantLog: []string{"Begin", "GetMcNetworkByIdForNoKeyUpdate", "RenameMCNetwork", "Commit"},
		},
		{
			name:       "display name",
			call:       displayName,
			wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetMcNetworkByIdForNoKeyUpdate", "RenameMCNetwork", "InsertAuditEvent", "Commit",
			},
			wantAction:   "networks.update",
			wantResource: "lobby-network",
			wantChanges:  `{"display_name": {"from": null, "to": "Lobby Network"}}`,
		},
		{
			name:       "blank display name",
			call:       blankDisplayName,
			wantStatus: http.StatusOK,
			// A blank display name keeps the stored one, so nothing changes.
			wantLog: []string{"Begin", "GetMcNetworkByIdForNoKeyUpdate", "RenameMCNetwork", "Commit"},
		},
		{
			name:       "delete",
			call:       deleteNetworkCall,
			wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetMcNetworkById", "InsertAuditEvent",
				"DeleteMCNetworkChildren", "GetMcNetworkByIdForUpdate", "DeleteMCNetworkChildren", "DeleteMCNetwork",
				"Commit",
			},
			wantAction:   "networks.delete",
			wantResource: "lobby-network",
			wantChanges:  `{"name": {"from": "lobby-network", "to": null}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := networkHandlerDB(t)

			response, wide := test.call.serve(t, networkAuditServer(t, d, allNetworkPermissions))

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			if test.wantAction == "" {
				require.Empty(t, d.audits)
				return
			}
			event := requireNetworkAuditEvent(t, d, wide, test.wantAction, test.wantResource)
			require.JSONEq(t, test.wantChanges, string(event.Changes))
		})
	}
}

func TestNetworkHandlersRecordNothingOnRejection(t *testing.T) {
	emptyName := renameNetworkCall
	emptyName.body = `{"name": "   "}`
	readOnly := []auth.Permission{{Resource: string(auth.ResourceNetworks), Action: string(auth.ActionRead)}}
	all := []auth.Permission{allNetworkPermissions}
	for _, test := range []struct {
		name        string
		call        networkAuditCall
		permissions []auth.Permission
		errs        map[string]error
		wantStatus  int
	}{
		{name: "rename without permission", call: renameNetworkCall, permissions: readOnly, wantStatus: http.StatusForbidden},
		{name: "rename to an empty name", call: emptyName, permissions: all, wantStatus: http.StatusBadRequest},
		{name: "delete without permission", call: deleteNetworkCall, permissions: readOnly, wantStatus: http.StatusForbidden},
		{
			name: "delete a missing network", call: deleteNetworkCall, permissions: all, wantStatus: http.StatusNotFound,
			errs: map[string]error{"GetMcNetworkById": pgx.ErrNoRows},
		},

		{
			// A missing network failed the rename with 500 before it was
			// audited; the lock keeps that.
			name: "rename a missing network", call: renameNetworkCall, permissions: all, wantStatus: http.StatusInternalServerError,
			errs: map[string]error{"GetMcNetworkByIdForNoKeyUpdate": pgx.ErrNoRows},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := networkHandlerDB(t)
			for name, err := range test.errs {
				d.errs[name] = err
			}

			response, _ := test.call.serve(t, networkAuditServer(t, d, test.permissions...))

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
		})
	}
}

func TestNetworkDeleteOfAConcurrentlyDeletedNetworkRollsBack(t *testing.T) {
	d := networkHandlerDB(t)
	d.errs["GetMcNetworkByIdForUpdate"] = pgx.ErrNoRows

	response, _ := deleteNetworkCall.serve(t, networkAuditServer(t, d, allNetworkPermissions))

	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	require.Equal(t, "Rollback", d.log[len(d.log)-1], "the event recorded before the delete rolls back")
	require.NotContains(t, d.log, "Commit")
	require.NotContains(t, d.log, "DeleteMCNetwork")
}

func TestNetworkHandlersRefuseAnUnidentifiableCaller(t *testing.T) {
	for _, call := range []networkAuditCall{renameNetworkCall, deleteNetworkCall} {
		t.Run(call.method, func(t *testing.T) {
			d := networkHandlerDB(t)
			server := networkAuditServer(t, d, allNetworkPermissions)
			anonymous := claimsWithPermissions(auditTestNetworkID, []auth.Permission{allNetworkPermissions})
			server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(nil, nil, &passwordHandlerTokenVerifier{claims: anonymous})

			response, _ := call.serve(t, server)

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
		})
	}
}

const (
	apiKeyAuditTestKeyID = "523e4567-e89b-12d3-a456-4266141740b1"
	// The password and the stored key's hashes must never be recorded.
	apiKeyAuditTestPassword   = "api-key-sentinel-password-71c4"
	apiKeyAuditTestBcryptHash = "api-key-sentinel-hash-0e5d"
)

var apiKeyAuditTestSHA256 = networkpassword.Hash("api-key-sentinel-stored-password-3b9a")

// apiKeyAuditTestKey returns the stored key the API key tests create and
// delete, named name.
func apiKeyAuditTestKey(name pgtype.Text) db.McNetworkPassword {
	return db.McNetworkPassword{
		ID:             networkHandlerUUID(apiKeyAuditTestKeyID),
		McNetworkID:    networkHandlerUUID(passwordHandlerNetworkID),
		PasswordHash:   apiKeyAuditTestBcryptHash,
		PasswordSha256: apiKeyAuditTestSHA256,
		Name:           name,
		Active:         true,
	}
}

// serveAPIKeyCall runs call as the API key the password handler tests
// authenticate with, which may do anything in its network.
func serveAPIKeyCall(t *testing.T, call networkAuditCall, reader *passwordHandlerReader, writer *passwordHandlerWriter) (*httptest.ResponseRecorder, *wideevent.WideEvent) {
	t.Helper()
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{password: apiKeyAuditTestPassword})
	server.clock = clock.NewFixed(auditTestTime)
	wide := wideevent.NewHTTPEvent(call.method, call.path)
	recorder := httptest.NewRecorder()
	call.handler(server, NewResponseCapture(recorder, wide), newAuthenticatedPasswordHandlerRequest(t, wide, call.method, call.path, call.body))
	return recorder, wide
}

// apiKeySecrets returns what must never be recorded: the generated password,
// the stored key's hashes and the SHA-256 the handler computed.
func apiKeySecrets(writer *passwordHandlerWriter) []string {
	secrets := append([]string{apiKeyAuditTestPassword}, storedAPIKeySecrets()...)
	return append(secrets, sha256Encodings(writer.createParams.PasswordSha256)...)
}

// storedAPIKeySecrets returns the stored test key's bcrypt hash and SHA-256.
func storedAPIKeySecrets() []string {
	return append([]string{apiKeyAuditTestBcryptHash}, sha256Encodings(apiKeyAuditTestSHA256)...)
}

// sha256Encodings returns digest in hex and in base64, the form encoding/json
// gives a []byte, or nothing for an empty digest.
func sha256Encodings(digest []byte) []string {
	if len(digest) == 0 {
		return nil
	}
	return []string{hex.EncodeToString(digest), base64.StdEncoding.EncodeToString(digest)}
}

// requireNoAPIKeySecretsRecorded checks that no secret of writer reached a
// recorded event or the wide event.
func requireNoAPIKeySecretsRecorded(t *testing.T, writer *passwordHandlerWriter, wide *wideevent.WideEvent) {
	t.Helper()
	for _, event := range writer.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		requireNoneOf(t, string(encoded), apiKeySecrets(writer)...)
	}
	requireNoneOf(t, wideEventText(t, wide), apiKeySecrets(writer)...)
}

var (
	createAPIKeyCall = networkAuditCall{
		handler: (*HTTPServer).createNetworkPassword,
		method:  http.MethodPost, path: "/v0/networks/passwords", body: `{"name": "deployments"}`,
	}
	deleteAPIKeyCall = networkAuditCall{
		handler: (*HTTPServer).deleteNetworkPassword,
		method:  http.MethodDelete, path: "/v0/networks/passwords?password_id=" + apiKeyAuditTestKeyID,
	}
)

// apiKeyHandlerFakes returns a reader and writer that hold the test key
// named name.
func apiKeyHandlerFakes(name pgtype.Text) (*passwordHandlerReader, *passwordHandlerWriter) {
	key := apiKeyAuditTestKey(name)
	return &passwordHandlerReader{lookedUpPassword: key},
		&passwordHandlerWriter{createdPassword: key, lockedPassword: key}
}

func TestAPIKeyHandlersRecordAuditEvents(t *testing.T) {
	named := pgtype.Text{String: "deployments", Valid: true}
	createAlias := createAPIKeyCall
	createAlias.path = "/v0/networks/secrets"
	createUnnamed := createAPIKeyCall
	createUnnamed.body = `{}`
	deleteAlias := deleteAPIKeyCall
	deleteAlias.path = "/v0/networks/secrets?secret_id=" + apiKeyAuditTestKeyID
	createLog := []string{"Begin", "AddNetworkPassword", "GetMcNetworkById", "GetNetworkPasswordName", "InsertAuditEvent", "Commit"}
	deleteLog := []string{
		"Begin", "GetNetworkPasswordByIdAndNetworkForUpdate", "GetMcNetworkById", "GetNetworkPasswordName",
		"InsertAuditEvent", "DeleteNetworkPasswordByNetwork", "Commit",
	}
	for _, test := range []struct {
		name        string
		call        networkAuditCall
		keyName     pgtype.Text
		wantStatus  int
		wantLog     []string
		wantAction  string
		wantChanges string
	}{
		{
			name: "create", call: createAPIKeyCall, keyName: named,
			wantStatus: http.StatusCreated, wantLog: createLog, wantAction: "networks.create_api_key",
			wantChanges: `{"api_key_id": {"from": null, "to": "` + apiKeyAuditTestKeyID + `"},
				"api_key_name": {"from": null, "to": "deployments"}}`,
		},
		{
			name: "create through the deprecated alias", call: createAlias, keyName: named,
			wantStatus: http.StatusCreated, wantLog: createLog, wantAction: "networks.create_api_key",
			wantChanges: `{"api_key_id": {"from": null, "to": "` + apiKeyAuditTestKeyID + `"},
				"api_key_name": {"from": null, "to": "deployments"}}`,
		},
		{
			name: "create an unnamed key", call: createUnnamed,
			wantStatus: http.StatusCreated, wantLog: createLog, wantAction: "networks.create_api_key",
			wantChanges: `{"api_key_id": {"from": null, "to": "` + apiKeyAuditTestKeyID + `"}}`,
		},
		{
			name: "delete", call: deleteAPIKeyCall, keyName: named,
			wantStatus: http.StatusOK, wantLog: deleteLog, wantAction: "networks.delete_api_key",
			wantChanges: `{"api_key_id": {"from": "` + apiKeyAuditTestKeyID + `", "to": null},
				"api_key_name": {"from": "deployments", "to": null}}`,
		},
		{
			name: "delete through the deprecated alias", call: deleteAlias, keyName: named,
			wantStatus: http.StatusOK, wantLog: deleteLog, wantAction: "networks.delete_api_key",
			wantChanges: `{"api_key_id": {"from": "` + apiKeyAuditTestKeyID + `", "to": null},
				"api_key_name": {"from": "deployments", "to": null}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader, writer := apiKeyHandlerFakes(test.keyName)

			response, wide := serveAPIKeyCall(t, test.call, reader, writer)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, writer.log)
			require.Len(t, writer.audits, 1)
			event := writer.audits[0]
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, "networks", event.ResourceType)
			require.Equal(t, passwordHandlerNetworkID, event.ResourceID)
			require.Equal(t, pgtype.Text{String: "lobby-network", Valid: true}, event.ResourceName)
			require.Equal(t, networkHandlerUUID(passwordHandlerNetworkID), event.NetworkID)
			require.Equal(t, "api_key", event.ActorType)
			require.Equal(t, networkHandlerAuthKeyID, event.ActorID)
			require.Equal(t, pgtype.Text{String: networkHandlerAuthKeyName, Valid: true}, event.ActorName)
			require.Equal(t, wide.RequestID, event.RequestID)
			require.JSONEq(t, test.wantChanges, string(event.Changes))
			requireNoAPIKeySecretsRecorded(t, writer, wide)
		})
	}
}

func TestAPIKeyHandlersRecordNothingOnRejection(t *testing.T) {
	invalidJSON := createAPIKeyCall
	invalidJSON.body = `{"name":`
	for _, test := range []struct {
		name       string
		call       networkAuditCall
		prepare    func(*passwordHandlerReader, *passwordHandlerWriter)
		wantStatus int
	}{
		{name: "create with invalid JSON", call: invalidJSON, wantStatus: http.StatusBadRequest},
		{
			name: "create fails to store", call: createAPIKeyCall, wantStatus: http.StatusInternalServerError,
			prepare: func(_ *passwordHandlerReader, w *passwordHandlerWriter) { w.createErr = errors.New("insert failed") },
		},
		{
			name: "delete a missing key", call: deleteAPIKeyCall, wantStatus: http.StatusNotFound,
			prepare: func(r *passwordHandlerReader, _ *passwordHandlerWriter) { r.lookupErr = pgx.ErrNoRows },
		},
		{
			name: "delete another network's key", call: deleteAPIKeyCall, wantStatus: http.StatusForbidden,
			prepare: func(r *passwordHandlerReader, _ *passwordHandlerWriter) {
				r.lookedUpPassword.McNetworkID = networkHandlerUUID(passwordHandlerOtherNetworkID)
			},
		},
		{
			name: "delete a key deleted since the lookup", call: deleteAPIKeyCall, wantStatus: http.StatusNotFound,
			prepare: func(_ *passwordHandlerReader, w *passwordHandlerWriter) { w.lockErr = pgx.ErrNoRows },
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader, writer := apiKeyHandlerFakes(pgtype.Text{String: "deployments", Valid: true})
			if test.prepare != nil {
				test.prepare(reader, writer)
			}

			response, wide := serveAPIKeyCall(t, test.call, reader, writer)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, writer.audits)
			require.NotContains(t, writer.log, "Commit")
			require.NotContains(t, writer.log, "DeleteNetworkPasswordByNetwork")
			requireNoAPIKeySecretsRecorded(t, writer, wide)
			requireNoneOf(t, response.Body.String(), apiKeySecrets(writer)...)
		})
	}
}

const (
	registrationAuditTestKeyID = "623e4567-e89b-12d3-a456-4266141740c1"
	// registrationAuditTestPassword is the generated initial password. It must
	// never be recorded.
	registrationAuditTestPassword = "registration-sentinel-password-8b2e"
)

// registrationAuditTest is a registration of "hub-network" with fakes that
// record what it wrote.
type registrationAuditTest struct {
	server         *HTTPServer
	unitOfWork     *registerNetworkUnitOfWork
	passwordWriter *registerPasswordWriter
	audit          *registerAuditDB
}

func newRegistrationAuditTest(t *testing.T) *registrationAuditTest {
	t.Helper()
	networkWriter := &registerNetworkWriter{
		network: db.McNetwork{ID: networkHandlerUUID(registeredNetworkID), Name: "hub-network"},
	}
	passwordWriter := &registerPasswordWriter{password: db.McNetworkPassword{
		ID:             networkHandlerUUID(registrationAuditTestKeyID),
		McNetworkID:    networkHandlerUUID(registeredNetworkID),
		PasswordSha256: apiKeyAuditTestSHA256,
		Name:           pgtype.Text{String: "default", Valid: true},
	}}
	server, unitOfWork := newRegisterNetworkTestServer(
		&networkHandlerIDGenerator{password: registrationAuditTestPassword},
		networkWriter,
		passwordWriter,
		authenticatedNetworkQueries(t, registerAuthPassword),
	)
	return &registrationAuditTest{
		server:         server,
		unitOfWork:     unitOfWork,
		passwordWriter: passwordWriter,
		audit:          unitOfWork.queries.(registerNetworkQueries).audit,
	}
}

// authenticateAs makes the server authenticate JWTs as claims.
func (r *registrationAuditTest) authenticateAs(claims *auth.Claims) {
	r.server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(nil, nil, &passwordHandlerTokenVerifier{claims: claims})
}

// register registers the network, authenticated by the existing network's
// API key or, with jwt, by a JWT.
func (r *registrationAuditTest) register(t *testing.T, body string, jwt bool) (*httptest.ResponseRecorder, *wideevent.WideEvent) {
	t.Helper()
	wide := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide),
		http.MethodPost, "/v0/networks/register", strings.NewReader(body))
	if jwt {
		request.Header.Set("Authorization", "Bearer signed-token")
	} else {
		addRegisterAuthentication(request, registerAuthPassword)
	}
	recorder := httptest.NewRecorder()
	r.server.RegisterNetwork(NewResponseCapture(recorder, wide), request)
	return recorder, wide
}

// requireNoSecretsRecorded checks that neither the generated password nor a
// hash reached a recorded event or the wide event.
func (r *registrationAuditTest) requireNoSecretsRecorded(t *testing.T, wide *wideevent.WideEvent) {
	t.Helper()
	secrets := append([]string{registrationAuditTestPassword}, sha256Encodings(apiKeyAuditTestSHA256)...)
	secrets = append(secrets, sha256Encodings(r.passwordWriter.arg.PasswordSha256)...)
	for _, event := range r.audit.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		requireNoneOf(t, string(encoded), secrets...)
	}
	requireNoneOf(t, wideEventText(t, wide), secrets...)
}

func TestRegisterNetworkRecordsAuditEvents(t *testing.T) {
	userClaims := claimsWithPermissions(registeredNetworkID, nil)
	userClaims.ID = "user-1"
	userClaims.Email = "alice@example.com"
	for _, test := range []struct {
		name           string
		jwt            bool
		wantActorType  string
		wantActorID    string
		wantActorName  string
		wantKeyLookups []pgtype.UUID
	}{
		{
			name: "by an API key of another network", wantActorType: "api_key",
			wantActorID: networkHandlerAuthKeyID, wantActorName: networkHandlerAuthKeyName,
			wantKeyLookups: []pgtype.UUID{networkHandlerUUID(registerAuthNetworkID)},
		},
		{
			name: "by a user", jwt: true,
			wantActorType: "user", wantActorID: "user-1", wantActorName: "alice@example.com",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			registration := newRegistrationAuditTest(t)
			if test.jwt {
				registration.authenticateAs(userClaims)
			}

			response, wide := registration.register(t, `{"name": "hub-network"}`, test.jwt)

			require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), registrationAuditTestPassword, "the response returns the password once")
			require.Equal(t, test.wantKeyLookups, registration.audit.keyLookups,
				"an API key's name is looked up in the network it belongs to")
			events := registration.audit.audits
			require.Len(t, events, 2)
			for _, event := range events {
				require.Equal(t, networkHandlerUUID(registeredNetworkID), event.NetworkID, "events belong to the new network")
				require.Equal(t, "networks", event.ResourceType)
				require.Equal(t, registeredNetworkID, event.ResourceID)
				require.Equal(t, pgtype.Text{String: "hub-network", Valid: true}, event.ResourceName)
				require.Equal(t, test.wantActorType, event.ActorType)
				require.Equal(t, test.wantActorID, event.ActorID)
				require.Equal(t, pgtype.Text{String: test.wantActorName, Valid: true}, event.ActorName)
				require.Equal(t, wide.RequestID, event.RequestID)
			}
			require.Equal(t, "networks.create", events[0].Action)
			require.JSONEq(t, `{"name": {"from": null, "to": "hub-network"}}`, string(events[0].Changes))
			require.Equal(t, "networks.create_api_key", events[1].Action)
			require.JSONEq(t, `{"api_key_id": {"from": null, "to": "`+registrationAuditTestKeyID+`"},
				"api_key_name": {"from": null, "to": "default"}}`, string(events[1].Changes))
			registration.requireNoSecretsRecorded(t, wide)
		})
	}
}

func TestRegisterNetworkRecordsNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		body       string
		prepare    func(*registrationAuditTest)
		wantStatus int
	}{
		{name: "invalid JSON", body: `{"name":`, wantStatus: http.StatusBadRequest},
		{
			name: "unauthenticated", body: `{}`, wantStatus: http.StatusUnauthorized,
			prepare: func(r *registrationAuditTest) {
				r.server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(authenticatedNetworkQueries(t, "another-password"), nil, nil)
			},
		},
		{
			name: "network store failure", body: `{}`, wantStatus: http.StatusInternalServerError,
			prepare: func(r *registrationAuditTest) {
				r.unitOfWork.queries.(registerNetworkQueries).networkWriter.err = errors.New("insert failed")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			registration := newRegistrationAuditTest(t)
			if test.prepare != nil {
				test.prepare(registration)
			}

			response, wide := registration.register(t, test.body, false)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, registration.audit.audits)
			registration.requireNoSecretsRecorded(t, wide)
			requireNoneOf(t, response.Body.String(), registrationAuditTestPassword)
		})
	}
}

func TestRegisterNetworkRefusesAnUnidentifiableUser(t *testing.T) {
	registration := newRegistrationAuditTest(t)
	registration.authenticateAs(claimsWithPermissions(registeredNetworkID, nil))

	response, wide := registration.register(t, `{}`, true)

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	require.ErrorIs(t, registration.unitOfWork.workErr, errAuditRecordFailed)
	require.ErrorContains(t, registration.unitOfWork.workErr, audit.ErrUnknownActor.Error())
	require.Empty(t, registration.audit.audits)
	registration.requireNoSecretsRecorded(t, wide)
	requireNoneOf(t, response.Body.String(), registrationAuditTestPassword)
}

// fastNetworkDeleteRetries shortens the network delete backoff for a test.
func fastNetworkDeleteRetries(t *testing.T) {
	t.Helper()
	previous := networkDeleteRetryPolicy
	networkDeleteRetryPolicy.baseDelay = time.Millisecond
	t.Cleanup(func() { networkDeleteRetryPolicy = previous })
}

// deadlockingNetworkLock makes the delete's network lock fail as a deadlock
// victim the first times calls, then succeed.
func deadlockingNetworkLock(d *scriptedHandlerDB, times int) {
	stored := d.rows["GetMcNetworkByIdForUpdate"]
	calls := 0
	d.rows["GetMcNetworkByIdForUpdate"] = func([]any) any {
		calls++
		if calls <= times {
			return deadlockError()
		}
		return stored
	}
}

func TestNetworkDeleteRerunsADeadlockedTransaction(t *testing.T) {
	fastNetworkDeleteRetries(t)
	d := networkHandlerDB(t)
	deadlockingNetworkLock(d, 1)

	response, wide := deleteNetworkCall.serve(t, networkAuditServer(t, d, allNetworkPermissions))

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	attempt := []string{"GetMcNetworkById", "InsertAuditEvent", "DeleteMCNetworkChildren", "GetMcNetworkByIdForUpdate"}
	want := append(append(append([]string{"Begin"}, attempt...), "Rollback", "Begin"), attempt...)
	want = append(want, "DeleteMCNetworkChildren", "DeleteMCNetwork", "Commit")
	require.Equal(t, want, d.log, "the rerun reads the network and records its event again")
	require.Len(t, d.audits, 2, "one event per attempt; the first rolled back")
	require.Equal(t, d.audits[0].Changes, d.audits[1].Changes)
	require.Contains(t, wideEventText(t, wide), `"transaction_attempts":2`)
}

func TestNetworkDeleteGivesUpAfterBoundedDeadlocks(t *testing.T) {
	fastNetworkDeleteRetries(t)
	d := networkHandlerDB(t)
	deadlockingNetworkLock(d, networkDeleteRetryPolicy.attempts)

	response, wide := deleteNetworkCall.serve(t, networkAuditServer(t, d, allNetworkPermissions))

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	require.NotContains(t, d.log, "Commit")
	rollbacks := 0
	for _, entry := range d.log {
		if entry == "Rollback" {
			rollbacks++
		}
	}
	require.Equal(t, networkDeleteRetryPolicy.attempts, rollbacks)
	require.Contains(t, wide.ErrorMessage, deadlockDetectedCode)
}
