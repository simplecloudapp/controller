// Package pgutil converts optional values between application and PostgreSQL types.
package pgutil

import (
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// NormalizeOptionalText trims value and converts nil or blank text to SQL NULL.
func NormalizeOptionalText(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}

	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return pgtype.Text{}
	}

	return pgtype.Text{String: trimmed, Valid: true}
}

// TextPtr converts valid PostgreSQL text to a string pointer.
func TextPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}

	text := value.String
	return &text
}

// UUIDPtr converts a valid PostgreSQL UUID to its string representation.
func UUIDPtr(value pgtype.UUID) *string {
	if !value.Valid {
		return nil
	}

	id := value.String()
	return &id
}

// Int8Ptr converts a valid PostgreSQL int8 to an int64 pointer.
func Int8Ptr(value pgtype.Int8) *int64 {
	if !value.Valid {
		return nil
	}

	intValue := value.Int64
	return &intValue
}
