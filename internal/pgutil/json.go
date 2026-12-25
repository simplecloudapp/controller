package pgutil

import (
	"encoding/json"
	"fmt"
)

// DecodeJSONObject decodes a JSON object column. An empty column decodes to
// nil.
func DecodeJSONObject(raw []byte, fieldName string) (map[string]interface{}, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("failed to decode %s: %w", fieldName, err)
	}
	return decoded, nil
}
