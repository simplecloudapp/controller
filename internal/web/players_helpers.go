package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"controller-v2/internal/player"
	"controller-v2/internal/wideevent"
)

func (s *HTTPNetworkScopedRequest) setWideEventPlayerID(request *http.Request, playerID string) {
	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PlayerID = playerID
	}
}

func parsePlayerHistoryPagination(
	writer http.ResponseWriter,
	request *http.Request,
) (int32, int32, bool) {
	return parsePagination(writer, request, paginationConfig{
		DefaultLimit: 50,
		MaxLimit:     100,
		Mode:         paginationParseStrict,
	})
}

func parsePlayerListFilters(request *http.Request) (player.ListPlayersParams, error) {
	query := request.URL.Query()
	var params player.ListPlayersParams
	if err := parsePlayerTextFilters(query, &params); err != nil {
		return player.ListPlayersParams{}, err
	}
	if err := parsePlayerPersistentFilters(query, &params); err != nil {
		return player.ListPlayersParams{}, err
	}
	if err := parsePlayerListOrderAndPagination(query, &params); err != nil {
		return player.ListPlayersParams{}, err
	}
	return params, nil
}

func parsePlayerTextFilters(query url.Values, params *player.ListPlayersParams) error {
	search := strings.TrimSpace(query.Get("search"))

	online, onlineSet, err := parseBoolFilter(query, "online")
	if err != nil {
		return err
	}
	var onlineFilter *bool
	if onlineSet {
		onlineFilter = &online
	}

	params.Search = search
	params.Online = onlineFilter
	// server/proxy are only cache lookup keys; grandfathered names predate
	// the current naming rules, so any value is allowed and unknown names
	// simply match nothing.
	params.Server = strings.TrimSpace(query.Get("server"))
	params.Proxy = strings.TrimSpace(query.Get("proxy"))
	return nil
}

func parsePlayerPersistentFilters(query url.Values, params *player.ListPlayersParams) error {
	playerIDs, err := parsePlayerIDFilters(query)
	if err != nil {
		return err
	}
	firstSeenFrom, err := parseOptionalPlayerListTime(query, "first_seen_from")
	if err != nil {
		return err
	}
	firstSeenTo, err := parseOptionalPlayerListTime(query, "first_seen_to")
	if err != nil {
		return err
	}
	lastSeenFrom, err := parseOptionalPlayerListTime(query, "last_seen_from")
	if err != nil {
		return err
	}
	lastSeenTo, err := parseOptionalPlayerListTime(query, "last_seen_to")
	if err != nil {
		return err
	}
	onlineTimeSecondsMin, err := parseOptionalNonNegativeInt64(query, "online_time_seconds_min")
	if err != nil {
		return err
	}
	onlineTimeSecondsMax, err := parseOptionalNonNegativeInt64(query, "online_time_seconds_max")
	if err != nil {
		return err
	}

	params.PlayerIDs = playerIDs
	params.FirstSeenFrom = firstSeenFrom
	params.FirstSeenTo = firstSeenTo
	params.LastSeenFrom = lastSeenFrom
	params.LastSeenTo = lastSeenTo
	params.OnlineTimeSecondsMin = onlineTimeSecondsMin
	params.OnlineTimeSecondsMax = onlineTimeSecondsMax
	return nil
}

func parsePlayerListOrderAndPagination(query url.Values, params *player.ListPlayersParams) error {
	limit, err := parsePaginationLimit(query.Get("limit"), paginationConfig{
		DefaultLimit: DefaultPaginationLimit,
		MaxLimit:     MaxPaginationLimit,
		Mode:         paginationParseClamp,
	})
	if err != nil {
		return err
	}
	offset, err := parsePaginationOffset(query.Get("offset"))
	if err != nil {
		return err
	}

	params.SortBy = query.Get("sort_by")
	params.SortOrder = query.Get("sort_order")
	params.Limit = limit
	params.Offset = offset
	return nil
}

func parsePlayerIDFilters(query url.Values) ([]string, error) {
	rawValues, present := query["player_id"]
	if !present {
		return nil, nil
	}
	result := make([]string, 0, len(rawValues))
	for _, rawValue := range rawValues {
		values := splitCSVValues(rawValue)
		if len(values) == 0 {
			return nil, fmt.Errorf("player_id must contain valid UUIDs")
		}
		for _, value := range values {
			if !IsValidUUID(value) {
				return nil, fmt.Errorf("player_id must contain valid UUIDs")
			}
			result = append(result, value)
		}
	}
	return result, nil
}

func parseOptionalPlayerListTime(query url.Values, key string) (*time.Time, error) {
	rawValues, present := query[key]
	if !present {
		return nil, nil
	}
	if len(rawValues) != 1 || strings.TrimSpace(rawValues[0]) == "" {
		return nil, fmt.Errorf("%s must be an RFC3339 timestamp", key)
	}
	value, err := time.Parse(time.RFC3339, strings.TrimSpace(rawValues[0]))
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC3339 timestamp", key)
	}
	return &value, nil
}

func parseOptionalNonNegativeInt64(query url.Values, key string) (*int64, error) {
	rawValues, present := query[key]
	if !present {
		return nil, nil
	}
	if len(rawValues) != 1 || strings.TrimSpace(rawValues[0]) == "" {
		return nil, fmt.Errorf("%s must be a non-negative integer", key)
	}
	value, err := strconv.ParseInt(strings.TrimSpace(rawValues[0]), 10, 64)
	if err != nil || value < 0 {
		return nil, fmt.Errorf("%s must be a non-negative integer", key)
	}
	return &value, nil
}
