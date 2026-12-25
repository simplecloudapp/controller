package web

import (
	"bytes"
	"encoding/json"
	"reflect"
)

func decodePropertiesBytes(properties []byte) (map[string]interface{}, error) {
	decoded := make(map[string]interface{})
	if len(properties) == 0 {
		return decoded, nil
	}
	if err := json.Unmarshal(properties, &decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

func patchProperties(existing []byte, updates map[string]interface{}) ([]byte, error) {
	existingProperties := make(map[string]interface{})
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &existingProperties); err != nil {
			return nil, err
		}
	}

	mergedProperties := deepMergeProperties(existingProperties, updates)
	return json.Marshal(mergedProperties)
}

func deleteProperties(existing []byte, keys []string) ([]byte, []string, error) {
	existingProperties := make(map[string]interface{})
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &existingProperties); err != nil {
			return nil, nil, err
		}
	}

	deletedKeys := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, exists := existingProperties[key]; exists {
			delete(existingProperties, key)
			deletedKeys = append(deletedKeys, key)
		}
	}

	encoded, err := json.Marshal(existingProperties)
	if err != nil {
		return nil, nil, err
	}

	return encoded, deletedKeys, nil
}

// propertiesEqual reports whether both documents decode to the same value,
// with each number compared by its text. Two different large integers never
// compare equal. A number that jsonb stores in another spelling than Go
// prints, such as 1e21, compares as different, which only costs a write.
func propertiesEqual(storedJSON, newJSON []byte) (bool, error) {
	storedValue, err := decodeJSONKeepingNumberText(storedJSON)
	if err != nil {
		return false, err
	}
	newValue, err := decodeJSONKeepingNumberText(newJSON)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(storedValue, newValue), nil
}

func decodeJSONKeepingNumberText(document []byte) (interface{}, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}
