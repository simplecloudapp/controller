package web

import (
	"errors"
	"testing"

	"controller-v2/internal/audit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeAuditObject(t *testing.T) {
	tests := []struct {
		name   string
		stored string
		want   map[string]any
	}{
		{name: "missing", stored: "", want: map[string]any{}},
		{name: "null", stored: "null", want: map[string]any{}},
		{name: "empty", stored: "{}", want: map[string]any{}},
		{name: "values", stored: `{"motd":"hi","open":true}`, want: map[string]any{"motd": "hi", "open": true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := decodeAuditObject([]byte(test.stored))

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestDecodeAuditObjectRejectsUnreadableJSONWithoutQuotingIt(t *testing.T) {
	for _, stored := range []string{`{"token":"sentinel-secret"`, `["sentinel-secret"]`, `{} "sentinel-secret"`} {
		_, err := decodeAuditObject([]byte(stored))

		require.ErrorIs(t, err, errAuditObjectUnreadable, stored)
		assert.NotContains(t, err.Error(), "sentinel-secret")
	}
}

// auditTestRow is a stored row whose values are unreadable when corrupt.
type auditTestRow struct {
	name    string
	corrupt bool
}

var errAuditTestRowUnreadable = errors.New("row is unreadable")

func auditTestRowResource(row auditTestRow) audit.Resource {
	return audit.Resource{ID: "row-1", Name: row.name}
}

func auditTestRowValues(row auditTestRow) (audit.Fields, error) {
	if row.corrupt {
		return nil, errAuditTestRowUnreadable
	}
	return audit.Fields{"name": row.name}, nil
}

func TestWriteAuditDraft(t *testing.T) {
	action := audit.ActionServerGroupsUpdate
	fields := audit.FieldSpec{"name": audit.Record}
	old, renamed := auditTestRow{name: "old"}, auditTestRow{name: "new"}
	corrupt := auditTestRow{name: "corrupt", corrupt: true}
	for _, test := range []struct {
		name           string
		before, after  *auditTestRow
		wantName       string
		wantChanges    string
		wantUnreadable string
	}{
		{name: "create", after: &renamed, wantName: "new", wantChanges: `{"name": {"from": null, "to": "new"}}`},
		{name: "update", before: &old, after: &renamed, wantName: "new", wantChanges: `{"name": {"from": "old", "to": "new"}}`},
		{name: "unchanged update", before: &old, after: &old, wantName: "old"},
		{name: "delete", before: &old, wantName: "old", wantChanges: `{"name": {"from": "old", "to": null}}`},
		{
			name: "unreadable before records the new values from null", before: &corrupt, after: &renamed,
			wantName: "new", wantChanges: `{"name": {"from": null, "to": "new"}}`, wantUnreadable: "audit before values are unreadable",
		},
		{
			name: "unreadable after records no changes", before: &old, after: &corrupt,
			wantName: "corrupt", wantUnreadable: "audit after values are unreadable",
		},
		{
			name: "unreadable deleted values record no changes", before: &corrupt,
			wantName: "corrupt", wantUnreadable: "audit before values are unreadable",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			draft, unreadable := writeAuditDraft(action, fields, test.before, test.after, auditTestRowResource, auditTestRowValues)

			if test.wantUnreadable == "" {
				require.NoError(t, unreadable)
			} else {
				require.ErrorContains(t, unreadable, test.wantUnreadable)
				require.ErrorIs(t, unreadable, errAuditTestRowUnreadable)
			}
			assert.Equal(t, action, draft.Action)
			assert.Equal(t, test.wantName, draft.Resource.Name)
			requireAuditTestChanges(t, draft, test.wantChanges)
		})
	}
}

// requireAuditTestChanges requires draft to encode to want, or to no changes
// when want is empty.
func requireAuditTestChanges(t *testing.T, draft audit.Draft, want string) {
	t.Helper()
	changes, err := audit.Changes(draft.Fields, draft.Before, draft.After)
	require.NoError(t, err)
	if want == "" {
		assert.Nil(t, changes)
		return
	}
	assert.JSONEq(t, want, string(changes))
}
