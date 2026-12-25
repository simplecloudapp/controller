package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// MaxChangesBytes caps an event's encoded changes. Larger change sets record
// only the names of the changed fields.
const MaxChangesBytes = 8 << 10

// Fields holds a resource's field values keyed by field name. Values must be
// JSON-encodable; two values are equal when their JSON encodings are equal.
type Fields map[string]any

// FieldPolicy says how a changed field is recorded.
type FieldPolicy uint8

const (
	_ FieldPolicy = iota
	// Record stores the field's old and new values.
	Record
	// Redact stores only that the field changed, never its values. Use it for
	// secrets, environment variable values, password hashes, plugin sources and
	// URLs, blueprint runtime options, console commands, and similar.
	Redact
)

// FieldSpec is an action's allowlist: the fields it may record and how. Any
// policy other than Record is treated as Redact.
//
// Name a field recorded as the API shows it by its JSON path in the
// resource's API, with a dot for each nested object: "scaling.max_servers",
// not "maxServers" or the Go field name. A value recorded in another shape
// gets its own snake_case name, such as "deactivated" for "deactivated_at".
// The names appear as-is in the audit log API. A name must not start with
// "_", which marks the change set itself, as in "_truncated".
type FieldSpec map[string]FieldPolicy

// valueChange is a recorded field's old and new value. A field absent from
// Before or After is null on that side.
type valueChange struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

// redactedChange marks a redacted field that changed.
type redactedChange struct {
	Changed bool `json:"changed"`
}

// truncatedChanges replaces a change set over MaxChangesBytes. Fields is
// omitted when even the list of names would exceed the cap.
type truncatedChanges struct {
	Truncated bool     `json:"_truncated"`
	Fields    []string `json:"fields,omitempty"`
}

// Changes encodes the fields in spec whose values differ between before and
// after as {"field": {"from": old, "to": new}}, or {"field": {"changed": true}}
// for redacted fields. Fields outside spec are ignored. It returns nil when no
// field in spec changed. When the encoding exceeds MaxChangesBytes it returns
// {"_truncated": true, "fields": [names]}, or just {"_truncated": true} if the
// names alone would exceed it.
func Changes(spec FieldSpec, before, after Fields) (json.RawMessage, error) {
	names := make([]string, 0, len(spec))
	for name := range spec {
		if strings.HasPrefix(name, "_") {
			return nil, fmt.Errorf("audit field %q: names starting with _ are for markers such as _truncated", name)
		}
		names = append(names, name)
	}
	slices.Sort(names)

	changes := make(map[string]any)
	var changed []string
	for _, name := range names {
		from, err := encodeField(name, before)
		if err != nil {
			return nil, err
		}
		to, err := encodeField(name, after)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(from, to) {
			continue
		}
		changed = append(changed, name)
		if spec[name] == Record {
			changes[name] = valueChange{From: from, To: to}
		} else {
			changes[name] = redactedChange{Changed: true}
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}

	encoded, err := json.Marshal(changes)
	if err != nil {
		return nil, fmt.Errorf("encode audit changes: %w", err)
	}
	if len(encoded) <= MaxChangesBytes {
		return encoded, nil
	}
	encoded, err = json.Marshal(truncatedChanges{Truncated: true, Fields: changed})
	if err != nil {
		return nil, fmt.Errorf("encode truncated audit changes: %w", err)
	}
	if len(encoded) <= MaxChangesBytes {
		return encoded, nil
	}
	return json.Marshal(truncatedChanges{Truncated: true})
}

// encodeField returns the JSON encoding of fields[name], or null when absent.
// Errors name the field and the value's type but never the value, which may be
// a redacted secret.
func encodeField(name string, fields Fields) (json.RawMessage, error) {
	value, ok := fields[name]
	if !ok {
		return json.RawMessage("null"), nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode audit field %q: value of type %T is not JSON-encodable", name, value)
	}
	return encoded, nil
}
