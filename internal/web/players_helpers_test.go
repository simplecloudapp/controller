package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParsePlayerHistoryPaginationStrict(t *testing.T) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/players/sessions?limit=0", nil)
	rec := httptest.NewRecorder()

	_, _, ok := parsePlayerHistoryPagination(rec, req)
	if ok {
		t.Fatal("expected strict limit validation failure")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
}

func TestParsePlayerListFilters(t *testing.T) {
	t.Parallel()

	t.Run("defaults", func(t *testing.T) {
		t.Parallel()

		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players", nil)
		filters, err := parsePlayerListFilters(request)
		if err != nil {
			t.Fatalf("parsePlayerListFilters() error = %v", err)
		}
		if filters.Online != nil || filters.Search != "" || filters.Server != "" || filters.Proxy != "" ||
			len(filters.PlayerIDs) != 0 || filters.FirstSeenFrom != nil || filters.FirstSeenTo != nil ||
			filters.LastSeenFrom != nil || filters.LastSeenTo != nil ||
			filters.OnlineTimeSecondsMin != nil || filters.OnlineTimeSecondsMax != nil {
			t.Fatalf("unexpected default filters: %+v", filters)
		}
		if filters.SortBy != "" || filters.SortOrder != "" {
			t.Fatalf("default sorting = %s/%s, want raw empty values (service applies defaults)", filters.SortBy, filters.SortOrder)
		}
		if filters.Limit != DefaultPaginationLimit || filters.Offset != 0 {
			t.Fatalf("default pagination = %d/%d, want %d/0", filters.Limit, filters.Offset, DefaultPaginationLimit)
		}
	})

	t.Run("combined filters pass sort values through raw", func(t *testing.T) {
		t.Parallel()

		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/v0/players?search=Wet_Test&online=true&server=lobby-1&proxy=proxy-1"+
				"&first_seen_from=2026-01-01T00:00:00Z&first_seen_to=2026-01-31T23:59:59Z"+
				"&last_seen_from=2026-02-01T00:00:00Z&last_seen_to=2026-02-28T23:59:59Z"+
				"&online_time_seconds_min=60&online_time_seconds_max=3600"+
				"&player_id="+testUUID1+"&player_id="+testUUID2+
				"&sort_by=first_login&sort_order=asc&limit=25&offset=3", nil)
		filters, err := parsePlayerListFilters(request)
		if err != nil {
			t.Fatalf("parsePlayerListFilters() error = %v", err)
		}
		if filters.Search != "Wet_Test" || filters.Server != "lobby-1" || filters.Proxy != "proxy-1" {
			t.Fatalf("text filters = %+v", filters)
		}
		if !reflect.DeepEqual(filters.PlayerIDs, []string{testUUID1, testUUID2}) {
			t.Fatalf("player IDs = %v, want [%s %s]", filters.PlayerIDs, testUUID1, testUUID2)
		}
		assertTimePointer(t, "FirstSeenFrom", filters.FirstSeenFrom, "2026-01-01T00:00:00Z")
		assertTimePointer(t, "FirstSeenTo", filters.FirstSeenTo, "2026-01-31T23:59:59Z")
		assertTimePointer(t, "LastSeenFrom", filters.LastSeenFrom, "2026-02-01T00:00:00Z")
		assertTimePointer(t, "LastSeenTo", filters.LastSeenTo, "2026-02-28T23:59:59Z")
		if filters.OnlineTimeSecondsMin == nil || *filters.OnlineTimeSecondsMin != 60 ||
			filters.OnlineTimeSecondsMax == nil || *filters.OnlineTimeSecondsMax != 3600 {
			t.Fatalf("online-time range = %v/%v, want 60/3600", filters.OnlineTimeSecondsMin, filters.OnlineTimeSecondsMax)
		}
		if filters.Online == nil || !*filters.Online {
			t.Fatalf("online filter = %v, want true", filters.Online)
		}
		if filters.SortBy != "first_login" || filters.SortOrder != "asc" {
			t.Fatalf("sorting = %s/%s, want raw first_login/asc (service normalizes)", filters.SortBy, filters.SortOrder)
		}
		if filters.Limit != 25 || filters.Offset != 3 {
			t.Fatalf("pagination = %d/%d, want 25/3", filters.Limit, filters.Offset)
		}
	})
}

func TestParsePlayerListFiltersAcceptsOverlongSearch(t *testing.T) {
	t.Parallel()

	longSearch := strings.Repeat("a", MaxPlayerNameLength+1)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players?search="+longSearch, nil)
	filters, err := parsePlayerListFilters(request)
	if err != nil {
		t.Fatalf("parsePlayerListFilters() error = %v, want overlong search to pass through (it matches nothing)", err)
	}
	if filters.Search != longSearch {
		t.Fatalf("search = %q, want %q", filters.Search, longSearch)
	}
}

func TestParsePlayerListFiltersAcceptsLegacyConnectionNames(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/v0/players?online=true&server=play.example.net&proxy=proxy.eu-1", nil)
	filters, err := parsePlayerListFilters(request)
	if err != nil {
		t.Fatalf("parsePlayerListFilters() error = %v, want legacy names accepted (they are only cache lookup keys)", err)
	}
	if filters.Server != "play.example.net" || filters.Proxy != "proxy.eu-1" {
		t.Fatalf("connection filters = %q/%q, want play.example.net/proxy.eu-1", filters.Server, filters.Proxy)
	}
}

func TestParsePlayerListFiltersAcceptsCommonBoolSpellings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value string
		want  bool
	}{
		{value: "true", want: true},
		{value: "TRUE", want: true},
		{value: "1", want: true},
		{value: "false", want: false},
		{value: "False", want: false},
		{value: "0", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players?online="+tt.value, nil)
			filters, err := parsePlayerListFilters(request)
			if err != nil {
				t.Fatalf("parsePlayerListFilters(online=%s) error = %v", tt.value, err)
			}
			if filters.Online == nil || *filters.Online != tt.want {
				t.Fatalf("online filter = %v, want %v", filters.Online, tt.want)
			}
		})
	}
}

func TestParsePlayerListFiltersRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		query string
	}{
		{name: "online", query: "online=yes"},
		{name: "player ID", query: "player_id=not-a-uuid"},
		{name: "first seen timestamp", query: "first_seen_from=yesterday"},
		{name: "last seen timestamp", query: "last_seen_to=tomorrow"},
		{name: "negative online time", query: "online_time_seconds_min=-1"},
		{name: "invalid online time", query: "online_time_seconds_max=one-hour"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/players?"+tt.query, nil)
			if _, err := parsePlayerListFilters(request); err == nil {
				t.Fatal("parsePlayerListFilters() error = nil, want validation failure")
			}
		})
	}
}

func assertTimePointer(t *testing.T, name string, got *time.Time, want string) {
	t.Helper()
	wantTime, err := time.Parse(time.RFC3339, want)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !got.Equal(wantTime) {
		t.Fatalf("%s = %v, want %s", name, got, want)
	}
}
