package web

import (
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func formatTimestamp(value time.Time) string {
	return value.UTC().Format(time.RFC3339Nano)
}

func formatTimestamptz(value pgtype.Timestamptz) string {
	if !value.Valid {
		return ""
	}
	return formatTimestamp(value.Time)
}

func timestamptzPtr(value pgtype.Timestamptz) *string {
	if !value.Valid {
		return nil
	}
	formatted := formatTimestamptz(value)
	return &formatted
}
