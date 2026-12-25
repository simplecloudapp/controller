//go:build integration

package web

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func decodePersistedJSON(t *testing.T, value []byte, field string) any {
	t.Helper()

	var decoded any
	require.NoError(t, json.Unmarshal(value, &decoded), "decode persisted %s", field)
	return decoded
}

func persistedUUIDString(value pgtype.UUID) *string {
	if !value.Valid {
		return nil
	}
	decoded := uuid.UUID(value.Bytes).String()
	return &decoded
}

func persistedTextString(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func contractString(value string) *string {
	return &value
}
