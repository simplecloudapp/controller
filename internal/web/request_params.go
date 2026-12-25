package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

func getRequiredQueryParam(
	w http.ResponseWriter,
	r *http.Request,
	paramName string,
) (string, bool) {
	value := strings.TrimSpace(r.URL.Query().Get(paramName))
	if value == "" {
		respondWithError(w, http.StatusBadRequest, fmt.Sprintf("%s is required", paramName))
		return "", false
	}
	return value, true
}

func getCSVQueryParam(query url.Values, key string) []string {
	return splitCSVValues(query.Get(key))
}

func splitCSVValues(param string) []string {
	if strings.TrimSpace(param) == "" {
		return nil
	}

	var result []string
	for _, value := range strings.Split(param, ",") {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}

	return result
}

func getRequiredValidatedQueryParam(
	w http.ResponseWriter,
	r *http.Request,
	paramName string,
	validator func(string) bool,
	invalidMessage string,
) (string, bool) {
	value, ok := getRequiredQueryParam(w, r, paramName)
	if !ok {
		return "", false
	}

	if validator != nil && !validator(value) {
		if strings.TrimSpace(invalidMessage) == "" {
			invalidMessage = fmt.Sprintf("%s is invalid", paramName)
		}
		respondWithError(w, http.StatusBadRequest, invalidMessage)
		return "", false
	}

	return value, true
}

type paginationParseMode int

const (
	paginationParseClamp paginationParseMode = iota
	paginationParseStrict
)

type paginationConfig struct {
	DefaultLimit int32
	MaxLimit     int32
	Mode         paginationParseMode
}

func parsePagination(
	w http.ResponseWriter,
	r *http.Request,
	cfg paginationConfig,
) (int32, int32, bool) {
	limit, err := parsePaginationLimit(r.URL.Query().Get("limit"), cfg)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return 0, 0, false
	}

	offset, err := parsePaginationOffset(r.URL.Query().Get("offset"))
	if err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return 0, 0, false
	}

	return limit, offset, true
}

func parsePaginationLimit(rawLimit string, cfg paginationConfig) (int32, error) {
	trimmed := strings.TrimSpace(rawLimit)
	if trimmed == "" {
		return cfg.DefaultLimit, nil
	}

	parsed, err := strconv.ParseInt(trimmed, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}

	limit := int32(parsed)
	if cfg.Mode == paginationParseClamp {
		return clampLimit(limit, cfg), nil
	}
	if limit < 1 {
		return 0, fmt.Errorf("limit must be at least 1")
	}
	if limit > cfg.MaxLimit {
		return cfg.MaxLimit, nil
	}
	return limit, nil
}

func parsePaginationOffset(rawOffset string) (int32, error) {
	trimmed := strings.TrimSpace(rawOffset)
	if trimmed == "" {
		return 0, nil
	}

	parsed, err := strconv.ParseInt(trimmed, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("offset must be an integer")
	}
	if parsed < 0 {
		return 0, fmt.Errorf("offset must be non-negative")
	}
	return int32(parsed), nil
}

func clampLimit(limit int32, cfg paginationConfig) int32 {
	if limit <= 0 {
		return cfg.DefaultLimit
	}
	if limit > cfg.MaxLimit {
		return cfg.MaxLimit
	}
	return limit
}

func parseUUIDStringList(rawIDs []string) ([]pgtype.UUID, error) {
	parsedIDs := make([]pgtype.UUID, 0, len(rawIDs))
	for _, id := range rawIDs {
		parsedID, err := parseUUID(id)
		if err != nil {
			return nil, fmt.Errorf("invalid scoped UUID %q: %w", id, err)
		}
		parsedIDs = append(parsedIDs, parsedID)
	}
	return parsedIDs, nil
}
