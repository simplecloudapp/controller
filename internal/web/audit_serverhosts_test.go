package web

import (
	"maps"
	"regexp"
	"slices"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	auditSecretsTestServerhostID = "00000000-0000-0000-0000-0000000000e5"
	// auditTestCustomURL carries credentials that must never be recorded.
	auditTestCustomURL = "https://host-user:host-sentinel-password-6d1f@files.example.com"
)

// auditTestServerhost returns a stored serverhost with a custom direct URL.
func auditTestServerhost(t *testing.T) db.Serverhost {
	t.Helper()
	return db.Serverhost{
		ID:                    mustScanUUID(t, auditSecretsTestServerhostID),
		McNetworkID:           mustScanUUID(t, auditTestNetworkID),
		HostName:              "host-a",
		MaximumMemory:         8192,
		ServerhostGatewaySlug: "slug-a",
		ServerhostAccessMode:  "CUSTOM_DIRECT",
		ServerhostCustomUrl:   pgtype.Text{String: auditTestCustomURL, Valid: true},
		InstalledJavaVersions: []int32{21},
	}
}

func TestServerhostAuditValuesMapsAPIFields(t *testing.T) {
	serverhost := auditTestServerhost(t)
	serverhost.DeactivatedAt = pgtype.Timestamptz{Time: time.Unix(1, 0), Valid: true}

	values := serverhostAuditValues(serverhost)

	require.Equal(t, audit.Fields{
		"host_name":              "host-a",
		"maximum_memory":         int32(8192),
		"serverhost_access_mode": "CUSTOM_DIRECT",
		"serverhost_custom_url":  auditTestCustomURL,
		"deactivated":            true,
	}, values)
	require.Equal(t, slices.Sorted(maps.Keys(serverhostAuditFields)), slices.Sorted(maps.Keys(values)),
		"every mapped value needs a policy, and every policy a value")
	snakeCase := regexp.MustCompile(`^[a-z_]+$`)
	for name := range serverhostAuditFields {
		require.Regexp(t, snakeCase, name)
	}
	require.Equal(t, audit.Redact, serverhostAuditFields["serverhost_custom_url"], "only the policy keeps the URL out of events")

	serverhost.ServerhostCustomUrl = pgtype.Text{}
	require.NotContains(t, serverhostAuditValues(serverhost), "serverhost_custom_url", "an absent URL compares as null")
}

func TestServerhostWriteAuditDraft(t *testing.T) {
	before := auditTestServerhost(t)
	renamed := before
	renamed.HostName = "host-b"
	renamed.MaximumMemory = 16384
	newURL := before
	newURL.ServerhostCustomUrl = pgtype.Text{String: "https://host-user:rotated-host-sentinel@files.example.com", Valid: true}
	managed := before
	managed.ServerhostAccessMode = "MANAGED_GATEWAY"
	managed.ServerhostCustomUrl = pgtype.Text{}
	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.Serverhost
		wantAction    audit.Action
		wantName      string
		wantChanges   string
	}{
		{
			name: "update records changed fields", action: audit.ActionServerhostsUpdate, before: &before, after: &renamed,
			wantAction: "serverhosts.update", wantName: "host-b",
			wantChanges: `{"host_name": {"from": "host-a", "to": "host-b"}, "maximum_memory": {"from": 8192, "to": 16384}}`,
		},
		{
			name: "a new custom URL records only that it changed", action: audit.ActionServerhostsUpdate, before: &before, after: &newURL,
			wantAction: "serverhosts.update", wantName: "host-a",
			wantChanges: `{"serverhost_custom_url": {"changed": true}}`,
		},
		{
			name: "switching to the managed gateway removes the URL", action: audit.ActionServerhostsUpdate, before: &before, after: &managed,
			wantAction: "serverhosts.update", wantName: "host-a",
			wantChanges: `{"serverhost_access_mode": {"from": "CUSTOM_DIRECT", "to": "MANAGED_GATEWAY"}, "serverhost_custom_url": {"changed": true}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			event, err := audit.NewEvent(auditTestActor, serverhostWriteAuditDraft(test.action, test.before, test.after))

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: auditSecretsTestServerhostID, Name: test.wantName}, event.Resource)
			require.JSONEq(t, test.wantChanges, string(event.Changes))
			requireNoneOf(t, string(event.Changes), auditTestCustomURL, "host-sentinel", "files.example.com")
		})
	}
}
