package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/player"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	testNetworkID = "00000000-0000-0000-0000-000000000001"
	testPlayerID  = "00000000-0000-0000-0000-000000000002"
)

type wrappedErrorPlayerLookup struct {
	err error
}

func (l wrappedErrorPlayerLookup) GetPlayerWithProfile(
	context.Context,
	db.GetPlayerWithProfileParams,
) (db.GetPlayerWithProfileRow, error) {
	return db.GetPlayerWithProfileRow{}, fmt.Errorf("lookup player: %w", l.err)
}

func (l wrappedErrorPlayerLookup) GetPlayerByNameOnNetwork(
	context.Context,
	db.GetPlayerByNameOnNetworkParams,
) (db.GetPlayerByNameOnNetworkRow, error) {
	var playerID pgtype.UUID
	if err := playerID.Scan(testPlayerID); err != nil {
		panic(err)
	}
	return db.GetPlayerByNameOnNetworkRow{PlayerID: playerID}, nil
}

func (l wrappedErrorPlayerLookup) ListNetworkPlayersByIDs(
	context.Context,
	db.ListNetworkPlayersByIDsParams,
) ([]db.ListNetworkPlayersByIDsRow, error) {
	return nil, nil
}

type wrappedErrorPropertyReader struct {
	properties []byte
	err        error
}

func (r wrappedErrorPropertyReader) GetNetworkPlayerProperties(
	context.Context,
	db.GetNetworkPlayerPropertiesParams,
) ([]byte, error) {
	if r.err != nil {
		return nil, fmt.Errorf("read properties: %w", r.err)
	}
	return r.properties, nil
}

type wrappedErrorPropertyWriter struct {
	updateErr error
	patchErr  error
	deleteErr error
}

func (w wrappedErrorPropertyWriter) UpdateNetworkPlayerProperties(
	context.Context,
	db.UpdateNetworkPlayerPropertiesParams,
) (db.UpdateNetworkPlayerPropertiesRow, error) {
	return db.UpdateNetworkPlayerPropertiesRow{}, fmt.Errorf("update properties: %w", w.updateErr)
}

func (w wrappedErrorPropertyWriter) PatchNetworkPlayerProperties(
	context.Context,
	db.PatchNetworkPlayerPropertiesParams,
) (db.PatchNetworkPlayerPropertiesRow, error) {
	return db.PatchNetworkPlayerPropertiesRow{}, fmt.Errorf("patch properties: %w", w.patchErr)
}

func (w wrappedErrorPropertyWriter) DeleteNetworkPlayerProperties(
	context.Context,
	db.DeleteNetworkPlayerPropertiesParams,
) (db.DeleteNetworkPlayerPropertiesRow, error) {
	return db.DeleteNetworkPlayerPropertiesRow{}, fmt.Errorf("delete properties: %w", w.deleteErr)
}

func TestPlayerLookupHandlersClassifyWrappedNotFound(t *testing.T) {
	t.Parallel()

	service := player.NewService(
		player.DatabaseDependencies{
			Lookup: wrappedErrorPlayerLookup{err: player.ErrPlayerNotFound},
		},
		cache.NewMemoryPlayerStore(),
		nil,
	)

	tests := []struct {
		name    string
		target  string
		handler networkScopedHandlerFunc
	}{
		{
			name:    "by ID",
			target:  "/v0/players/id?player_id=" + testPlayerID,
			handler: (*HTTPNetworkScopedRequest).handleGetPlayer,
		},
		{
			name:    "by name",
			target:  "/v0/players/name?name=Steve",
			handler: (*HTTPNetworkScopedRequest).handleGetPlayerByName,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.target, nil)
			scopedRequest := newPlayerErrorTestRequest(service)

			test.handler(scopedRequest, recorder, request)

			assertPlayerErrorResponse(t, recorder, http.StatusNotFound, "Player not found")
		})
	}
}

func TestPlayerPropertyHandlersClassifyWrappedErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		body       string
		handler    networkScopedHandlerFunc
		reader     wrappedErrorPropertyReader
		writer     wrappedErrorPropertyWriter
		wantStatus int
		wantError  string
	}{
		{
			name:       "get player not found",
			method:     http.MethodGet,
			handler:    (*HTTPNetworkScopedRequest).handleGetPlayerProperties,
			reader:     wrappedErrorPropertyReader{err: player.ErrPlayerNotFound},
			wantStatus: http.StatusNotFound,
			wantError:  "Player not found",
		},
		{
			name:       "update player not found",
			method:     http.MethodPut,
			body:       `{"properties":{"key":"value"}}`,
			handler:    (*HTTPNetworkScopedRequest).handleUpdatePlayerProperties,
			writer:     wrappedErrorPropertyWriter{updateErr: player.ErrPlayerNotFound},
			wantStatus: http.StatusNotFound,
			wantError:  "Player not found",
		},
		{
			name:       "update properties too large",
			method:     http.MethodPut,
			body:       `{"properties":{"key":"value"}}`,
			handler:    (*HTTPNetworkScopedRequest).handleUpdatePlayerProperties,
			writer:     wrappedErrorPropertyWriter{updateErr: player.ErrPropertiesTooLarge},
			wantStatus: http.StatusBadRequest,
			wantError:  "Properties exceed maximum size (4KB)",
		},
		{
			name:       "patch player not found",
			method:     http.MethodPatch,
			body:       `{"properties":{"key":"value"}}`,
			handler:    (*HTTPNetworkScopedRequest).handlePatchPlayerProperties,
			reader:     wrappedErrorPropertyReader{err: player.ErrPlayerNotFound},
			wantStatus: http.StatusNotFound,
			wantError:  "Player not found",
		},
		{
			name:       "patch properties too large",
			method:     http.MethodPatch,
			body:       `{"properties":{"key":"value"}}`,
			handler:    (*HTTPNetworkScopedRequest).handlePatchPlayerProperties,
			reader:     wrappedErrorPropertyReader{properties: []byte(`{}`)},
			writer:     wrappedErrorPropertyWriter{patchErr: player.ErrPropertiesTooLarge},
			wantStatus: http.StatusBadRequest,
			wantError:  "Properties exceed maximum size (4KB)",
		},
		{
			name:       "delete player not found",
			method:     http.MethodDelete,
			body:       `{"keys":["key"]}`,
			handler:    (*HTTPNetworkScopedRequest).handleDeletePlayerProperties,
			writer:     wrappedErrorPropertyWriter{deleteErr: player.ErrPlayerNotFound},
			wantStatus: http.StatusNotFound,
			wantError:  "Player not found",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			service := player.NewService(
				player.DatabaseDependencies{
					PropertyReader: test.reader,
					PropertyWriter: test.writer,
				},
				cache.NewMemoryPlayerStore(),
				nil,
			)
			target := "/v0/players/properties?player_id=" + testPlayerID
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), test.method, target, strings.NewReader(test.body))
			scopedRequest := newPlayerErrorTestRequest(service)

			test.handler(scopedRequest, recorder, request)

			assertPlayerErrorResponse(t, recorder, test.wantStatus, test.wantError)
		})
	}
}

func TestHandleListPlayersMapsInvalidParamsToBadRequest(t *testing.T) {
	t.Parallel()

	service := player.NewService(player.DatabaseDependencies{}, cache.NewMemoryPlayerStore(), nil)

	tests := []struct {
		name      string
		query     string
		wantError string
	}{
		{name: "sort field", query: "sort_by=rank", wantError: "invalid sort_by field; valid options: name, last_seen, last_login, online_time_seconds, online_time, first_seen, first_login"},
		{name: "sort order", query: "sort_order=sideways", wantError: "sort_order must be asc or desc"},
		{name: "offline server", query: "online=false&server=lobby-1", wantError: "server filter requires online=true"},
		{name: "offline proxy", query: "online=false&proxy=proxy-1", wantError: "proxy filter requires online=true"},
		{name: "first seen range", query: "first_seen_from=2026-02-01T00:00:00Z&first_seen_to=2026-01-01T00:00:00Z", wantError: "first_seen_from must be before or equal to first_seen_to"},
		{name: "last seen range", query: "last_seen_from=2026-02-01T00:00:00Z&last_seen_to=2026-01-01T00:00:00Z", wantError: "last_seen_from must be before or equal to last_seen_to"},
		{name: "online time range", query: "online_time_seconds_min=3600&online_time_seconds_max=60", wantError: "online_time_seconds_min must be less than or equal to online_time_seconds_max"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players?"+test.query, nil)
			scopedRequest := newPlayerErrorTestRequest(service)

			(*HTTPNetworkScopedRequest).handleListPlayers(scopedRequest, recorder, request)

			assertPlayerErrorResponse(t, recorder, http.StatusBadRequest, test.wantError)
		})
	}
}

func newPlayerErrorTestRequest(service *player.Service) *HTTPNetworkScopedRequest {
	return &HTTPNetworkScopedRequest{
		networkID:     testNetworkID,
		playerService: service,
	}
}

func assertPlayerErrorResponse(t *testing.T, recorder *httptest.ResponseRecorder, wantStatus int, wantError string) {
	t.Helper()

	if recorder.Code != wantStatus {
		t.Errorf("status = %d, want %d", recorder.Code, wantStatus)
	}
	wantBody := fmt.Sprintf("{\"error\":%q}\n", wantError)
	if recorder.Body.String() != wantBody {
		t.Errorf("body = %q, want %q", recorder.Body.String(), wantBody)
	}
}
