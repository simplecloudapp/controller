package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap/zapcore"
)

const (
	passwordHandlerNetworkID        = "323e4567-e89b-12d3-a456-426614174002"
	passwordHandlerOtherNetworkID   = "423e4567-e89b-12d3-a456-426614174003"
	passwordHandlerPasswordID       = "523e4567-e89b-12d3-a456-426614174004"
	passwordHandlerOtherPasswordID  = "623e4567-e89b-12d3-a456-426614174005"
	passwordHandlerCredential       = "existing-password-handler-credential"
	passwordHandlerGeneratedSecret  = "generated-password-handler-secret"
	passwordHandlerRequestContextID = "request-context"
)

type passwordHandlerReader struct {
	listedPasswords     []db.McNetworkPassword
	listErr             error
	lookedUpPassword    db.McNetworkPassword
	lookupErr           error
	listCalls           int
	lookupCalls         int
	listContextMarker   any
	lookupContextMarker any
	listNetworkID       pgtype.UUID
	lookupPasswordID    pgtype.UUID
}

func (r *passwordHandlerReader) GetAllNetworkPasswords(
	ctx context.Context,
	networkID pgtype.UUID,
) ([]db.McNetworkPassword, error) {
	r.listCalls++
	r.listContextMarker = ctx.Value(networkHandlerContextKey{})
	r.listNetworkID = networkID
	return r.listedPasswords, r.listErr
}

//nolint:revive // Match the generated SQLC interface method spelling.
func (r *passwordHandlerReader) GetNetworkPasswordById(
	ctx context.Context,
	passwordID pgtype.UUID,
) (db.McNetworkPassword, error) {
	r.lookupCalls++
	r.lookupContextMarker = ctx.Value(networkHandlerContextKey{})
	r.lookupPasswordID = passwordID
	return r.lookedUpPassword, r.lookupErr
}

// passwordHandlerWriter fakes the API key writes and the transaction they run
// in, which the fake is itself. The test network is "lobby-network".
type passwordHandlerWriter struct {
	pgx.Tx

	createdPassword     db.McNetworkPassword
	createErr           error
	deleteErr           error
	createCalls         int
	deleteCalls         int
	createContextMarker any
	deleteContextMarker any
	createParams        db.AddNetworkPasswordParams
	deletedPasswordID   pgtype.UUID
	deletedNetworkID    pgtype.UUID
	commits             int
	rollbacks           int

	// lockedPassword is the key the delete locks.
	lockedPassword db.McNetworkPassword
	lockErr        error
	auditErr       error
	// log names every statement in order, and Begin, Commit, and Rollback.
	log    []string
	audits []db.InsertAuditEventParams
}

func (w *passwordHandlerWriter) Begin(context.Context) (pgx.Tx, error) {
	w.log = append(w.log, "Begin")
	return w, nil
}

func (w *passwordHandlerWriter) Commit(context.Context) error {
	w.log = append(w.log, "Commit")
	w.commits++
	return nil
}

func (w *passwordHandlerWriter) Rollback(context.Context) error {
	w.log = append(w.log, "Rollback")
	w.rollbacks++
	return nil
}

func (w *passwordHandlerWriter) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	name := passwordHandlerQueryName(query)
	w.log = append(w.log, name)
	switch name {
	case "GetNetworkPasswordName":
		if args[0] != networkHandlerUUID(networkHandlerAuthKeyID) {
			return reflectRow{err: pgx.ErrNoRows}
		}
		return textRow{value: pgtype.Text{String: networkHandlerAuthKeyName, Valid: true}}
	case "GetMcNetworkById":
		return reflectRow{value: db.McNetwork{ID: args[0].(pgtype.UUID), Name: "lobby-network"}}
	case "GetNetworkPasswordByIdAndNetworkForUpdate":
		return reflectRow{value: w.lockedPassword, err: w.lockErr}
	case "AddNetworkPassword":
		w.createCalls++
		w.createContextMarker = ctx.Value(networkHandlerContextKey{})
		w.createParams = db.AddNetworkPasswordParams{
			McNetworkID:    args[0].(pgtype.UUID),
			PasswordSha256: args[1].([]byte),
			Name:           args[2].(pgtype.Text),
		}
		return reflectRow{value: w.createdPassword, err: w.createErr}
	default:
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}

func (w *passwordHandlerWriter) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	name := passwordHandlerQueryName(query)
	w.log = append(w.log, name)
	switch name {
	case "InsertAuditEvent":
		var params db.InsertAuditEventParams
		fields := reflect.ValueOf(&params).Elem()
		for i, arg := range args {
			if arg != nil {
				fields.Field(i).Set(reflect.ValueOf(arg).Convert(fields.Field(i).Type()))
			}
		}
		w.audits = append(w.audits, params)
		return pgconn.NewCommandTag("INSERT 0 1"), w.auditErr
	case "DeleteNetworkPasswordByNetwork":
		w.deleteCalls++
		w.deleteContextMarker = ctx.Value(networkHandlerContextKey{})
		w.deletedPasswordID = args[0].(pgtype.UUID)
		w.deletedNetworkID = args[1].(pgtype.UUID)
		return pgconn.NewCommandTag("DELETE 1"), w.deleteErr
	default:
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", name)
	}
}

// textRow scans a single text column.
type textRow struct {
	value pgtype.Text
}

func (r textRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan text into %d columns", len(dest))
	}
	*dest[0].(*pgtype.Text) = r.value
	return nil
}

// passwordHandlerQueryName returns query's sqlc name.
func passwordHandlerQueryName(query string) string {
	if match := sqlcQueryName.FindStringSubmatch(query); match != nil {
		return match[1]
	}
	return query
}

type passwordHandlerTokenVerifier struct {
	claims *auth.Claims
	calls  int
}

func (v *passwordHandlerTokenVerifier) VerifyToken(
	_ context.Context,
	_ string,
) (*auth.Claims, error) {
	v.calls++
	return v.claims, nil
}

type passwordHandlerRoute struct {
	name      string
	method    string
	path      string
	operation string
	action    auth.Action
	invoke    func(*HTTPServer, http.ResponseWriter, *http.Request)
}

func passwordHandlerRoutes() []passwordHandlerRoute {
	return []passwordHandlerRoute{
		{
			name:      "list",
			method:    http.MethodGet,
			path:      "/v0/networks/passwords",
			operation: "list_network_passwords",
			action:    auth.ActionRead,
			invoke:    (*HTTPServer).listNetworkPasswords,
		},
		{
			name:      "create",
			method:    http.MethodPost,
			path:      "/v0/networks/passwords",
			operation: "create_network_password",
			action:    auth.ActionWrite,
			invoke:    (*HTTPServer).createNetworkPassword,
		},
		{
			name:      "delete",
			method:    http.MethodDelete,
			path:      "/v0/networks/passwords?password_id=" + passwordHandlerPasswordID,
			operation: "delete_network_password",
			action:    auth.ActionDelete,
			invoke:    (*HTTPServer).deleteNetworkPassword,
		},
	}
}

func TestNetworkPasswordHandlersRejectRequestsBeforePasswordAccess(t *testing.T) {
	for _, route := range passwordHandlerRoutes() {
		t.Run(route.name, func(t *testing.T) {
			tests := []struct {
				name             string
				networkID        string
				credential       string
				useJWT           bool
				grantPermission  bool
				wantStatus       int
				wantError        string
				wantPasswordAuth int
				wantJWTAuth      int
			}{
				{
					name:       "missing network ID",
					wantStatus: http.StatusBadRequest,
					wantError:  "X-Network-ID header is required",
				},
				{
					name:       "missing credential",
					networkID:  passwordHandlerNetworkID,
					wantStatus: http.StatusUnauthorized,
					wantError:  networkCredentialRequiredPublicMessage,
				},
				{
					name:             "invalid credential",
					networkID:        passwordHandlerNetworkID,
					credential:       "incorrect-password",
					wantStatus:       http.StatusUnauthorized,
					wantError:        auth.ErrInvalidNetworkCredentials.Error(),
					wantPasswordAuth: 1,
				},
				{
					name:        "missing permission",
					networkID:   passwordHandlerNetworkID,
					credential:  "signed-token",
					useJWT:      true,
					wantStatus:  http.StatusForbidden,
					wantError:   "Missing permission: networks:" + string(route.action),
					wantJWTAuth: 1,
				},
				{
					name:            "invalid network UUID",
					networkID:       "not-a-network-uuid",
					credential:      "signed-token",
					useJWT:          true,
					grantPermission: true,
					wantStatus:      http.StatusBadRequest,
					wantError:       "Invalid network ID format",
					wantJWTAuth:     1,
				},
			}

			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					reader := &passwordHandlerReader{}
					writer := &passwordHandlerWriter{}
					generator := &networkHandlerIDGenerator{password: passwordHandlerGeneratedSecret}
					server, passwordAuth := newPasswordHandlerTestServer(t, reader, writer, generator)
					tokenVerifier := &passwordHandlerTokenVerifier{}
					if tt.useJWT {
						permissions := []auth.Permission(nil)
						if tt.grantPermission {
							permissions = []auth.Permission{{
								Resource: string(auth.ResourceNetworks),
								Action:   string(route.action),
							}}
						}
						tokenVerifier.claims = claimsWithPermissions(tt.networkID, permissions)
						server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(nil, nil, tokenVerifier)
					}

					event := wideevent.NewHTTPEvent(route.method, route.path)
					ctx := context.WithValue(t.Context(), networkHandlerContextKey{}, passwordHandlerRequestContextID)
					request := httptest.NewRequestWithContext(
						wideevent.WithEvent(ctx, event),
						route.method,
						route.path,
						strings.NewReader(`{"name":"automation"}`),
					)
					if tt.networkID != "" {
						request.Header.Set("X-Network-ID", tt.networkID)
					}
					if tt.credential != "" {
						if tt.useJWT {
							request.Header.Set("Authorization", "Bearer "+tt.credential)
						} else {
							request.Header.Set(networkCredentialHeaderName, tt.credential)
						}
					}
					recorder := httptest.NewRecorder()

					route.invoke(server, NewResponseCapture(recorder, event), request)

					assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{"error": tt.wantError})
					if event.Operation != route.operation {
						t.Fatalf("wide-event operation = %q, want %q", event.Operation, route.operation)
					}
					if event.ErrorType != "client_error" {
						t.Fatalf("wide-event error type = %q, want client_error", event.ErrorType)
					}
					if passwordAuth.calls != tt.wantPasswordAuth {
						t.Fatalf("password authentication calls = %d, want %d", passwordAuth.calls, tt.wantPasswordAuth)
					}
					if tokenVerifier.calls != tt.wantJWTAuth {
						t.Fatalf("token verification calls = %d, want %d", tokenVerifier.calls, tt.wantJWTAuth)
					}
					assertNoPasswordHandlerAccess(t, reader, writer, generator)
				})
			}
		})
	}
}

func TestListNetworkPasswordsMapsRowsAndRequestContext(t *testing.T) {
	createdAt := time.Date(2026, time.July, 30, 15, 4, 5, 600, time.FixedZone("CEST", 2*60*60))
	reader := &passwordHandlerReader{
		listedPasswords: []db.McNetworkPassword{
			{
				ID:        networkHandlerUUID(passwordHandlerPasswordID),
				Name:      pgtype.Text{String: "deployments", Valid: true},
				CreatedAt: pgtype.Timestamptz{Time: createdAt, Valid: true},
			},
			{
				ID:        networkHandlerUUID(passwordHandlerOtherPasswordID),
				Name:      pgtype.Text{},
				CreatedAt: pgtype.Timestamptz{Time: createdAt.Add(time.Hour), Valid: true},
			},
		},
	}
	writer := &passwordHandlerWriter{}
	server, passwordAuth := newPasswordHandlerTestServer(
		t,
		reader,
		writer,
		&networkHandlerIDGenerator{},
	)
	event := wideevent.NewHTTPEvent(http.MethodGet, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodGet,
		"/v0/networks/passwords",
		"",
	)
	recorder := httptest.NewRecorder()

	server.listNetworkPasswords(NewResponseCapture(recorder, event), request)

	firstSummary := map[string]any{
		"password_id": passwordHandlerPasswordID,
		"secret_id":   passwordHandlerPasswordID,
		"name":        "deployments",
		"created_at":  "2026-07-30T13:04:05.0000006Z",
	}
	secondSummary := map[string]any{
		"password_id": passwordHandlerOtherPasswordID,
		"secret_id":   passwordHandlerOtherPasswordID,
		"name":        "",
		"created_at":  "2026-07-30T14:04:05.0000006Z",
	}
	assertNetworkHandlerJSON(t, recorder, http.StatusOK, map[string]any{
		"passwords": []any{firstSummary, secondSummary},
		"secrets":   []any{firstSummary, secondSummary},
		"count":     float64(2),
	})
	if reader.listCalls != 1 {
		t.Fatalf("GetAllNetworkPasswords() calls = %d, want 1", reader.listCalls)
	}
	if reader.listNetworkID != networkHandlerUUID(passwordHandlerNetworkID) {
		t.Fatalf("GetAllNetworkPasswords() network ID = %v, want %v", reader.listNetworkID, networkHandlerUUID(passwordHandlerNetworkID))
	}
	assertNetworkHandlerContextMarker(t, passwordAuth.contextMarker)
	assertNetworkHandlerContextMarker(t, reader.listContextMarker)
	if writer.createCalls != 0 || writer.deleteCalls != 0 {
		t.Fatalf("password writer calls = create %d, delete %d; want zero", writer.createCalls, writer.deleteCalls)
	}
	assertPasswordHandlerAuthEvent(t, event, "list_network_passwords")
	if event.ResultCount == nil || *event.ResultCount != 2 {
		t.Fatalf("wide-event result count = %v, want 2", event.ResultCount)
	}
}

func TestListNetworkPasswordsReportsQueryFailure(t *testing.T) {
	queryErr := errors.New("password list query failed")
	reader := &passwordHandlerReader{listErr: queryErr}
	writer := &passwordHandlerWriter{}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodGet, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodGet,
		"/v0/networks/passwords",
		"",
	)
	recorder := httptest.NewRecorder()

	server.listNetworkPasswords(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to retrieve passwords",
	})
	assertPasswordHandlerEventError(t, event, "list_network_passwords_failed", queryErr)
	if event.ResultCount != nil {
		t.Fatalf("wide-event result count = %v, want nil", event.ResultCount)
	}
	if writer.createCalls != 0 || writer.deleteCalls != 0 {
		t.Fatalf("password writer calls = create %d, delete %d; want zero", writer.createCalls, writer.deleteCalls)
	}
}

func TestCreateNetworkPasswordStoresGeneratedPasswordHash(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		storedName    pgtype.Text
		wantWriteName pgtype.Text
		wantName      string
	}{
		{
			name:          "named password",
			body:          `{"name":"deployments"}`,
			storedName:    pgtype.Text{String: "deployments", Valid: true},
			wantWriteName: pgtype.Text{String: "deployments", Valid: true},
			wantName:      "deployments",
		},
		{
			name:          "unnamed password",
			body:          `{}`,
			storedName:    pgtype.Text{},
			wantWriteName: pgtype.Text{},
			wantName:      "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &passwordHandlerReader{}
			writer := &passwordHandlerWriter{
				createdPassword: db.McNetworkPassword{
					ID:   networkHandlerUUID(passwordHandlerPasswordID),
					Name: tt.storedName,
				},
			}
			generator := &networkHandlerIDGenerator{password: passwordHandlerGeneratedSecret}
			server, passwordAuth := newPasswordHandlerTestServer(t, reader, writer, generator)
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/passwords")
			request := newAuthenticatedPasswordHandlerRequest(
				t,
				event,
				http.MethodPost,
				"/v0/networks/passwords",
				tt.body,
			)
			recorder := httptest.NewRecorder()

			server.createNetworkPassword(NewResponseCapture(recorder, event), request)

			assertNetworkHandlerJSON(t, recorder, http.StatusCreated, map[string]any{
				"password_id": passwordHandlerPasswordID,
				"secret_id":   passwordHandlerPasswordID,
				"name":        tt.wantName,
				"password":    passwordHandlerGeneratedSecret,
				"secret":      passwordHandlerGeneratedSecret,
			})
			if generator.passwordCalls != 1 || generator.passwordLength != 32 {
				t.Fatalf(
					"PasswordWithoutSymbols() calls/length = %d/%d, want 1/32",
					generator.passwordCalls,
					generator.passwordLength,
				)
			}
			if generator.readableCalls != 0 {
				t.Fatalf("ReadableName() calls = %d, want 0", generator.readableCalls)
			}
			if writer.createCalls != 1 {
				t.Fatalf("AddNetworkPassword() calls = %d, want 1", writer.createCalls)
			}
			if writer.commits != 1 || writer.rollbacks != 0 {
				t.Fatalf("transaction commits/rollbacks = %d/%d, want 1/0", writer.commits, writer.rollbacks)
			}
			if writer.createParams.McNetworkID != networkHandlerUUID(passwordHandlerNetworkID) {
				t.Fatalf("AddNetworkPassword() network ID = %v, want %v", writer.createParams.McNetworkID, networkHandlerUUID(passwordHandlerNetworkID))
			}
			if writer.createParams.Name != tt.wantWriteName {
				t.Fatalf("AddNetworkPassword() name = %#v, want %#v", writer.createParams.Name, tt.wantWriteName)
			}
			wantSHA256 := sha256.Sum256([]byte(passwordHandlerGeneratedSecret))
			if !bytes.Equal(writer.createParams.PasswordSha256, wantSHA256[:]) {
				t.Fatalf("stored password SHA-256 = %x, want %x", writer.createParams.PasswordSha256, wantSHA256)
			}
			assertNetworkHandlerContextMarker(t, passwordAuth.contextMarker)
			assertNetworkHandlerContextMarker(t, writer.createContextMarker)
			if reader.listCalls != 0 || reader.lookupCalls != 0 || writer.deleteCalls != 0 {
				t.Fatalf(
					"unrelated dependency calls = list %d, lookup %d, delete %d; want zero",
					reader.listCalls,
					reader.lookupCalls,
					writer.deleteCalls,
				)
			}
			assertPasswordHandlerAuthEvent(t, event, "create_network_password")
		})
	}
}

func TestCreateNetworkPasswordRejectsInvalidJSONWithoutGeneratingOrWriting(t *testing.T) {
	reader := &passwordHandlerReader{}
	writer := &passwordHandlerWriter{}
	generator := &networkHandlerIDGenerator{password: passwordHandlerGeneratedSecret}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, generator)
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodPost,
		"/v0/networks/passwords",
		`{"name":`,
	)
	recorder := httptest.NewRecorder()

	server.createNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
	if event.ErrorType != "client_error" {
		t.Fatalf("wide-event error type = %q, want client_error", event.ErrorType)
	}
	assertNoPasswordHandlerAccess(t, reader, writer, generator)
}

func TestCreateNetworkPasswordReportsGenerationFailureWithoutWriting(t *testing.T) {
	generationErr := errors.New("entropy source unavailable")
	reader := &passwordHandlerReader{}
	writer := &passwordHandlerWriter{}
	generator := &networkHandlerIDGenerator{passwordErr: generationErr}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, generator)
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodPost,
		"/v0/networks/passwords",
		`{}`,
	)
	recorder := httptest.NewRecorder()

	server.createNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to generate password",
	})
	assertPasswordHandlerEventError(t, event, "network_password_generation_failed", generationErr)
	if generator.passwordCalls != 1 || generator.passwordLength != 32 {
		t.Fatalf(
			"PasswordWithoutSymbols() calls/length = %d/%d, want 1/32",
			generator.passwordCalls,
			generator.passwordLength,
		)
	}
	if writer.createCalls != 0 || writer.deleteCalls != 0 {
		t.Fatalf("password writer calls = create %d, delete %d; want zero", writer.createCalls, writer.deleteCalls)
	}
}

func TestCreateNetworkPasswordReportsWriteFailureWithoutReturningPlaintext(t *testing.T) {
	writeErr := errors.New("password insert failed")
	reader := &passwordHandlerReader{}
	writer := &passwordHandlerWriter{createErr: writeErr}
	generator := &networkHandlerIDGenerator{password: passwordHandlerGeneratedSecret}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, generator)
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodPost,
		"/v0/networks/passwords",
		`{"name":"deployments"}`,
	)
	recorder := httptest.NewRecorder()

	server.createNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to create password",
	})
	assertPasswordHandlerEventError(t, event, "network_password_store_failed", writeErr)
	if writer.createCalls != 1 {
		t.Fatalf("AddNetworkPassword() calls = %d, want 1", writer.createCalls)
	}
	if writer.commits != 0 || writer.rollbacks != 1 {
		t.Fatalf("transaction commits/rollbacks = %d/%d, want 0/1", writer.commits, writer.rollbacks)
	}
	if string(writer.createParams.PasswordSha256) == passwordHandlerGeneratedSecret {
		t.Fatal("AddNetworkPassword() received the generated plaintext")
	}
	if strings.Contains(recorder.Body.String(), passwordHandlerGeneratedSecret) {
		t.Fatal("failure response exposed generated plaintext")
	}
}

func TestDeleteNetworkPasswordValidatesPasswordIDBeforeLookup(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		wantError string
	}{
		{
			name:      "missing password ID",
			path:      "/v0/networks/passwords",
			wantError: "Password ID is required",
		},
		{
			name:      "invalid password ID",
			path:      "/v0/networks/passwords?password_id=not-a-uuid",
			wantError: "Invalid Password ID format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &passwordHandlerReader{}
			writer := &passwordHandlerWriter{}
			generator := &networkHandlerIDGenerator{}
			server, _ := newPasswordHandlerTestServer(t, reader, writer, generator)
			event := wideevent.NewHTTPEvent(http.MethodDelete, tt.path)
			request := newAuthenticatedPasswordHandlerRequest(
				t,
				event,
				http.MethodDelete,
				tt.path,
				"",
			)
			recorder := httptest.NewRecorder()

			server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

			assertNetworkHandlerJSON(t, recorder, http.StatusBadRequest, map[string]any{"error": tt.wantError})
			if event.ErrorType != "client_error" {
				t.Fatalf("wide-event error type = %q, want client_error", event.ErrorType)
			}
			if reader.lookupCalls != 0 || writer.deleteCalls != 0 {
				t.Fatalf(
					"password lookup/delete calls = %d/%d, want zero",
					reader.lookupCalls,
					writer.deleteCalls,
				)
			}
		})
	}
}

func TestDeleteNetworkPasswordReturnsNotFoundForMissingPassword(t *testing.T) {
	reader := &passwordHandlerReader{lookupErr: pgx.ErrNoRows}
	writer := &passwordHandlerWriter{}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?password_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusNotFound, map[string]any{"error": "Password not found"})
	if event.ErrorType != "client_error" || event.ErrorMessage != "Password not found" {
		t.Fatalf(
			"wide-event error = %q/%q, want client_error/Password not found",
			event.ErrorType,
			event.ErrorMessage,
		)
	}
	if reader.lookupCalls != 1 {
		t.Fatalf("GetNetworkPasswordById() calls = %d, want 1", reader.lookupCalls)
	}
	if writer.deleteCalls != 0 {
		t.Fatalf("DeleteNetworkPassword() calls = %d, want 0", writer.deleteCalls)
	}
}

func TestDeleteNetworkPasswordDoesNotDeleteAfterOperationalLookupFailure(t *testing.T) {
	lookupErr := errors.New("database connection lost")
	reader := &passwordHandlerReader{lookupErr: lookupErr}
	writer := &passwordHandlerWriter{}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?password_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to retrieve password",
	})
	assertPasswordHandlerEventError(t, event, "network_password_lookup_failed", lookupErr)
	assertPasswordHandlerAuthEvent(t, event, "delete_network_password")
	assertPasswordHandlerEventField(t, event, "password_id", passwordHandlerPasswordID)
	if strings.Contains(recorder.Body.String(), lookupErr.Error()) {
		t.Fatalf("response exposed operational lookup error: %s", recorder.Body.String())
	}
	if reader.lookupCalls != 1 {
		t.Fatalf("GetNetworkPasswordById() calls = %d, want 1", reader.lookupCalls)
	}
	if writer.deleteCalls != 0 {
		t.Fatalf("DeleteNetworkPassword() calls = %d, want 0", writer.deleteCalls)
	}
}

func TestDeleteNetworkPasswordRejectsCrossNetworkPasswordWithoutDeleting(t *testing.T) {
	reader := &passwordHandlerReader{
		lookedUpPassword: db.McNetworkPassword{
			ID:          networkHandlerUUID(passwordHandlerPasswordID),
			McNetworkID: networkHandlerUUID(passwordHandlerOtherNetworkID),
		},
	}
	writer := &passwordHandlerWriter{}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?password_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusForbidden, map[string]any{
		"error": "Password does not belong to this network",
	})
	if writer.deleteCalls != 0 {
		t.Fatalf("DeleteNetworkPassword() calls = %d, want 0", writer.deleteCalls)
	}
}

func TestDeleteNetworkPasswordReportsDeleteFailure(t *testing.T) {
	deleteErr := errors.New("password delete failed")
	reader := &passwordHandlerReader{
		lookedUpPassword: db.McNetworkPassword{
			ID:          networkHandlerUUID(passwordHandlerPasswordID),
			McNetworkID: networkHandlerUUID(passwordHandlerNetworkID),
		},
	}
	writer := &passwordHandlerWriter{deleteErr: deleteErr, lockedPassword: reader.lookedUpPassword}
	server, _ := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?password_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to delete password",
	})
	assertPasswordHandlerEventError(t, event, "network_password_delete_failed", deleteErr)
	if writer.deleteCalls != 1 {
		t.Fatalf("DeleteNetworkPassword() calls = %d, want 1", writer.deleteCalls)
	}
	if writer.commits != 0 || writer.rollbacks != 1 {
		t.Fatalf("transaction commits/rollbacks = %d/%d, want 0/1", writer.commits, writer.rollbacks)
	}
}

func TestDeleteNetworkPasswordSuccessPreservesContextAndAliases(t *testing.T) {
	reader := &passwordHandlerReader{
		lookedUpPassword: db.McNetworkPassword{
			ID:          networkHandlerUUID(passwordHandlerPasswordID),
			McNetworkID: networkHandlerUUID(passwordHandlerNetworkID),
		},
	}
	writer := &passwordHandlerWriter{lockedPassword: reader.lookedUpPassword}
	server, passwordAuth := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?secret_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	assertNetworkHandlerJSON(t, recorder, http.StatusOK, map[string]any{
		"password_id": passwordHandlerPasswordID,
		"secret_id":   passwordHandlerPasswordID,
		"message":     "Password deleted successfully",
	})
	if reader.lookupPasswordID != networkHandlerUUID(passwordHandlerPasswordID) {
		t.Fatalf("GetNetworkPasswordById() ID = %v, want %v", reader.lookupPasswordID, networkHandlerUUID(passwordHandlerPasswordID))
	}
	if writer.deleteCalls != 1 || writer.deletedPasswordID != networkHandlerUUID(passwordHandlerPasswordID) {
		t.Fatalf(
			"DeleteNetworkPassword() calls/ID = %d/%v, want 1/%v",
			writer.deleteCalls,
			writer.deletedPasswordID,
			networkHandlerUUID(passwordHandlerPasswordID),
		)
	}
	if writer.deletedNetworkID != networkHandlerUUID(passwordHandlerNetworkID) {
		t.Fatalf("DeleteNetworkPassword() network ID = %v, want %v", writer.deletedNetworkID, networkHandlerUUID(passwordHandlerNetworkID))
	}
	if writer.commits != 1 || writer.rollbacks != 0 {
		t.Fatalf("transaction commits/rollbacks = %d/%d, want 1/0", writer.commits, writer.rollbacks)
	}
	assertNetworkHandlerContextMarker(t, passwordAuth.contextMarker)
	assertNetworkHandlerContextMarker(t, reader.lookupContextMarker)
	assertNetworkHandlerContextMarker(t, writer.deleteContextMarker)
	assertPasswordHandlerAuthEvent(t, event, "delete_network_password")
}

func TestDeleteNetworkPasswordEndsItsUseAtOnce(t *testing.T) {
	password := db.McNetworkPassword{
		ID:             networkHandlerUUID(passwordHandlerPasswordID),
		McNetworkID:    networkHandlerUUID(passwordHandlerNetworkID),
		PasswordSha256: networkpassword.Hash(passwordHandlerCredential),
	}
	reader := &passwordHandlerReader{lookedUpPassword: password}
	writer := &passwordHandlerWriter{lockedPassword: password}
	server, passwordAuth := newPasswordHandlerTestServer(t, reader, writer, &networkHandlerIDGenerator{})
	authCache := cache.NewAuthCache(cache.NewMemoryStore(time.Minute, 10), time.Minute)
	server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(passwordAuth, authCache, nil)
	event := wideevent.NewHTTPEvent(http.MethodDelete, "/v0/networks/passwords")
	// The caller deletes the password it logs in with, so this request caches it.
	request := newAuthenticatedPasswordHandlerRequest(
		t,
		event,
		http.MethodDelete,
		"/v0/networks/passwords?password_id="+passwordHandlerPasswordID,
		"",
	)
	recorder := httptest.NewRecorder()

	server.deleteNetworkPassword(NewResponseCapture(recorder, event), request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("deleteNetworkPassword() status = %d, want %d", recorder.Code, http.StatusOK)
	}
	passwordAuth.passwords = nil
	_, err := server.networkAuthenticator.AuthenticateNetworkCredential(t.Context(), passwordHandlerNetworkID, passwordHandlerCredential)
	if !errors.Is(err, auth.ErrInvalidNetworkCredentials) {
		t.Fatalf("AuthenticateNetworkCredential() error = %v, want %v", err, auth.ErrInvalidNetworkCredentials)
	}
}

func newPasswordHandlerTestServer(
	t *testing.T,
	reader *passwordHandlerReader,
	writer *passwordHandlerWriter,
	generator IDGenerator,
) (*HTTPServer, *networkHandlerPasswordQuerier) {
	t.Helper()

	passwordAuth := authenticatedNetworkQueries(t, passwordHandlerCredential)
	return &HTTPServer{
		database: HTTPServerDatabaseDependencies{
			PasswordReader: reader,
		},
		txBeginner:           writer,
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(passwordAuth, nil, nil),
		idGenerator:          generator,
	}, passwordAuth
}

func newAuthenticatedPasswordHandlerRequest(
	t *testing.T,
	event *wideevent.WideEvent,
	method string,
	path string,
	body string,
) *http.Request {
	t.Helper()

	ctx := context.WithValue(t.Context(), networkHandlerContextKey{}, passwordHandlerRequestContextID)
	request := httptest.NewRequestWithContext(
		wideevent.WithEvent(ctx, event),
		method,
		path,
		strings.NewReader(body),
	)
	request.Header.Set("X-Network-ID", passwordHandlerNetworkID)
	request.Header.Set(networkCredentialHeaderName, passwordHandlerCredential)
	return request
}

func assertNoPasswordHandlerAccess(
	t *testing.T,
	reader *passwordHandlerReader,
	writer *passwordHandlerWriter,
	generator *networkHandlerIDGenerator,
) {
	t.Helper()

	if reader.listCalls != 0 || reader.lookupCalls != 0 {
		t.Fatalf(
			"password reader calls = list %d, lookup %d; want zero",
			reader.listCalls,
			reader.lookupCalls,
		)
	}
	if writer.createCalls != 0 || writer.deleteCalls != 0 {
		t.Fatalf(
			"password writer calls = create %d, delete %d; want zero",
			writer.createCalls,
			writer.deleteCalls,
		)
	}
	if generator.readableCalls != 0 || generator.passwordCalls != 0 {
		t.Fatalf(
			"generator calls = readable %d, password %d; want zero",
			generator.readableCalls,
			generator.passwordCalls,
		)
	}
}

func assertPasswordHandlerAuthEvent(
	t *testing.T,
	event *wideevent.WideEvent,
	wantOperation string,
) {
	t.Helper()

	if event.Operation != wantOperation {
		t.Fatalf("wide-event operation = %q, want %q", event.Operation, wantOperation)
	}
	if event.NetworkID != passwordHandlerNetworkID {
		t.Fatalf("wide-event network ID = %q, want %q", event.NetworkID, passwordHandlerNetworkID)
	}
	if event.AuthMethod != string(auth.NetworkCredentialMethodPassword) {
		t.Fatalf(
			"wide-event auth method = %q, want %q",
			event.AuthMethod,
			auth.NetworkCredentialMethodPassword,
		)
	}
}

func assertPasswordHandlerEventError(
	t *testing.T,
	event *wideevent.WideEvent,
	wantType string,
	wantErr error,
) {
	t.Helper()

	if event.ErrorType != wantType {
		t.Fatalf("wide-event error type = %q, want %q", event.ErrorType, wantType)
	}
	if event.ErrorMessage != wantErr.Error() {
		t.Fatalf("wide-event error message = %q, want %q", event.ErrorMessage, wantErr)
	}
}

func assertPasswordHandlerEventField(
	t *testing.T,
	event *wideevent.WideEvent,
	fieldName string,
	wantValue any,
) {
	t.Helper()

	encoder := zapcore.NewMapObjectEncoder()
	for _, field := range event.ToFields() {
		field.AddTo(encoder)
	}
	if got := encoder.Fields[fieldName]; got != wantValue {
		t.Fatalf("wide-event %s = %v, want %v", fieldName, got, wantValue)
	}
}
