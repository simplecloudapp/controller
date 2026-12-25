package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseListFilterValidation(t *testing.T) {
	tests := []struct {
		name  string
		query string
		parse func(*http.Request) error
	}{
		{
			name:  "invalid UUID",
			query: "server_id=not-a-uuid",
			parse: func(r *http.Request) error {
				_, err := parseServerListFilters(r)
				return err
			},
		},
		{
			name:  "invalid state",
			query: "state=RUNNING",
			parse: func(r *http.Request) error {
				_, err := parseServerListFilters(r)
				return err
			},
		},
		{
			name:  "invalid type",
			query: "type=LOBBY",
			parse: func(r *http.Request) error {
				_, err := parseServerGroupListFilters(r)
				return err
			},
		},
		{
			name:  "invalid boolean",
			query: "active=yes",
			parse: func(r *http.Request) error {
				_, err := parseServerGroupListFilters(r)
				return err
			},
		},
		{
			name:  "invalid source type",
			query: "source_type=archive",
			parse: func(r *http.Request) error {
				_, err := parsePersistentServerListFilters(r)
				return err
			},
		},
		{
			name:  "invalid numerical ID",
			query: "numerical_id=one",
			parse: func(r *http.Request) error {
				_, err := parseServerListFilters(r)
				return err
			},
		},
		{
			name:  "invalid sort order",
			query: "sort_order=sideways",
			parse: func(r *http.Request) error {
				_, err := parseServerListFilters(r)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?"+tt.query, nil)
			if err := tt.parse(r); err == nil {
				t.Fatal("expected parsing to fail")
			}
		})
	}
}

func TestParseOptionalListPagination(t *testing.T) {
	tests := []struct {
		name        string
		query       string
		want        listPagination
		wantFailure bool
	}{
		{name: "disabled", want: listPagination{}},
		{name: "first page", query: "limit=1", want: listPagination{Enabled: true, Limit: 1}},
		{name: "last valid limit", query: "limit=500&offset=12", want: listPagination{Enabled: true, Limit: 500, Offset: 12}},
		{name: "offset without limit", query: "offset=1", wantFailure: true},
		{name: "zero limit", query: "limit=0", wantFailure: true},
		{name: "limit too large", query: "limit=501", wantFailure: true},
		{name: "negative offset", query: "limit=10&offset=-1", wantFailure: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?"+tt.query, nil)
			got, err := parseOptionalListPagination(r.URL.Query())
			if tt.wantFailure {
				if err == nil {
					t.Fatal("expected parsing to fail")
				}
				return
			}
			if err != nil {
				t.Fatalf("parse pagination: %v", err)
			}
			if got != tt.want {
				t.Fatalf("pagination = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseCombinedServerFilters(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/v0/servers?server_id="+testUUID1+","+testUUID2+
			"&server_group_id="+testUUID1+
			"&persistent_server_id="+testUUID2+
			"&serverhost_id="+testUUID1+
			"&state=AVAILABLE,STARTING&type=SERVER,PROXY&tags=lobby,minigame"+
			"&name=alpha,beta&numerical_id=1,2&sort_by=state&sort_order=desc&limit=25&offset=5", nil)

	got, err := parseServerListFilters(r)
	if err != nil {
		t.Fatalf("parse filters: %v", err)
	}
	if len(got.ServerIDs) != 2 || len(got.States) != 2 || len(got.Types) != 2 || len(got.Tags) != 2 {
		t.Fatalf("unexpected list filters: %+v", got)
	}
	if got.SortBy != "state" || got.SortOrder != "desc" || got.Pagination.Limit != 25 || got.Pagination.Offset != 5 {
		t.Fatalf("unexpected sorting or pagination: %+v", got)
	}
}

func TestParseCombinedServerGroupFilters(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/v0/server-groups?server_group_id="+testUUID1+","+testUUID2+
			"&name=alpha,beta&type=SERVER&tags=lobby,public&active=false"+
			"&source_type=blueprint,image&blueprint_id="+testUUID1+"&limit=10", nil)

	got, err := parseServerGroupListFilters(r)
	if err != nil {
		t.Fatalf("parse filters: %v", err)
	}
	if len(got.ServerGroupIDs) != 2 || len(got.Names) != 2 || len(got.Tags) != 2 || len(got.SourceTypes) != 2 {
		t.Fatalf("unexpected list filters: %+v", got)
	}
	if !got.ActiveSet || got.Active || !got.Pagination.Enabled || got.Pagination.Limit != 10 {
		t.Fatalf("unexpected boolean or pagination: %+v", got)
	}
}

func TestParseCombinedPersistentServerFilters(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/v0/persistent-servers?persistent_server_id="+testUUID1+
			"&name=hub&type=PROXY&tags=public&active=true&source_type=image"+
			"&blueprint_id="+testUUID2+"&serverhost_id="+testUUID1+","+testUUID2+"&limit=20&offset=2", nil)

	got, err := parsePersistentServerListFilters(r)
	if err != nil {
		t.Fatalf("parse filters: %v", err)
	}
	if len(got.PersistentServerIDs) != 1 || len(got.ServerhostIDs) != 2 || len(got.BlueprintIDs) != 1 {
		t.Fatalf("unexpected UUID filters: %+v", got)
	}
	if !got.ActiveSet || !got.Active || got.Pagination.Offset != 2 {
		t.Fatalf("unexpected boolean or pagination: %+v", got)
	}
}
