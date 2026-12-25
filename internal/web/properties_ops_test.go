package web

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPropertiesEqual(t *testing.T) {
	for _, test := range []struct {
		name       string
		storedJSON string
		newJSON    string
		want       bool
	}{
		{name: "same document", storedJSON: `{"a": 1}`, newJSON: `{"a": 1}`, want: true},
		{name: "key order and whitespace", storedJSON: `{"a": 1, "b": "x"}`, newJSON: `{"b":"x","a":1}`, want: true},
		{name: "nested objects", storedJSON: `{"outer": {"a": 1, "b": [true, null]}}`, newJSON: `{"outer":{"b":[true,null],"a":1}}`, want: true},
		{name: "array order", storedJSON: `{"list": [1, 2]}`, newJSON: `{"list": [2, 1]}`, want: false},
		{name: "differing value", storedJSON: `{"a": "x"}`, newJSON: `{"a": "y"}`, want: false},
		{name: "added key", storedJSON: `{"a": 1}`, newJSON: `{"a": 1, "b": 1}`, want: false},
		{name: "different large integers", storedJSON: `{"id": 9007199254740993}`, newJSON: `{"id": 9007199254740992}`, want: false},
		{name: "null and empty object", storedJSON: `{}`, newJSON: `null`, want: false},
		{name: "integer and decimal spelling", storedJSON: `{"a": 1}`, newJSON: `{"a": 1.0}`, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			equal, err := propertiesEqual([]byte(test.storedJSON), []byte(test.newJSON))

			require.NoError(t, err)
			require.Equal(t, test.want, equal)
		})
	}
}
