package web

import (
	"net/url"

	"controller-v2/internal/clickhouse"

	"github.com/google/uuid"
)

type metricsLogsStreamDecision struct {
	params       clickhouse.LogQueryParams
	startFromNow bool
}

func buildMetricsLogsStreamDecision(
	networkID uuid.UUID,
	query url.Values,
	lastEventID string,
) (metricsLogsStreamDecision, error) {
	params, err := parseStreamQueryParams(query, networkID)
	if err != nil {
		return metricsLogsStreamDecision{}, err
	}

	if lastEventID != "" {
		params.Cursor = parseLogCursor(lastEventID)
	}

	return metricsLogsStreamDecision{
		params:       params,
		startFromNow: params.Cursor == nil,
	}, nil
}
