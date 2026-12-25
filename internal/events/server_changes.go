package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"controller-v2/internal/db"
	"go.uber.org/zap"
)

type fieldChange struct {
	Before any `json:"before"`
	After  any `json:"after"`
}

// ServerChangeLogFields describes committed server changes for publication and HTTP logs.
// Property values are free-form and can hold secrets, so the logs name the
// changed properties and never carry their values.
func ServerChangeLogFields(before, after *db.Server) []zap.Field {
	if before == nil || after == nil {
		return []zap.Field{
			zap.Any("changes", map[string]fieldChange{}),
			zap.String("changes_error", "server comparison requires before and after records"),
		}
	}
	changes := changedServerFields(before, after)
	fields := []zap.Field{zap.Any("changes", changes)}
	propertyKeys, err := changedPropertyKeys(before.Properties, after.Properties)
	if err != nil {
		return append(fields, zap.String("changes_error", err.Error()))
	}
	return append(fields,
		zap.Strings("changed_property_keys", propertyKeys),
		zap.Bool("changed", len(changes) > 0 || len(propertyKeys) > 0),
	)
}

// Compare the request's initial read with the committed update, excluding
// timestamps and runtime observations.
func changedServerFields(before, after *db.Server) map[string]fieldChange {
	changes := make(map[string]fieldChange)
	if before.State != after.State {
		changes["state"] = fieldChange{before.State, after.State}
	}
	if before.MinMemory != after.MinMemory {
		changes["min_memory"] = fieldChange{before.MinMemory, after.MinMemory}
	}
	if before.MaxMemory != after.MaxMemory {
		changes["max_memory"] = fieldChange{before.MaxMemory, after.MaxMemory}
	}
	if before.MaxPlayers != after.MaxPlayers {
		changes["max_players"] = fieldChange{before.MaxPlayers, after.MaxPlayers}
	}
	return changes
}

// Top-level keys only: a change inside a nested object names its top-level key.
func changedPropertyKeys(before, after []byte) ([]string, error) {
	old, oldErr := decodeChangeProperties(before)
	next, nextErr := decodeChangeProperties(after)
	var decodeErrors []error
	if oldErr != nil {
		decodeErrors = append(decodeErrors, fmt.Errorf("before properties: %w", oldErr))
	}
	if nextErr != nil {
		decodeErrors = append(decodeErrors, fmt.Errorf("after properties: %w", nextErr))
	}
	if err := errors.Join(decodeErrors...); err != nil {
		return nil, err
	}
	keys := []string{}
	for key, value := range old {
		if updated, exists := next[key]; !exists || !reflect.DeepEqual(value, updated) {
			keys = append(keys, key)
		}
	}
	for key := range next {
		if _, exists := old[key]; !exists {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

func decodeChangeProperties(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	// Validate the entire value so trailing data cannot be silently ignored.
	if !json.Valid(raw) {
		return nil, errors.New("invalid JSON")
	}
	var properties map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&properties); err != nil {
		return nil, errors.New("expected a JSON object or null")
	}
	return properties, nil
}
