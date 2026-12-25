package web

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsUniqueViolation(t *testing.T) {
	if !isUniqueViolation(&pgconn.PgError{Code: uniqueViolationCode}) {
		t.Fatal("expected unique violation code to be detected")
	}

	if isUniqueViolation(&pgconn.PgError{Code: "23503"}) {
		t.Fatal("expected non-unique pg error code to return false")
	}

	if isUniqueViolation(errors.New("duplicate key value violates unique constraint")) {
		t.Fatal("expected plain string error to return false")
	}
}
