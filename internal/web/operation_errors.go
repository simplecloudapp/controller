package web

import (
	"errors"
	"net/http"
)

type operationErrorKind int

const (
	operationErrorInvalid operationErrorKind = iota
	operationErrorNotFound
	operationErrorConflict
	operationErrorInternal
)

type operationError struct {
	kind    operationErrorKind
	message string
	cause   error
}

func (e *operationError) Error() string {
	if e.cause != nil {
		return e.message + ": " + e.cause.Error()
	}
	return e.message
}

func (e *operationError) Unwrap() error {
	return e.cause
}

func invalidOperationError(message string) error {
	return &operationError{kind: operationErrorInvalid, message: message}
}

func notFoundOperationError(message string) error {
	return &operationError{kind: operationErrorNotFound, message: message}
}

func conflictOperationError(message string) error {
	return &operationError{kind: operationErrorConflict, message: message}
}

func internalOperationError(cause error, message string) error {
	return &operationError{kind: operationErrorInternal, message: message, cause: cause}
}

func scopedLookupOperationError(err error, notFoundMessage, internalErrorMessage string) error {
	if isNoRows(err) {
		return notFoundOperationError(notFoundMessage)
	}
	return internalOperationError(err, internalErrorMessage)
}

func (s *HTTPNetworkScopedRequest) respondWithOperationError(w http.ResponseWriter, err error) bool {
	var opErr *operationError
	if !errors.As(err, &opErr) {
		return false
	}

	switch opErr.kind {
	case operationErrorInvalid:
		respondWithError(w, http.StatusBadRequest, opErr.message)
	case operationErrorNotFound:
		respondWithError(w, http.StatusNotFound, opErr.message)
	case operationErrorConflict:
		respondWithError(w, http.StatusConflict, opErr.message)
	case operationErrorInternal:
		cause := opErr.cause
		if cause == nil {
			cause = opErr
		}
		respondWithInternalError(w, cause, opErr.message)
	default:
		return false
	}

	return true
}
