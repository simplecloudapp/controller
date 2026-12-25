package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	registerAuthNetworkID = "123e4567-e89b-12d3-a456-426614174000"
	registeredNetworkID   = "223e4567-e89b-12d3-a456-426614174001"
	registerAuthPassword  = "existing-network-password"
	generatedPassword     = "generated-network-password"
)

// The API key the handler tests authenticate as.
const (
	networkHandlerAuthKeyID   = "023e4567-e89b-12d3-a456-4266141740aa"
	networkHandlerAuthKeyName = "automation"
)

type networkHandlerContextKey struct{}

type networkHandlerIDGenerator struct {
	name           string
	nameErr        error
	password       string
	passwordErr    error
	readableCalls  int
	passwordCalls  int
	passwordLength int
}

// UUIDv7 returns the ID of the audit events the handlers record.
func (g *networkHandlerIDGenerator) UUIDv7() (string, error) {
	return auditTestEventID, nil
}

func (g *networkHandlerIDGenerator) ReadableName() (string, error) {
	g.readableCalls++
	return g.name, g.nameErr
}

func (g *networkHandlerIDGenerator) PasswordWithoutSymbols(length int) (string, error) {
	g.passwordCalls++
	g.passwordLength = length
	return g.password, g.passwordErr
}

type networkHandlerPasswordQuerier struct {
	passwords     []db.McNetworkPassword
	err           error
	calls         int
	contextMarker any
	networkID     pgtype.UUID
}

func (q *networkHandlerPasswordQuerier) GetActiveNetworkPasswords(
	ctx context.Context,
	networkID pgtype.UUID,
) ([]db.McNetworkPassword, error) {
	q.calls++
	q.contextMarker = ctx.Value(networkHandlerContextKey{})
	q.networkID = networkID
	return q.passwords, q.err
}

type registerNetworkWriter struct {
	network       db.McNetwork
	err           error
	calls         int
	contextMarker any
	arg           db.RegisterMCNetworkParams
}

func (w *registerNetworkWriter) RegisterMCNetwork(
	ctx context.Context,
	arg db.RegisterMCNetworkParams,
) (db.McNetwork, error) {
	w.calls++
	w.contextMarker = ctx.Value(networkHandlerContextKey{})
	w.arg = arg
	return w.network, w.err
}

type registerPasswordWriter struct {
	password      db.McNetworkPassword
	err           error
	calls         int
	contextMarker any
	arg           db.AddNetworkPasswordParams
}

func (w *registerPasswordWriter) AddNetworkPassword(
	ctx context.Context,
	arg db.AddNetworkPasswordParams,
) (db.McNetworkPassword, error) {
	w.calls++
	w.contextMarker = ctx.Value(networkHandlerContextKey{})
	w.arg = arg
	return w.password, w.err
}

type registerNetworkQueries struct {
	networkWriter  *registerNetworkWriter
	passwordWriter *registerPasswordWriter
	audit          *registerAuditDB
}

func (q registerNetworkQueries) InTransaction(queries dbscope.NetworkQueries) dbscope.NetworkQueries {
	return queries.WithExecutor(q.audit)
}

// registerAuditDB fakes the network-scoped queries a registration runs to
// record its audit events.
type registerAuditDB struct {
	insertErr error
	// keyLookups holds the network ID of each API key name lookup.
	keyLookups []pgtype.UUID
	audits     []db.InsertAuditEventParams
}

func (d *registerAuditDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if !strings.Contains(query, "-- name: InsertAuditEvents ") {
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", query)
	}
	var batch db.InsertAuditEventsParams
	fields := reflect.ValueOf(&batch).Elem()
	for i, arg := range args {
		if arg != nil {
			fields.Field(i).Set(reflect.ValueOf(arg).Convert(fields.Field(i).Type()))
		}
	}
	if d.insertErr != nil {
		return pgconn.CommandTag{}, d.insertErr
	}
	d.audits = append(d.audits, unbatchAuditEvents(batch)...)
	return pgconn.NewCommandTag("INSERT 0 2"), nil
}

func (d *registerAuditDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (d *registerAuditDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if !strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: fmt.Errorf("unexpected query row %s", query)}
	}
	d.keyLookups = append(d.keyLookups, args[1].(pgtype.UUID))
	if args[0] != networkHandlerUUID(networkHandlerAuthKeyID) || args[1] != networkHandlerUUID(registerAuthNetworkID) {
		return reflectRow{err: pgx.ErrNoRows}
	}
	return textRow{value: pgtype.Text{String: networkHandlerAuthKeyName, Valid: true}}
}

func (q registerNetworkQueries) RegisterMCNetwork(
	ctx context.Context,
	arg db.RegisterMCNetworkParams,
) (db.McNetwork, error) {
	return q.networkWriter.RegisterMCNetwork(ctx, arg)
}

func (q registerNetworkQueries) AddNetworkPassword(
	ctx context.Context,
	arg db.AddNetworkPasswordParams,
) (db.McNetworkPassword, error) {
	return q.passwordWriter.AddNetworkPassword(ctx, arg)
}

type registerNetworkUnitOfWork struct {
	queries       networkRegistrationQueries
	calls         int
	contextMarker any
	beginErr      error
	commitErr     error
	rollbackErr   error
	workErr       error
}

func (u *registerNetworkUnitOfWork) Run(
	ctx context.Context,
	work func(networkRegistrationQueries) error,
) error {
	u.calls++
	u.contextMarker = ctx.Value(networkHandlerContextKey{})
	if u.beginErr != nil {
		return u.beginErr
	}
	u.workErr = work(u.queries)
	if u.workErr != nil {
		if u.rollbackErr != nil {
			return errors.Join(u.workErr, u.rollbackErr)
		}
		return u.workErr
	}
	return u.commitErr
}

func assertRegistrationEventHasNoCommittedNetworkID(t *testing.T, event *wideevent.WideEvent) {
	t.Helper()
	if event.NetworkID != "" {
		t.Fatalf(
			"wide-event network ID = %q, want empty because registration did not commit",
			event.NetworkID,
		)
	}
}

func TestRegisterNetworkSuccess(t *testing.T) {
	tests := []struct {
		name              string
		body              string
		generatedName     string
		wantName          string
		wantDisplayName   pgtype.Text
		wantReadableCalls int
	}{
		{
			name:              "explicit name is trimmed",
			body:              `{"name":"  customer-network  "}`,
			generatedName:     "unused-generated-name",
			wantName:          "customer-network",
			wantReadableCalls: 0,
		},
		{
			name:              "display name is stored trimmed",
			body:              `{"name":"customer-network","display_name":"  Customer Network  "}`,
			generatedName:     "unused-generated-name",
			wantName:          "customer-network",
			wantDisplayName:   pgtype.Text{String: "Customer Network", Valid: true},
			wantReadableCalls: 0,
		},
		{
			name:              "empty body generates a name",
			body:              "",
			generatedName:     "generated-network-name",
			wantName:          "generated-network-name",
			wantReadableCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			generator := &networkHandlerIDGenerator{
				name:     tt.generatedName,
				password: generatedPassword,
			}
			networkWriter := &registerNetworkWriter{
				network: db.McNetwork{ID: networkHandlerUUID(registeredNetworkID)},
			}
			passwordWriter := &registerPasswordWriter{}
			authQueries := authenticatedNetworkQueries(t, registerAuthPassword)
			server, unitOfWork := newRegisterNetworkTestServer(generator, networkWriter, passwordWriter, authQueries)

			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
			ctx := context.WithValue(t.Context(), networkHandlerContextKey{}, "request-context")
			ctx = wideevent.WithEvent(ctx, event)
			request := httptest.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"/v0/networks/register",
				strings.NewReader(tt.body),
			)
			addRegisterAuthentication(request, registerAuthPassword)
			recorder := httptest.NewRecorder()

			server.RegisterNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, http.StatusCreated, map[string]any{
				"network_id":       registeredNetworkID,
				"network_name":     tt.wantName,
				"network_password": generatedPassword,
				"network_secret":   generatedPassword,
			})
			if generator.readableCalls != tt.wantReadableCalls {
				t.Fatalf("ReadableName() calls = %d, want %d", generator.readableCalls, tt.wantReadableCalls)
			}
			if generator.passwordCalls != 1 {
				t.Fatalf("PasswordWithoutSymbols() calls = %d, want 1", generator.passwordCalls)
			}
			if generator.passwordLength != 32 {
				t.Fatalf("PasswordWithoutSymbols() length = %d, want 32", generator.passwordLength)
			}
			if networkWriter.calls != 1 {
				t.Fatalf("RegisterMCNetwork() calls = %d, want 1", networkWriter.calls)
			}
			if networkWriter.arg.Name != tt.wantName {
				t.Fatalf("RegisterMCNetwork() name = %q, want %q", networkWriter.arg.Name, tt.wantName)
			}
			if networkWriter.arg.DisplayName != tt.wantDisplayName {
				t.Fatalf("RegisterMCNetwork() display name = %#v, want %#v", networkWriter.arg.DisplayName, tt.wantDisplayName)
			}
			if passwordWriter.calls != 1 {
				t.Fatalf("AddNetworkPassword() calls = %d, want 1", passwordWriter.calls)
			}
			if passwordWriter.arg.McNetworkID != networkHandlerUUID(registeredNetworkID) {
				t.Fatalf("AddNetworkPassword() network ID = %v, want %v", passwordWriter.arg.McNetworkID, networkHandlerUUID(registeredNetworkID))
			}
			if passwordWriter.arg.Name != (pgtype.Text{String: "default", Valid: true}) {
				t.Fatalf("AddNetworkPassword() name = %#v, want default", passwordWriter.arg.Name)
			}
			wantSHA256 := sha256.Sum256([]byte(generatedPassword))
			if !bytes.Equal(passwordWriter.arg.PasswordSha256, wantSHA256[:]) {
				t.Fatalf("stored password SHA-256 = %x, want %x", passwordWriter.arg.PasswordSha256, wantSHA256)
			}
			assertNetworkHandlerContextMarker(t, authQueries.contextMarker)
			assertNetworkHandlerContextMarker(t, unitOfWork.contextMarker)
			assertNetworkHandlerContextMarker(t, networkWriter.contextMarker)
			assertNetworkHandlerContextMarker(t, passwordWriter.contextMarker)
			if event.Operation != "register_network" {
				t.Fatalf("wide-event operation = %q, want register_network", event.Operation)
			}
			if event.NetworkID != registeredNetworkID {
				t.Fatalf("wide-event network ID = %q, want committed network ID %q", event.NetworkID, registeredNetworkID)
			}
		})
	}
}

func TestRegisterNetworkRejectsAuthenticationAndInvalidJSONBeforeWriting(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		networkID     string
		credential    string
		authQueryErr  error
		wantStatus    int
		wantError     string
		wantAuthCalls int
	}{
		{
			name:       "missing credential",
			body:       `{"name":"customer-network"}`,
			networkID:  registerAuthNetworkID,
			wantStatus: http.StatusUnauthorized,
			wantError:  "Unauthorized",
		},
		{
			name:       "missing authentication network ID",
			body:       `{"name":"customer-network"}`,
			credential: registerAuthPassword,
			wantStatus: http.StatusUnauthorized,
			wantError:  "Unauthorized",
		},
		{
			name:       "malformed authentication network ID",
			body:       `{"name":"customer-network"}`,
			networkID:  "not-a-uuid",
			credential: registerAuthPassword,
			wantStatus: http.StatusUnauthorized,
			wantError:  "Unauthorized",
		},
		{
			name:          "incorrect credential",
			body:          `{"name":"customer-network"}`,
			networkID:     registerAuthNetworkID,
			credential:    "wrong-password",
			wantStatus:    http.StatusUnauthorized,
			wantError:     "Unauthorized",
			wantAuthCalls: 1,
		},
		{
			name:          "credential check fails",
			body:          `{"name":"customer-network"}`,
			networkID:     registerAuthNetworkID,
			credential:    registerAuthPassword,
			authQueryErr:  errors.New("database unavailable"),
			wantStatus:    http.StatusInternalServerError,
			wantError:     "Failed to verify credentials",
			wantAuthCalls: 1,
		},
		{
			name:          "unknown field",
			body:          `{"name":"customer-network","unexpected":true}`,
			networkID:     registerAuthNetworkID,
			credential:    registerAuthPassword,
			wantStatus:    http.StatusBadRequest,
			wantError:     `unknown field "unexpected"`,
			wantAuthCalls: 1,
		},
		{
			name:          "malformed JSON",
			body:          `{"name":`,
			networkID:     registerAuthNetworkID,
			credential:    registerAuthPassword,
			wantStatus:    http.StatusBadRequest,
			wantError:     "invalid JSON",
			wantAuthCalls: 1,
		},
		{
			name:          "multiple JSON values",
			body:          `{"name":"one"} {"name":"two"}`,
			networkID:     registerAuthNetworkID,
			credential:    registerAuthPassword,
			wantStatus:    http.StatusBadRequest,
			wantError:     "request body must contain a single JSON object",
			wantAuthCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			generator := &networkHandlerIDGenerator{name: "generated", password: generatedPassword}
			networkWriter := &registerNetworkWriter{}
			passwordWriter := &registerPasswordWriter{}
			authQueries := authenticatedNetworkQueries(t, registerAuthPassword)
			authQueries.err = tt.authQueryErr
			server, unitOfWork := newRegisterNetworkTestServer(generator, networkWriter, passwordWriter, authQueries)
			request := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodPost,
				"/v0/networks/register",
				strings.NewReader(tt.body),
			)
			if tt.networkID != "" {
				request.Header.Set("X-Network-ID", tt.networkID)
			}
			if tt.credential != "" {
				request.Header.Set(networkCredentialHeaderName, tt.credential)
			}
			recorder := httptest.NewRecorder()

			server.RegisterNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{"error": tt.wantError})
			if authQueries.calls != tt.wantAuthCalls {
				t.Fatalf("authentication query calls = %d, want %d", authQueries.calls, tt.wantAuthCalls)
			}
			if networkWriter.calls != 0 {
				t.Fatalf("RegisterMCNetwork() calls = %d, want 0", networkWriter.calls)
			}
			if passwordWriter.calls != 0 {
				t.Fatalf("AddNetworkPassword() calls = %d, want 0", passwordWriter.calls)
			}
			if unitOfWork.calls != 0 {
				t.Fatalf("registration unit of work calls = %d, want 0", unitOfWork.calls)
			}
			if generator.readableCalls != 0 || generator.passwordCalls != 0 {
				t.Fatalf(
					"generator calls = readable %d, password %d; want both 0",
					generator.readableCalls,
					generator.passwordCalls,
				)
			}
		})
	}
}

func TestRegisterNetworkFailureResponses(t *testing.T) {
	tests := []struct {
		name              string
		generator         *networkHandlerIDGenerator
		networkErr        error
		passwordWriteErr  error
		wantError         string
		wantEventError    string
		wantUOWCalls      int
		wantNetworkCalls  int
		wantPasswordCalls int
	}{
		{
			name:           "generated name failure",
			generator:      &networkHandlerIDGenerator{nameErr: errors.New("entropy unavailable")},
			wantError:      "Failed to generate network name",
			wantEventError: "network_name_generation_failed",
		},
		{
			name:             "generic network database failure",
			generator:        &networkHandlerIDGenerator{name: "generated", password: generatedPassword},
			networkErr:       errors.New("database unavailable"),
			wantError:        "Failed to register network",
			wantEventError:   "network_registration_failed",
			wantUOWCalls:     1,
			wantNetworkCalls: 1,
		},
		{
			name:           "password generation failure",
			generator:      &networkHandlerIDGenerator{name: "generated", passwordErr: errors.New("entropy unavailable")},
			wantError:      "Failed to generate network password",
			wantEventError: "network_password_generation_failed",
		},
		{
			name:              "password database failure",
			generator:         &networkHandlerIDGenerator{name: "generated", password: generatedPassword},
			passwordWriteErr:  errors.New("database unavailable"),
			wantError:         "Failed to add network password",
			wantEventError:    "network_password_store_failed",
			wantUOWCalls:      1,
			wantNetworkCalls:  1,
			wantPasswordCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			networkWriter := &registerNetworkWriter{
				network: db.McNetwork{ID: networkHandlerUUID(registeredNetworkID)},
				err:     tt.networkErr,
			}
			passwordWriter := &registerPasswordWriter{err: tt.passwordWriteErr}
			server, unitOfWork := newRegisterNetworkTestServer(
				tt.generator,
				networkWriter,
				passwordWriter,
				authenticatedNetworkQueries(t, registerAuthPassword),
			)
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
			request := httptest.NewRequestWithContext(
				wideevent.WithEvent(t.Context(), event),
				http.MethodPost,
				"/v0/networks/register",
				strings.NewReader(`{}`),
			)
			addRegisterAuthentication(request, registerAuthPassword)
			recorder := httptest.NewRecorder()

			server.RegisterNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
				"error": tt.wantError,
			})
			if event.ErrorType != tt.wantEventError {
				t.Fatalf("wide-event error type = %q, want %q", event.ErrorType, tt.wantEventError)
			}
			assertRegistrationEventHasNoCommittedNetworkID(t, event)
			if unitOfWork.calls != tt.wantUOWCalls {
				t.Fatalf("registration unit of work calls = %d, want %d", unitOfWork.calls, tt.wantUOWCalls)
			}
			if networkWriter.calls != tt.wantNetworkCalls {
				t.Fatalf("RegisterMCNetwork() calls = %d, want %d", networkWriter.calls, tt.wantNetworkCalls)
			}
			if passwordWriter.calls != tt.wantPasswordCalls {
				t.Fatalf("AddNetworkPassword() calls = %d, want %d", passwordWriter.calls, tt.wantPasswordCalls)
			}
		})
	}
}

func TestRegisterNetworkUnitOfWorkFailuresRespondOnce(t *testing.T) {
	tests := []struct {
		name              string
		beginErr          error
		commitErr         error
		wantNetworkCalls  int
		wantPasswordCalls int
	}{
		{
			name:     "begin failure prevents writes",
			beginErr: errors.New("transaction unavailable"),
		},
		{
			name:              "commit failure after writes",
			commitErr:         errors.New("transaction unavailable"),
			wantNetworkCalls:  1,
			wantPasswordCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			generator := &networkHandlerIDGenerator{name: "generated", password: generatedPassword}
			networkWriter := &registerNetworkWriter{
				network: db.McNetwork{ID: networkHandlerUUID(registeredNetworkID)},
			}
			passwordWriter := &registerPasswordWriter{}
			server, unitOfWork := newRegisterNetworkTestServer(
				generator,
				networkWriter,
				passwordWriter,
				authenticatedNetworkQueries(t, registerAuthPassword),
			)
			unitOfWork.beginErr = tt.beginErr
			unitOfWork.commitErr = tt.commitErr
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
			request := httptest.NewRequestWithContext(
				wideevent.WithEvent(t.Context(), event),
				http.MethodPost,
				"/v0/networks/register",
				strings.NewReader(`{"name":"customer-network"}`),
			)
			addRegisterAuthentication(request, registerAuthPassword)
			recorder := httptest.NewRecorder()

			server.RegisterNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
				"error": "Failed to register network",
			})
			if event.ErrorType != "network_registration_failed" {
				t.Fatalf("wide-event error type = %q, want network_registration_failed", event.ErrorType)
			}
			assertRegistrationEventHasNoCommittedNetworkID(t, event)
			if networkWriter.calls != tt.wantNetworkCalls {
				t.Fatalf("RegisterMCNetwork() calls = %d, want %d", networkWriter.calls, tt.wantNetworkCalls)
			}
			if passwordWriter.calls != tt.wantPasswordCalls {
				t.Fatalf("AddNetworkPassword() calls = %d, want %d", passwordWriter.calls, tt.wantPasswordCalls)
			}
		})
	}
}

func TestRegisterNetworkReportsPasswordInsertAndRollbackFailures(t *testing.T) {
	networkWriter := &registerNetworkWriter{network: db.McNetwork{ID: networkHandlerUUID(registeredNetworkID)}}
	passwordErr := errors.New("password insert failed")
	passwordWriter := &registerPasswordWriter{err: passwordErr}
	server, unitOfWork := newRegisterNetworkTestServer(
		&networkHandlerIDGenerator{name: "generated", password: generatedPassword},
		networkWriter,
		passwordWriter,
		authenticatedNetworkQueries(t, registerAuthPassword),
	)
	rollbackErr := errors.New("rollback failed")
	unitOfWork.rollbackErr = rollbackErr
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/register")
	request := httptest.NewRequestWithContext(
		wideevent.WithEvent(t.Context(), event),
		http.MethodPost,
		"/v0/networks/register",
		strings.NewReader(`{"name":"customer-network"}`),
	)
	addRegisterAuthentication(request, registerAuthPassword)
	recorder := httptest.NewRecorder()

	server.RegisterNetwork(recorder, request)

	assertNetworkHandlerJSON(t, recorder, http.StatusInternalServerError, map[string]any{
		"error": "Failed to add network password",
	})
	wantEventType := "network_password_store_failed"
	if event.ErrorType != wantEventType {
		t.Fatalf("wide-event error type = %q, want %q", event.ErrorType, wantEventType)
	}
	assertRegistrationEventHasNoCommittedNetworkID(t, event)
	if !strings.Contains(event.ErrorMessage, passwordErr.Error()) {
		t.Fatalf("wide-event error message = %q, want primary cause %q", event.ErrorMessage, passwordErr)
	}
	if !strings.Contains(event.ErrorMessage, rollbackErr.Error()) {
		t.Fatalf("wide-event error message = %q, want rollback cause %q", event.ErrorMessage, rollbackErr)
	}
	if !errors.Is(unitOfWork.workErr, passwordErr) {
		t.Fatalf("registration work error = %v, want wrapped primary cause %v", unitOfWork.workErr, passwordErr)
	}
}

func TestVerifyNetworkSuccess(t *testing.T) {
	tests := []struct {
		name       string
		credential string
		bodyField  string
	}{
		{
			name:       "current password field",
			credential: "verification-password",
			bodyField:  "network_password",
		},
		{
			name:       "deprecated secret field",
			credential: "legacy-verification-password",
			bodyField:  "network_secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := authenticatedNetworkQueries(t, tt.credential)
			server := &HTTPServer{
				networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
			}
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/verify")
			ctx := context.WithValue(t.Context(), networkHandlerContextKey{}, "request-context")
			ctx = wideevent.WithEvent(ctx, event)
			body := `{"network_id":"` + registerAuthNetworkID + `","` + tt.bodyField + `":"` + tt.credential + `"}`
			request := httptest.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"/v0/networks/verify",
				strings.NewReader(body),
			)
			recorder := httptest.NewRecorder()

			server.VerifyNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, http.StatusOK, map[string]any{
				"valid":   true,
				"message": "Network verified successfully",
			})
			if queries.calls != 1 {
				t.Fatalf("authentication query calls = %d, want 1", queries.calls)
			}
			if queries.networkID != networkHandlerUUID(registerAuthNetworkID) {
				t.Fatalf("queried network ID = %v, want %v", queries.networkID, networkHandlerUUID(registerAuthNetworkID))
			}
			assertNetworkHandlerContextMarker(t, queries.contextMarker)
			if event.Operation != "verify_network" {
				t.Fatalf("wide-event operation = %q, want verify_network", event.Operation)
			}
			if event.NetworkID != registerAuthNetworkID {
				t.Fatalf("wide-event network ID = %q, want %q", event.NetworkID, registerAuthNetworkID)
			}
		})
	}
}

func TestVerifyNetworkRejectsInvalidBodiesBeforeAuthentication(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantBody   map[string]any
	}{
		{
			name:       "empty body",
			body:       "",
			wantStatus: http.StatusBadRequest,
			wantBody:   map[string]any{"error": "request body is required"},
		},
		{
			name:       "unknown field",
			body:       `{"network_id":"` + registerAuthNetworkID + `","network_password":"password","unexpected":true}`,
			wantStatus: http.StatusBadRequest,
			wantBody:   map[string]any{"error": `unknown field "unexpected"`},
		},
		{
			name:       "multiple JSON values",
			body:       `{}` + ` {}`,
			wantStatus: http.StatusBadRequest,
			wantBody:   map[string]any{"error": "request body must contain a single JSON object"},
		},
		{
			name:       "missing network ID",
			body:       `{"network_password":"password"}`,
			wantStatus: http.StatusBadRequest,
			wantBody: map[string]any{
				"valid":   false,
				"message": "Network ID and password are required",
			},
		},
		{
			name:       "missing credential",
			body:       `{"network_id":"` + registerAuthNetworkID + `"}`,
			wantStatus: http.StatusBadRequest,
			wantBody: map[string]any{
				"valid":   false,
				"message": "Network ID and password are required",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := &networkHandlerPasswordQuerier{}
			server := &HTTPServer{
				networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
			}
			request := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodPost,
				"/v0/networks/verify",
				strings.NewReader(tt.body),
			)
			recorder := httptest.NewRecorder()

			server.VerifyNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, tt.wantBody)
			if queries.calls != 0 {
				t.Fatalf("authentication query calls = %d, want 0", queries.calls)
			}
		})
	}
}

func TestVerifyNetworkRejectsMalformedNetworkIDBeforeAuthentication(t *testing.T) {
	queries := &networkHandlerPasswordQuerier{}
	server := &HTTPServer{
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
	}
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/verify")
	request := httptest.NewRequestWithContext(
		wideevent.WithEvent(t.Context(), event),
		http.MethodPost,
		"/v0/networks/verify",
		strings.NewReader(`{"network_id":"not-a-uuid","network_password":"password"}`),
	)
	recorder := httptest.NewRecorder()

	server.VerifyNetwork(recorder, request)

	assertNetworkHandlerJSON(t, recorder, http.StatusBadRequest, map[string]any{
		"valid":   false,
		"message": "Invalid network ID format",
	})
	if queries.calls != 0 {
		t.Fatalf("authentication query calls = %d, want 0", queries.calls)
	}
	if event.ErrorType != "" || event.ErrorMessage != "" {
		t.Fatalf(
			"wide-event error = (%q, %q), want no operational error",
			event.ErrorType,
			event.ErrorMessage,
		)
	}
}

func TestVerifyNetworkAuthenticationFailures(t *testing.T) {
	tests := []struct {
		name             string
		networkID        string
		password         string
		legacyPassword   string
		storedPassword   string
		queryErr         error
		nilAuthenticator bool
		wantStatus       int
		wantMessage      string
		wantQueryCalls   int
		wantEventError   string
	}{
		{
			name:           "incorrect credential",
			networkID:      registerAuthNetworkID,
			password:       "incorrect-password",
			storedPassword: "correct-password",
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "Invalid network credentials",
			wantQueryCalls: 1,
		},
		{
			name:           "network has no active credentials",
			networkID:      registerAuthNetworkID,
			password:       "password",
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "Invalid network credentials",
			wantQueryCalls: 1,
		},
		{
			name:           "network lookup fails",
			networkID:      registerAuthNetworkID,
			password:       "password",
			queryErr:       errors.New("database unavailable"),
			wantStatus:     http.StatusInternalServerError,
			wantMessage:    "Internal server error",
			wantQueryCalls: 1,
			wantEventError: "verify_network_failed",
		},
		{
			name:             "authenticator is unavailable",
			networkID:        registerAuthNetworkID,
			password:         "password",
			nilAuthenticator: true,
			wantStatus:       http.StatusInternalServerError,
			wantMessage:      "Internal server error",
		},
		{
			name:           "current credential takes precedence over deprecated credential",
			networkID:      registerAuthNetworkID,
			password:       "incorrect-password",
			legacyPassword: "correct-password",
			storedPassword: "correct-password",
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "Invalid network credentials",
			wantQueryCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries := &networkHandlerPasswordQuerier{err: tt.queryErr}
			if tt.storedPassword != "" {
				queries = authenticatedNetworkQueries(t, tt.storedPassword)
				queries.err = tt.queryErr
			}
			server := &HTTPServer{}
			if !tt.nilAuthenticator {
				server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(queries, nil, nil)
			}
			requestBody, err := json.Marshal(models.VerifyNetworkRequest{
				NetworkID:       tt.networkID,
				NetworkPassword: tt.password,
				NetworkSecret:   tt.legacyPassword,
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/networks/verify")
			request := httptest.NewRequestWithContext(
				wideevent.WithEvent(t.Context(), event),
				http.MethodPost,
				"/v0/networks/verify",
				strings.NewReader(string(requestBody)),
			)
			recorder := httptest.NewRecorder()

			server.VerifyNetwork(recorder, request)

			assertNetworkHandlerJSON(t, recorder, tt.wantStatus, map[string]any{
				"valid":   false,
				"message": tt.wantMessage,
			})
			if queries.calls != tt.wantQueryCalls {
				t.Fatalf("authentication query calls = %d, want %d", queries.calls, tt.wantQueryCalls)
			}
			if event.ErrorType != tt.wantEventError {
				t.Fatalf("wide-event error type = %q, want %q", event.ErrorType, tt.wantEventError)
			}
		})
	}
}

func authenticatedNetworkQueries(t *testing.T, password string) *networkHandlerPasswordQuerier {
	t.Helper()

	return &networkHandlerPasswordQuerier{
		passwords: []db.McNetworkPassword{{
			ID:             networkHandlerUUID(networkHandlerAuthKeyID),
			PasswordSha256: networkpassword.Hash(password),
			Name:           pgtype.Text{String: networkHandlerAuthKeyName, Valid: true},
			Active:         true,
		}},
	}
}

func newRegisterNetworkTestServer(
	generator IDGenerator,
	networkWriter *registerNetworkWriter,
	passwordWriter *registerPasswordWriter,
	authQueries *networkHandlerPasswordQuerier,
) (*HTTPServer, *registerNetworkUnitOfWork) {
	unitOfWork := &registerNetworkUnitOfWork{
		queries: registerNetworkQueries{
			networkWriter:  networkWriter,
			passwordWriter: passwordWriter,
			audit:          &registerAuditDB{},
		},
	}
	return &HTTPServer{
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(authQueries, nil, nil),
		networkRegistration:  unitOfWork,
		idGenerator:          generator,
		clock:                clock.NewFixed(auditTestTime),
	}, unitOfWork
}

func addRegisterAuthentication(request *http.Request, password string) {
	request.Header.Set("X-Network-ID", registerAuthNetworkID)
	request.Header.Set(networkCredentialHeaderName, password)
}

func networkHandlerUUID(value string) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.MustParse(value), Valid: true}
}

func assertNetworkHandlerJSON(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	wantStatus int,
	wantBody map[string]any,
) {
	t.Helper()

	if recorder.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, wantStatus, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	var gotBody map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &gotBody); err != nil {
		t.Fatalf("decode response JSON: %v; body = %q", err, recorder.Body.String())
	}
	if !reflect.DeepEqual(gotBody, wantBody) {
		t.Fatalf("response body = %#v, want %#v", gotBody, wantBody)
	}
}

func assertNetworkHandlerContextMarker(t *testing.T, got any) {
	t.Helper()

	if got != "request-context" {
		t.Fatalf("dependency context marker = %v, want request-context", got)
	}
}
