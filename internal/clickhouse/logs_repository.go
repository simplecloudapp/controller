package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// LogsRepository provides filtered access to stored server logs.
type LogsRepository struct {
	client *Client
	config Config
}

// NewLogsRepository creates a log repository backed by client.
func NewLogsRepository(client *Client) *LogsRepository {
	return &LogsRepository{client: client, config: client.Config()}
}

type builtLogQuery struct {
	statement string
	args      []any
	pageSize  int
}

type logFilter struct {
	include    bool
	expression string
	argument   any
}

type logQueryBuilder struct {
	prewhereConditions []string
	whereConditions    []string
	args               []any
}

func (b *logQueryBuilder) addPrewhere(expression string, argument any) {
	b.prewhereConditions = append(b.prewhereConditions, b.bind(expression, argument))
}

func (b *logQueryBuilder) addWhere(expression string, argument any) {
	b.whereConditions = append(b.whereConditions, b.bind(expression, argument))
}

func (b *logQueryBuilder) bind(expression string, argument any) string {
	placeholder := fmt.Sprintf("$%d", len(b.args)+1)
	b.args = append(b.args, argument)

	return fmt.Sprintf(expression, placeholder)
}

func (b *logQueryBuilder) addFilters(filters []logFilter) {
	for _, filter := range filters {
		if filter.include {
			b.addWhere(filter.expression, filter.argument)
		}
	}
}

func (b *logQueryBuilder) addCursor(cursor *LogCursor, order string) {
	if cursor == nil {
		return
	}

	timestampPlaceholder := fmt.Sprintf("$%d", len(b.args)+1)
	sequencePlaceholder := fmt.Sprintf("$%d", len(b.args)+2)
	serverIDPlaceholder := fmt.Sprintf("$%d", len(b.args)+3)
	comparison := "<"
	if order == "asc" {
		comparison = ">"
	}

	b.whereConditions = append(b.whereConditions, fmt.Sprintf(
		"(timestamp %s %s OR (timestamp = %s AND sequence %s %s) OR (timestamp = %s AND sequence = %s AND server_id %s %s))",
		comparison, timestampPlaceholder,
		timestampPlaceholder, comparison, sequencePlaceholder,
		timestampPlaceholder, sequencePlaceholder, comparison, serverIDPlaceholder,
	))
	b.args = append(b.args, cursor.Timestamp, cursor.Sequence, cursor.ServerID)
}

func buildLogQuery(params LogQueryParams, settings string) builtLogQuery {
	var builder logQueryBuilder
	if params.From != nil {
		builder.addPrewhere("timestamp >= %s", *params.From)
	}
	if params.To != nil {
		builder.addPrewhere("timestamp <= %s", *params.To)
	}

	builder.addWhere("network_id = %s", params.NetworkID)
	builder.addFilters([]logFilter{
		{include: len(params.ServerIDs) > 0, expression: "server_id IN %s", argument: params.ServerIDs},
		{include: len(params.ServerGroupIDs) > 0, expression: "server_group_id IN %s", argument: params.ServerGroupIDs},
		{
			include:    len(params.PersistentServerIDs) > 0,
			expression: "persistent_server_id IN %s",
			argument:   params.PersistentServerIDs,
		},
		{include: len(params.ServerhostIDs) > 0, expression: "serverhost_id IN %s", argument: params.ServerhostIDs},
		{include: len(params.Severities) > 0, expression: "severity IN %s", argument: params.Severities},
		{include: len(params.Tags) > 0, expression: "hasAny(tags, %s)", argument: params.Tags},
		{
			include:    params.Search != "",
			expression: "positionCaseInsensitive(message, %s) > 0",
			argument:   params.Search,
		},
	})
	builder.addCursor(params.Cursor, params.Order)

	orderDirection := logOrderDirection(params.Order)
	pageSize := logPageSize(params.Limit)

	return builtLogQuery{
		statement: fmt.Sprintf(`
		SELECT
			network_id, network_name, server_id,
			server_group_id, server_group_name,
			persistent_server_id, persistent_server_name,
			server_name, server_type, numerical_id, tags,
			serverhost_id, serverhost_name,
			timestamp, sequence, trace_id, severity, message
		FROM server_logs
		%s
		WHERE %s
		ORDER BY timestamp %s, sequence %s, server_id %s
		LIMIT %d
		%s
	`,
			logPrewhereClause(builder.prewhereConditions),
			strings.Join(builder.whereConditions, " AND "),
			orderDirection,
			orderDirection,
			orderDirection,
			pageSize+1,
			settings,
		),
		args:     builder.args,
		pageSize: pageSize,
	}
}

func logPrewhereClause(conditions []string) string {
	if len(conditions) == 0 {
		return ""
	}

	return "PREWHERE " + strings.Join(conditions, " AND ")
}

func logOrderDirection(order string) string {
	if order == "asc" {
		return "ASC"
	}

	return "DESC"
}

func logPageSize(limit int) int {
	if limit <= 0 {
		return 100
	}
	if limit > 1000 {
		return 1000
	}

	return limit
}

func finishLogQuery(
	result *LogQueryResult,
	queryErr error,
	closeErr error,
) (*LogQueryResult, error) {
	if closeErr == nil {
		return result, queryErr
	}

	closeErr = fmt.Errorf("failed to close log rows: %w", closeErr)
	if queryErr != nil {
		return nil, errors.Join(queryErr, closeErr)
	}

	return nil, closeErr
}

// QueryLogs returns server logs matching params using cursor-based pagination.
func (r *LogsRepository) QueryLogs(
	ctx context.Context,
	params LogQueryParams,
) (result *LogQueryResult, err error) {
	query := buildLogQuery(params, r.config.QuerySettings())
	rows, err := r.client.Conn().Query(ctx, query.statement, query.args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query logs: %w", err)
	}
	defer func() {
		result, err = finishLogQuery(result, err, rows.Close())
	}()

	var logs []LogEntry
	for rows.Next() {
		var entry LogEntry
		var serverGroupID, persistentServerID, serverhostID *uuid.UUID
		var traceID *string

		err := rows.Scan(
			&entry.NetworkID, &entry.NetworkName, &entry.ServerID,
			&serverGroupID, &entry.ServerGroupName,
			&persistentServerID, &entry.PersistentServerName,
			&entry.ServerName, &entry.ServerType, &entry.NumericalID, &entry.Tags,
			&serverhostID, &entry.ServerhostName,
			&entry.Timestamp, &entry.Sequence, &traceID, &entry.Severity, &entry.Message,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan log row: %w", err)
		}

		entry.ServerGroupID = serverGroupID
		entry.PersistentServerID = persistentServerID
		entry.ServerhostID = serverhostID
		if traceID != nil {
			entry.TraceID = *traceID
		}

		logs = append(logs, entry)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating log rows: %w", err)
	}

	hasMore := len(logs) > query.pageSize
	if hasMore {
		logs = logs[:query.pageSize]
	}

	var cursor *LogCursor
	if len(logs) > 0 {
		lastEntry := logs[len(logs)-1]
		cursor = &LogCursor{
			Timestamp: lastEntry.Timestamp,
			Sequence:  lastEntry.Sequence,
			ServerID:  lastEntry.ServerID,
		}
	}

	return &LogQueryResult{
		Logs:    logs,
		Cursor:  cursor,
		HasMore: hasMore,
	}, nil
}

// QueryLogsTail returns matching server logs in ascending order.
func (r *LogsRepository) QueryLogsTail(ctx context.Context, params LogQueryParams) (*LogQueryResult, error) {
	params.Order = "asc"
	return r.QueryLogs(ctx, params)
}
