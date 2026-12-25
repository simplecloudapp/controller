package web

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestConvertServerhostToSummaryFormatsTimestampsAsRFC3339(t *testing.T) {
	location := time.FixedZone("CEST", 2*60*60)
	keepAlive := pgtype.Timestamptz{
		Time:  time.Date(2026, 5, 28, 22, 31, 43, 236348000, location),
		Valid: true,
	}
	createdAt := pgtype.Timestamptz{
		Time:  time.Date(2026, 5, 27, 22, 46, 17, 321915000, location),
		Valid: true,
	}
	updatedAt := pgtype.Timestamptz{
		Time:  time.Date(2026, 5, 28, 22, 31, 43, 236348000, location),
		Valid: true,
	}
	startedAt := pgtype.Timestamptz{
		Time:  time.Date(2026, 5, 28, 17, 21, 18, 162000000, location),
		Valid: true,
	}

	summary := (&HTTPNetworkScopedRequest{}).convertServerhostToSummary(db.Serverhost{
		HostName:                "host-1",
		MaximumMemory:           2048,
		LastKeepAlive:           keepAlive,
		CreatedAt:               createdAt,
		UpdatedAt:               updatedAt,
		StartedAt:               startedAt,
		ServerhostGatewaySlug:   "932d06f360b8441f8f43f3866b22703c",
		ServerhostAccessMode:    "MANAGED_GATEWAY",
		TotalMemoryBytes:        pgtype.Int8{Int64: 34_359_738_368, Valid: true},
		TotalDiskSpaceBytes:     pgtype.Int8{Int64: 1_000_204_886_016, Valid: true},
		AvailableDiskSpaceBytes: pgtype.Int8{Int64: 750_153_664_512, Valid: true},
		OperatingSystem:         pgtype.Text{String: "Linux", Valid: true},
		OperatingSystemVersion:  pgtype.Text{String: "6.8.0-40-generic", Valid: true},
		Architecture:            pgtype.Text{String: "amd64", Valid: true},
	})

	if summary.LastKeepAlive != "2026-05-28T20:31:43.236348Z" {
		t.Fatalf("LastKeepAlive = %q", summary.LastKeepAlive)
	}
	if summary.CreatedAt != "2026-05-27T20:46:17.321915Z" {
		t.Fatalf("CreatedAt = %q", summary.CreatedAt)
	}
	if summary.UpdatedAt != "2026-05-28T20:31:43.236348Z" {
		t.Fatalf("UpdatedAt = %q", summary.UpdatedAt)
	}
	if summary.StartedAt == nil || *summary.StartedAt != "2026-05-28T15:21:18.162Z" {
		t.Fatalf("StartedAt = %v", summary.StartedAt)
	}
	if summary.TotalMemoryBytes == nil || *summary.TotalMemoryBytes != 34_359_738_368 {
		t.Fatalf("TotalMemoryBytes = %v", summary.TotalMemoryBytes)
	}
	if summary.TotalDiskSpaceBytes == nil || *summary.TotalDiskSpaceBytes != 1_000_204_886_016 {
		t.Fatalf("TotalDiskSpaceBytes = %v", summary.TotalDiskSpaceBytes)
	}
	if summary.AvailableDiskSpaceBytes == nil || *summary.AvailableDiskSpaceBytes != 750_153_664_512 {
		t.Fatalf("AvailableDiskSpaceBytes = %v", summary.AvailableDiskSpaceBytes)
	}
	if summary.OperatingSystem == nil || *summary.OperatingSystem != "Linux" {
		t.Fatalf("OperatingSystem = %v", summary.OperatingSystem)
	}
	if summary.OperatingSystemVersion == nil || *summary.OperatingSystemVersion != "6.8.0-40-generic" {
		t.Fatalf("OperatingSystemVersion = %v", summary.OperatingSystemVersion)
	}
	if summary.Architecture == nil || *summary.Architecture != "amd64" {
		t.Fatalf("Architecture = %v", summary.Architecture)
	}
}

func TestTimestamptzPtrReturnsNilForInvalidValue(t *testing.T) {
	if got := timestamptzPtr(pgtype.Timestamptz{}); got != nil {
		t.Fatalf("timestamptzPtr() = %q, want nil", *got)
	}
}

func TestServerhostDeactivationMessages(t *testing.T) {
	tests := []struct {
		name        string
		deactivated bool
		want        deactivationMessages
	}{
		{
			name:        "deactivate",
			deactivated: true,
			want: deactivationMessages{
				errorEvent:    "deactivate_serverhost_failed",
				errorResponse: "Failed to deactivate serverhost",
				success:       "Serverhost deactivated successfully",
			},
		},
		{
			name: "reactivate",
			want: deactivationMessages{
				errorEvent:    "reactivate_serverhost_failed",
				errorResponse: "Failed to reactivate serverhost",
				success:       "Serverhost reactivated successfully",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := serverhostDeactivationMessages(test.deactivated); got != test.want {
				t.Fatalf("serverhostDeactivationMessages(%t) = %#v, want %#v", test.deactivated, got, test.want)
			}
		})
	}
}

func TestFilterServerhostsByActivePreservesQuerySemantics(t *testing.T) {
	serverhosts := []db.Serverhost{
		{HostName: "active"},
		{HostName: "deactivated", DeactivatedAt: pgtype.Timestamptz{Valid: true}},
	}
	tests := []struct {
		name         string
		activeFilter string
		wantHosts    []string
	}{
		{name: "true leaves active query result unchanged", activeFilter: "true", wantHosts: []string{"active", "deactivated"}},
		{name: "false keeps only deactivated hosts", activeFilter: "false", wantHosts: []string{"deactivated"}},
		{name: "empty leaves all-host query result unchanged", wantHosts: []string{"active", "deactivated"}},
		{name: "unknown leaves all-host query result unchanged", activeFilter: "TRUE", wantHosts: []string{"active", "deactivated"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := filterServerhostsByActive(serverhosts, test.activeFilter)
			if len(got) != len(test.wantHosts) {
				t.Fatalf("filterServerhostsByActive() returned %d hosts, want %d", len(got), len(test.wantHosts))
			}
			for i, wantHost := range test.wantHosts {
				if got[i].HostName != wantHost {
					t.Errorf("host %d = %q, want %q", i, got[i].HostName, wantHost)
				}
			}
		})
	}
}

func TestValidateUpdateServerhostRequestPreservesValidationOrder(t *testing.T) {
	tests := []struct {
		name string
		req  models.UpdateServerhostRequest
		want string
	}{
		{
			name: "host name is checked first",
			req:  models.UpdateServerhostRequest{MaximumMemory: 0},
			want: "Host name is required",
		},
		{
			name: "maximum memory is checked second",
			req:  models.UpdateServerhostRequest{HostName: "host-1"},
			want: "Maximum memory must be greater than 0",
		},
		{
			name: "valid request",
			req:  models.UpdateServerhostRequest{HostName: "host-1", MaximumMemory: 1024},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := validateUpdateServerhostRequest(test.req); got != test.want {
				t.Fatalf("validateUpdateServerhostRequest() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPrepareServerhostUpdatePreservesExistingAccessConfiguration(t *testing.T) {
	existingURL := "https://host.example.test"
	params, validationError := prepareServerhostUpdate(
		pgtype.UUID{},
		models.UpdateServerhostRequest{
			HostName:      "renamed-host",
			MaximumMemory: 4096,
		},
		db.Serverhost{
			ServerhostAccessMode: "CUSTOM_DIRECT",
			ServerhostCustomUrl:  pgtype.Text{String: existingURL, Valid: true},
		},
	)

	if validationError != "" {
		t.Fatalf("prepareServerhostUpdate() validation error = %q", validationError)
	}
	if params.ServerhostAccessMode != "CUSTOM_DIRECT" {
		t.Errorf("ServerhostAccessMode = %q, want CUSTOM_DIRECT", params.ServerhostAccessMode)
	}
	if params.ServerhostCustomUrl != existingURL {
		t.Errorf("ServerhostCustomUrl = %q, want %q", params.ServerhostCustomUrl, existingURL)
	}
}

func TestValidateServerhostCustomURL(t *testing.T) {
	stringPointer := func(value string) *string {
		return &value
	}
	tests := []struct {
		name       string
		accessMode string
		rawURL     *string
		wantURL    string
		wantError  string
	}{
		{
			name:       "managed gateway clears URL",
			accessMode: "MANAGED_GATEWAY",
		},
		{
			name:       "invalid access mode",
			accessMode: "custom_direct",
			wantError:  "Invalid serverhost access mode",
		},
		{
			name:       "custom direct URL required",
			accessMode: "CUSTOM_DIRECT",
			wantError:  "Custom direct URL is required",
		},
		{
			name:       "custom direct URL invalid without host",
			accessMode: "CUSTOM_DIRECT",
			rawURL:     stringPointer("https:///path"),
			wantError:  "Custom direct URL is invalid",
		},
		{
			name:       "public HTTP rejected",
			accessMode: "CUSTOM_DIRECT",
			rawURL:     stringPointer("http://host.example.test"),
			wantError:  "Custom direct URL must use https, except localhost for development",
		},
		{
			name:       "localhost HTTP accepted and normalized",
			accessMode: "CUSTOM_DIRECT",
			rawURL:     stringPointer("  http://localhost:8080/  "),
			wantURL:    "http://localhost:8080",
		},
		{
			name:       "HTTPS accepted and normalized",
			accessMode: "CUSTOM_DIRECT",
			rawURL:     stringPointer(" https://host.example.test/path/// "),
			wantURL:    "https://host.example.test/path",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotURL, gotError := validateServerhostCustomURL(test.accessMode, test.rawURL)
			if gotURL != test.wantURL {
				t.Errorf("validateServerhostCustomURL() URL = %q, want %q", gotURL, test.wantURL)
			}
			if gotError != test.wantError {
				t.Errorf("validateServerhostCustomURL() error = %q, want %q", gotError, test.wantError)
			}
		})
	}
}
