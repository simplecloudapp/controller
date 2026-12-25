package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

const maxListPageLimit int32 = 500

type listPagination struct {
	Enabled bool
	Limit   int32
	Offset  int32
}

type serverListFilters struct {
	ServerIDs           []pgtype.UUID
	ServerGroupIDs      []pgtype.UUID
	PersistentServerIDs []pgtype.UUID
	ServerhostIDs       []pgtype.UUID
	States              []string
	NumericalIDs        []int32
	Names               []string
	Types               []string
	Tags                []string
	SortBy              string
	SortOrder           string
	Pagination          listPagination
}

type serverGroupListFilters struct {
	ServerGroupIDs []pgtype.UUID
	Names          []string
	Types          []string
	Tags           []string
	Active         bool
	ActiveSet      bool
	SourceTypes    []string
	BlueprintIDs   []pgtype.UUID
	Pagination     listPagination
}

type persistentServerListFilters struct {
	PersistentServerIDs []pgtype.UUID
	Names               []string
	Types               []string
	Tags                []string
	Active              bool
	ActiveSet           bool
	SourceTypes         []string
	BlueprintIDs        []pgtype.UUID
	ServerhostIDs       []pgtype.UUID
	Pagination          listPagination
}

func parseServerListFilters(r *http.Request) (serverListFilters, error) {
	query := r.URL.Query()
	serverIDs, err := parseUUIDListFilter(query, "server_id")
	if err != nil {
		return serverListFilters{}, err
	}
	serverGroupIDs, err := parseUUIDListFilter(query, "server_group_id")
	if err != nil {
		return serverListFilters{}, err
	}
	persistentServerIDs, err := parseUUIDListFilter(query, "persistent_server_id")
	if err != nil {
		return serverListFilters{}, err
	}
	serverhostIDs, err := parseUUIDListFilter(query, "serverhost_id")
	if err != nil {
		return serverListFilters{}, err
	}
	states, err := parseValidatedListFilter(query, "state", util.IsValidServerState)
	if err != nil {
		return serverListFilters{}, err
	}
	types, err := parseValidatedListFilter(query, "type", util.IsValidServerType)
	if err != nil {
		return serverListFilters{}, err
	}
	numericalIDs, err := parseInt32ListFilter(query, "numerical_id")
	if err != nil {
		return serverListFilters{}, err
	}
	sortBy, sortOrder, err := parseServerSorting(query)
	if err != nil {
		return serverListFilters{}, err
	}
	pagination, err := parseOptionalListPagination(query)
	if err != nil {
		return serverListFilters{}, err
	}

	return serverListFilters{
		ServerIDs:           serverIDs,
		ServerGroupIDs:      serverGroupIDs,
		PersistentServerIDs: persistentServerIDs,
		ServerhostIDs:       serverhostIDs,
		States:              states,
		NumericalIDs:        numericalIDs,
		Names:               getCSVQueryParam(query, "name"),
		Types:               types,
		Tags:                getCSVQueryParam(query, "tags"),
		SortBy:              sortBy,
		SortOrder:           sortOrder,
		Pagination:          pagination,
	}, nil
}

func parseServerGroupListFilters(r *http.Request) (serverGroupListFilters, error) {
	query := r.URL.Query()
	ids, err := parseUUIDListFilter(query, "server_group_id")
	if err != nil {
		return serverGroupListFilters{}, err
	}
	types, err := parseValidatedListFilter(query, "type", util.IsValidServerType)
	if err != nil {
		return serverGroupListFilters{}, err
	}
	active, activeSet, err := parseBoolFilter(query, "active")
	if err != nil {
		return serverGroupListFilters{}, err
	}
	sourceTypes, err := parseValidatedListFilter(query, "source_type", util.IsValidSourceType)
	if err != nil {
		return serverGroupListFilters{}, err
	}
	blueprintIDs, err := parseUUIDListFilter(query, "blueprint_id")
	if err != nil {
		return serverGroupListFilters{}, err
	}
	pagination, err := parseOptionalListPagination(query)
	if err != nil {
		return serverGroupListFilters{}, err
	}

	return serverGroupListFilters{
		ServerGroupIDs: ids,
		Names:          getCSVQueryParam(query, "name"),
		Types:          types,
		Tags:           getCSVQueryParam(query, "tags"),
		Active:         active,
		ActiveSet:      activeSet,
		SourceTypes:    sourceTypes,
		BlueprintIDs:   blueprintIDs,
		Pagination:     pagination,
	}, nil
}

func parsePersistentServerListFilters(r *http.Request) (persistentServerListFilters, error) {
	query := r.URL.Query()
	ids, err := parseUUIDListFilter(query, "persistent_server_id")
	if err != nil {
		return persistentServerListFilters{}, err
	}
	types, err := parseValidatedListFilter(query, "type", util.IsValidServerType)
	if err != nil {
		return persistentServerListFilters{}, err
	}
	active, activeSet, err := parseBoolFilter(query, "active")
	if err != nil {
		return persistentServerListFilters{}, err
	}
	sourceTypes, err := parseValidatedListFilter(query, "source_type", util.IsValidSourceType)
	if err != nil {
		return persistentServerListFilters{}, err
	}
	blueprintIDs, err := parseUUIDListFilter(query, "blueprint_id")
	if err != nil {
		return persistentServerListFilters{}, err
	}
	serverhostIDs, err := parseUUIDListFilter(query, "serverhost_id")
	if err != nil {
		return persistentServerListFilters{}, err
	}
	pagination, err := parseOptionalListPagination(query)
	if err != nil {
		return persistentServerListFilters{}, err
	}

	return persistentServerListFilters{
		PersistentServerIDs: ids,
		Names:               getCSVQueryParam(query, "name"),
		Types:               types,
		Tags:                getCSVQueryParam(query, "tags"),
		Active:              active,
		ActiveSet:           activeSet,
		SourceTypes:         sourceTypes,
		BlueprintIDs:        blueprintIDs,
		ServerhostIDs:       serverhostIDs,
		Pagination:          pagination,
	}, nil
}

func parseUUIDListFilter(query url.Values, key string) ([]pgtype.UUID, error) {
	values := getCSVQueryParam(query, key)
	ids, err := parseUUIDStringList(values)
	if err != nil {
		return nil, fmt.Errorf("%s must contain valid UUIDs", key)
	}
	return ids, nil
}

func parseValidatedListFilter(query url.Values, key string, valid func(string) bool) ([]string, error) {
	values := getCSVQueryParam(query, key)
	for _, value := range values {
		if !valid(value) {
			return nil, fmt.Errorf("invalid %s value %q", key, value)
		}
	}
	return values, nil
}

func parseInt32ListFilter(query url.Values, key string) ([]int32, error) {
	values := getCSVQueryParam(query, key)
	result := make([]int32, 0, len(values))
	for _, value := range values {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%s must contain integers", key)
		}
		result = append(result, int32(parsed))
	}
	return result, nil
}

func parseBoolFilter(query url.Values, key string) (bool, bool, error) {
	raw, present := query[key]
	if !present {
		return false, false, nil
	}
	if len(raw) != 1 || strings.TrimSpace(raw[0]) == "" {
		return false, false, fmt.Errorf("%s must be true or false", key)
	}
	value, err := strconv.ParseBool(strings.TrimSpace(raw[0]))
	if err != nil {
		return false, false, fmt.Errorf("%s must be true or false", key)
	}
	return value, true, nil
}

func parseOptionalListPagination(query url.Values) (listPagination, error) {
	rawLimit, hasLimit := query["limit"]
	rawOffset, hasOffset := query["offset"]
	if hasOffset && !hasLimit {
		return listPagination{}, fmt.Errorf("offset requires limit")
	}
	if !hasLimit {
		return listPagination{}, nil
	}
	if len(rawLimit) != 1 {
		return listPagination{}, fmt.Errorf("limit must be an integer between 1 and %d", maxListPageLimit)
	}
	limit, err := strconv.ParseInt(strings.TrimSpace(rawLimit[0]), 10, 32)
	if err != nil || limit < 1 || limit > int64(maxListPageLimit) {
		return listPagination{}, fmt.Errorf("limit must be an integer between 1 and %d", maxListPageLimit)
	}

	var offset int64
	if hasOffset {
		if len(rawOffset) != 1 {
			return listPagination{}, fmt.Errorf("offset must be a non-negative integer")
		}
		offset, err = strconv.ParseInt(strings.TrimSpace(rawOffset[0]), 10, 32)
		if err != nil || offset < 0 {
			return listPagination{}, fmt.Errorf("offset must be a non-negative integer")
		}
	}
	return listPagination{Enabled: true, Limit: int32(limit), Offset: int32(offset)}, nil
}

func parseServerSorting(query url.Values) (string, string, error) {
	sortBy := strings.TrimSpace(query.Get("sort_by"))
	validSortFields := map[string]bool{
		"created_at":   true,
		"updated_at":   true,
		"numerical_id": true,
		"state":        true,
	}
	if sortBy != "" && !validSortFields[sortBy] {
		return "", "", fmt.Errorf("invalid sort_by field; valid options: created_at, updated_at, numerical_id, state")
	}

	sortOrder := strings.TrimSpace(query.Get("sort_order"))
	if sortOrder == "" {
		sortOrder = "asc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		return "", "", fmt.Errorf("sort_order must be asc or desc")
	}
	return sortBy, sortOrder, nil
}
