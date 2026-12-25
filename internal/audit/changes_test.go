package audit

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChangesRecordsOnlyAllowlistedFieldsThatChanged(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"max_servers": Record, "min_servers": Record, "memory": Record}
	before := Fields{"max_servers": 2, "min_servers": 1, "memory": 1024, "image": "old", "internal": "x"}
	after := Fields{"max_servers": 4, "min_servers": 1, "memory": 1024, "image": "new", "internal": "y"}

	changes, err := Changes(spec, before, after)

	require.NoError(t, err)
	require.JSONEq(t, `{"max_servers": {"from": 2, "to": 4}}`, string(changes))
}

func TestChangesTreatsAbsentFieldsAsNull(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"name": Record, "tags": Record}

	created, err := Changes(spec, nil, Fields{"name": "lobby", "tags": []string{"a"}})
	require.NoError(t, err)
	require.JSONEq(t, `{"name": {"from": null, "to": "lobby"}, "tags": {"from": null, "to": ["a"]}}`, string(created))

	deleted, err := Changes(spec, Fields{"name": "lobby"}, nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"name": {"from": "lobby", "to": null}}`, string(deleted))

	explicitNull, err := Changes(spec, Fields{"name": nil}, Fields{})
	require.NoError(t, err)
	require.Nil(t, explicitNull, "an explicit nil equals an absent field")
}

func TestChangesComparesValuesByTheirJSONEncoding(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"memory": Record, "properties": Record, "limit": Record}
	limit := 5
	before := Fields{"memory": int32(1024), "properties": map[string]any{"a": 1, "b": 2}, "limit": &limit}
	after := Fields{"memory": int64(1024), "properties": map[string]any{"b": 2, "a": 1}, "limit": 5}

	changes, err := Changes(spec, before, after)

	require.NoError(t, err)
	require.Nil(t, changes, "differently typed but equally encoded values are unchanged")
}

func TestChangesRedactsValuesOfRedactedFields(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"value": Redact, "command": Redact, "url": Redact, "key": Record}
	before := Fields{"value": "old-secret", "command": "op alice", "url": "https://a.example/p.jar", "key": "DB_PASSWORD"}
	after := Fields{"value": "new-secret", "command": "op alice", "url": "https://b.example/p.jar", "key": "DB_PASSWORD"}

	changes, err := Changes(spec, before, after)

	require.NoError(t, err)
	require.JSONEq(t, `{"value": {"changed": true}, "url": {"changed": true}}`, string(changes))
	for _, secret := range []string{"old-secret", "new-secret", "a.example", "b.example", "op alice"} {
		require.NotContains(t, string(changes), secret)
	}
}

func TestChangesTreatsUnknownPoliciesAsRedacted(t *testing.T) {
	t.Parallel()

	changes, err := Changes(FieldSpec{"token": FieldPolicy(0), "hash": FieldPolicy(99)},
		Fields{"token": "a", "hash": "x"}, Fields{"token": "b", "hash": "y"})

	require.NoError(t, err)
	require.JSONEq(t, `{"hash": {"changed": true}, "token": {"changed": true}}`, string(changes))
}

func TestChangesReturnsNilWithoutRecordableChanges(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name          string
		spec          FieldSpec
		before, after Fields
	}{
		{name: "no spec", before: Fields{"a": 1}, after: Fields{"a": 2}},
		{name: "nothing changed", spec: FieldSpec{"a": Record}, before: Fields{"a": 1}, after: Fields{"a": 1}},
		{name: "only unlisted fields changed", spec: FieldSpec{"a": Record}, before: Fields{"b": 1}, after: Fields{"b": 2}},
		{name: "no values", spec: FieldSpec{"a": Record, "b": Redact}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			changes, err := Changes(test.spec, test.before, test.after)

			require.NoError(t, err)
			require.Nil(t, changes)
		})
	}
}

func TestChangesOverTheCapRecordOnlyChangedFieldNames(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"motd": Record, "secret": Redact, "same": Record}
	before := Fields{"motd": "short", "secret": "a", "same": "x"}
	after := Fields{"motd": strings.Repeat("m", MaxChangesBytes), "secret": "b", "same": "x"}

	changes, err := Changes(spec, before, after)

	require.NoError(t, err)
	require.LessOrEqual(t, len(changes), MaxChangesBytes)
	require.JSONEq(t, `{"_truncated": true, "fields": ["motd", "secret"]}`, string(changes))
}

func TestChangesAtTheCapAreKept(t *testing.T) {
	t.Parallel()

	envelope := len(`{"f":{"from":null,"to":""}}`)
	exact := Fields{"f": strings.Repeat("x", MaxChangesBytes-envelope)}
	over := Fields{"f": strings.Repeat("x", MaxChangesBytes-envelope+1)}

	kept, err := Changes(FieldSpec{"f": Record}, nil, exact)
	require.NoError(t, err)
	require.Len(t, kept, MaxChangesBytes)
	require.NotContains(t, string(kept), "_truncated")

	truncated, err := Changes(FieldSpec{"f": Record}, nil, over)
	require.NoError(t, err)
	require.JSONEq(t, `{"_truncated": true, "fields": ["f"]}`, string(truncated))
}

// A truncated change set is {"_truncated": true, ...} in the object that
// otherwise maps field names to changes, so no field name may look like a
// marker, whether or not it changed.
func TestChangesRefusesAFieldNameThatLooksLikeAMarker(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{"max_servers": Record, "_truncated": Record}
	unchanged := Fields{"max_servers": 2}

	_, err := Changes(spec, unchanged, unchanged)

	require.ErrorContains(t, err, `"_truncated"`)
}

func TestChangesErrorNamesTheFieldButNotTheValue(t *testing.T) {
	t.Parallel()

	_, err := Changes(FieldSpec{"value": Redact}, Fields{"value": "x"}, Fields{"value": func() string { return "secret" }})

	require.Error(t, err)
	require.Contains(t, err.Error(), `"value"`)
	require.NotContains(t, err.Error(), "secret")
}

func TestChangesOutputIsValidJSONObject(t *testing.T) {
	t.Parallel()

	changes, err := Changes(FieldSpec{"a": Record, "b": Redact}, Fields{"a": "<x>"}, Fields{"a": "&y", "b": 1})

	require.NoError(t, err)
	var decoded map[string]map[string]any
	require.NoError(t, json.Unmarshal(changes, &decoded))
	require.Equal(t, map[string]any{"from": "<x>", "to": "&y"}, decoded["a"])
	require.Equal(t, map[string]any{"changed": true}, decoded["b"])
}

func TestChangesTruncationStaysWithinTheCapForManyLongFieldNames(t *testing.T) {
	t.Parallel()

	spec := FieldSpec{}
	before, after := Fields{}, Fields{}
	for i := range 100 {
		name := fmt.Sprintf("%03d_%s", i, strings.Repeat("f", 200))
		spec[name] = Redact
		before[name] = "a"
		after[name] = "b"
	}

	changes, err := Changes(spec, before, after)

	require.NoError(t, err)
	require.LessOrEqual(t, len(changes), MaxChangesBytes)
	require.JSONEq(t, `{"_truncated": true}`, string(changes))
}
