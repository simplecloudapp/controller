package metrics

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"controller-v2/internal/clickhouse"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

type metricInfo struct {
	table            string
	valueColumn      string
	isHistogram      bool   // if true, use sum(Sum)/sum(Count) instead of avg(valueColumn)
	hourlyView       string // materialized view for hourly pre-aggregated data (optional)
	hourlyValueCol   string // value column in hourly view (defaults to sum_value)
	hourlyIsPreAgged bool   // if true, hourly view already has sum_value/sum_count
}

var groupByAliases = map[string]string{
	"server_group_name":      "group_name",
	"server_group_id":        "group_id",
	"persistent_server":      "persistent_server_name",
	"persistent_server_id":   "persistent_server_id",
	"persistent_server_name": "persistent_server_name",
	"server":                 "server_name",
	"server_name":            "server_name",
	"server_id":              "server_id",
	"group_name":             "group_name",
	"group_id":               "group_id",
	"network_name":           "network_name",
	"network_id":             "network_id",
	"server_type":            "server_type",
}

func resolveGroupByAlias(groupBy string) string {
	if groupBy == "" {
		return ""
	}
	if alias, ok := groupByAliases[groupBy]; ok {
		return alias
	}
	// Return empty string for unknown values to prevent SQL injection
	// Invalid group_by should be rejected at the handler level
	return ""
}

// buildGroupByColumn returns the SQL expression for the group_by column.
// For group_name, it uses COALESCE to fall back to persistent_server_name
// when group_name is empty (for persistent servers that don't belong to a group).
func buildGroupByColumn(resolvedGroupBy string, useAttributes bool) string {
	if resolvedGroupBy == "" {
		return ""
	}

	if resolvedGroupBy == "group_name" {
		if useAttributes {
			return "COALESCE(NULLIF(Attributes['group_name'], ''), Attributes['persistent_server_name'])"
		}
		return "COALESCE(NULLIF(group_name, ''), persistent_server_name)"
	}

	if useAttributes {
		return fmt.Sprintf("Attributes['%s']", resolvedGroupBy)
	}
	return resolvedGroupBy
}

// IsValidGroupBy checks if a group_by value is in the allowed whitelist
func IsValidGroupBy(groupBy string) bool {
	if groupBy == "" {
		return true
	}
	_, ok := groupByAliases[groupBy]
	return ok
}

// ValidGroupByValues returns all valid group_by parameter values
func ValidGroupByValues() []string {
	values := make([]string, 0, len(groupByAliases))
	for k := range groupByAliases {
		values = append(values, k)
	}
	return values
}

func determineEntityColumn(metricName string) string {
	switch {
	case strings.HasPrefix(metricName, "server."):
		// Use server_name (e.g., "Lobby-1") instead of server_id (UUID) for aggregation.
		// This ensures that if a server restarts (gets new UUID), both instances are
		// averaged together rather than summed, giving accurate concurrent usage.
		return "server_name"
	case strings.HasPrefix(metricName, "group."):
		return "group_id"
	case strings.HasPrefix(metricName, "network."):
		return "network_id"
	default:
		return ""
	}
}

var metricRegistry = map[string]metricInfo{
	"server.cpu_usage_percent": {
		table: "otel_metrics_histogram", valueColumn: "Sum", isHistogram: true,
		hourlyView: "otel_metrics_cpu_hourly", hourlyIsPreAgged: true,
	},
	"server.memory_usage_mb": {
		table: "otel_metrics_histogram", valueColumn: "Sum", isHistogram: true,
		hourlyView: "otel_metrics_memory_hourly", hourlyIsPreAgged: true,
	},
	"server.player_count": {
		table: "otel_metrics_gauge", valueColumn: "Value",
		hourlyView: "otel_metrics_players_hourly", hourlyValueCol: "sum_value",
	},
	"server.online_count": {table: "otel_metrics_sum", valueColumn: "Value"},

	"group.server_count":    {table: "otel_metrics_gauge", valueColumn: "Value"},
	"group.player_count":    {table: "otel_metrics_gauge", valueColumn: "Value"},
	"group.avg_cpu_percent": {table: "otel_metrics_gauge", valueColumn: "Value"},
	"group.avg_memory_mb":   {table: "otel_metrics_gauge", valueColumn: "Value"},

	"network.server_count":    {table: "otel_metrics_gauge", valueColumn: "Value"},
	"network.group_count":     {table: "otel_metrics_gauge", valueColumn: "Value"},
	"network.blueprint_count": {table: "otel_metrics_gauge", valueColumn: "Value"},

	"reconciler.execution_duration_seconds": {table: "otel_metrics_histogram", valueColumn: "Sum", isHistogram: true},
	"reconciler.executions_total":           {table: "otel_metrics_sum", valueColumn: "Value"},
	"reconciler.errors_total":               {table: "otel_metrics_sum", valueColumn: "Value"},
}

type queryPlan struct {
	query   string
	args    []any
	grouped bool
}

type filterParams struct {
	serverIDs           []uuid.UUID
	serverGroupIDs      []uuid.UUID
	persistentServerIDs []uuid.UUID
	serverTypes         []string
}

type filterPlan struct {
	whereClause string
	args        []any
}

type groupingPlan struct {
	resolved string
	selectAs string
	clause   string
}

func planFilters(params filterParams, useAttributes bool) filterPlan {
	var conditions []string
	var args []any

	conditions, args = appendUUIDFilter(conditions, args, "server_id", params.serverIDs, useAttributes)
	conditions, args = appendUUIDFilter(conditions, args, "group_id", params.serverGroupIDs, useAttributes)
	conditions, args = appendUUIDFilter(
		conditions,
		args,
		"persistent_server_id",
		params.persistentServerIDs,
		useAttributes,
	)
	conditions, args = appendStringFilter(conditions, args, "server_type", params.serverTypes, useAttributes)

	if len(conditions) == 0 {
		return filterPlan{}
	}
	return filterPlan{
		whereClause: "WHERE " + strings.Join(conditions, " AND "),
		args:        args,
	}
}

func appendUUIDFilter(
	conditions []string,
	args []any,
	column string,
	values []uuid.UUID,
	useAttributes bool,
) ([]string, []any) {
	stringValues := make([]string, len(values))
	for i, value := range values {
		stringValues[i] = value.String()
	}
	return appendStringFilter(conditions, args, column, stringValues, useAttributes)
}

func appendStringFilter(
	conditions []string,
	args []any,
	column string,
	values []string,
	useAttributes bool,
) ([]string, []any) {
	if len(values) == 0 {
		return conditions, args
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
	if useAttributes {
		column = fmt.Sprintf("Attributes['%s']", column)
	}
	conditions = append(conditions, fmt.Sprintf("%s IN (%s)", column, placeholders))
	for _, value := range values {
		args = append(args, value)
	}
	return conditions, args
}

func planGrouping(groupBy string, useAttributes bool) groupingPlan {
	resolved := resolveGroupByAlias(groupBy)
	if resolved == "" {
		return groupingPlan{}
	}
	return groupingPlan{
		resolved: resolved,
		selectAs: fmt.Sprintf(", %s as group_label", buildGroupByColumn(resolved, useAttributes)),
		clause:   ", group_label",
	}
}

func filterParamsFromTimeSeries(params TimeSeriesParams) filterParams {
	return filterParams{
		serverIDs:           params.ServerIDs,
		serverGroupIDs:      params.ServerGroupIDs,
		persistentServerIDs: params.PersistentServerIDs,
		serverTypes:         params.ServerTypes,
	}
}

func filterParamsFromInstant(params InstantParams) filterParams {
	return filterParams{
		serverIDs:           params.ServerIDs,
		serverGroupIDs:      params.ServerGroupIDs,
		persistentServerIDs: params.PersistentServerIDs,
		serverTypes:         params.ServerTypes,
	}
}

// ClickHouseOTELBackend queries OpenTelemetry metrics stored in ClickHouse.
type ClickHouseOTELBackend struct {
	conn   driver.Conn
	config clickhouse.Config
}

// NewClickHouseOTELBackend creates a ClickHouse-backed metrics backend.
func NewClickHouseOTELBackend(conn driver.Conn, cfg clickhouse.Config) *ClickHouseOTELBackend {
	return &ClickHouseOTELBackend{conn: conn, config: cfg}
}

// Name returns the backend identifier.
func (b *ClickHouseOTELBackend) Name() string {
	return "clickhouse-otel"
}

// QueryTimeSeries returns matching metrics grouped into time series.
func (b *ClickHouseOTELBackend) QueryTimeSeries(ctx context.Context, params TimeSeriesParams) (*TimeSeriesResult, error) {
	if len(params.Metrics) == 0 {
		return &TimeSeriesResult{Series: []Series{}}, nil
	}

	if err := ValidateTimeSeriesParams(params); err != nil {
		return nil, fmt.Errorf("invalid query parameters: %w", err)
	}

	step := params.Step
	if step == 0 {
		step = CalculateStep(params.From, params.To)
	}

	agg := params.Aggregation
	if agg == "" {
		agg = DefaultAggregation()
	}

	result := &TimeSeriesResult{Series: []Series{}}

	for _, metricName := range params.Metrics {
		info, ok := metricRegistry[metricName]
		if !ok {
			continue
		}

		series, err := b.queryMetricTimeSeries(ctx, metricName, info, params, step, agg)
		if err != nil {
			return nil, fmt.Errorf("failed to query metric %s: %w", metricName, err)
		}

		result.Series = append(result.Series, series...)
	}

	return result, nil
}

func (b *ClickHouseOTELBackend) queryMetricTimeSeries(
	ctx context.Context,
	metricName string,
	info metricInfo,
	params TimeSeriesParams,
	step time.Duration,
	agg string,
) ([]Series, error) {
	timeRange := params.To.Sub(params.From)

	// For large time ranges (>12h), use hourly materialized views if available
	// This dramatically reduces memory usage for dashboard-style queries
	if shouldUseHourlyView(info, timeRange) {
		return b.queryFromHourlyView(ctx, metricName, info, params, step)
	}

	plan := planRawTimeSeries(metricName, info, params, step, agg, b.config.QuerySettings())
	rows, err := b.conn.Query(ctx, plan.query, plan.args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	return readSeriesRows(rows, metricName, params.GroupBy, plan.grouped)
}

func planRawTimeSeries(
	metricName string,
	info metricInfo,
	params TimeSeriesParams,
	step time.Duration,
	agg string,
	querySettings string,
) queryPlan {
	filters := planFilters(filterParamsFromTimeSeries(params), true)
	args := []any{
		params.From.UnixNano(),
		params.To.UnixNano(),
		params.NetworkID.String(),
		metricName,
	}
	args = append(args, filters.args...)
	grouping := planGrouping(params.GroupBy, true)
	aggFunc := aggregationToSQL(agg)
	entityColumn := determineEntityColumn(metricName)

	if entityColumn == "" {
		return planFlatTimeSeries(info, stepToBucketFunc(step), aggFunc, filters, grouping, args, querySettings)
	}
	return planEntityTimeSeries(
		info,
		stepToBucketFunc(step),
		innerBucketFunc(params.To.Sub(params.From)),
		entityColumn,
		aggFunc,
		filters,
		grouping,
		args,
		querySettings,
	)
}

func planEntityTimeSeries(
	info metricInfo,
	bucketFunc string,
	innerBucket string,
	entityColumn string,
	aggFunc string,
	filters filterPlan,
	grouping groupingPlan,
	args []any,
	querySettings string,
) queryPlan {
	query := fmt.Sprintf(`
		SELECT
			bucket,
			%s(inner_concurrent) as value
			%s
		FROM (
			SELECT
				bucket,
				inner_bucket,
				sum(server_value) as inner_concurrent
				%s
			FROM (
				SELECT
					%s(TimeUnix) as bucket,
					%s(TimeUnix) as inner_bucket,
					Attributes['%s'] as server_id,
					%s as server_value
					%s
				FROM %s
				PREWHERE TimeUnix >= fromUnixTimestamp64Nano(?) AND TimeUnix <= fromUnixTimestamp64Nano(?)
					AND network_id = ?
					AND MetricName = ?
				%s
				GROUP BY bucket, inner_bucket, server_id%s
			)
			GROUP BY bucket, inner_bucket%s
		)
		GROUP BY bucket%s
		ORDER BY bucket ASC%s
		%s
	`, aggFunc, groupedSelect(grouping),
		groupedSelect(grouping),
		bucketFunc, innerBucket, entityColumn, aggregateValueExpression(info, aggFunc), grouping.selectAs,
		info.table, filters.whereClause, grouping.clause,
		grouping.clause,
		grouping.clause, grouping.clause, querySettings)
	return queryPlan{query: query, args: args, grouped: grouping.resolved != ""}
}

func planFlatTimeSeries(
	info metricInfo,
	bucketFunc string,
	aggFunc string,
	filters filterPlan,
	grouping groupingPlan,
	args []any,
	querySettings string,
) queryPlan {
	query := fmt.Sprintf(`
		SELECT
			%s(TimeUnix) as bucket,
			%s as value
			%s
		FROM %s
		PREWHERE TimeUnix >= fromUnixTimestamp64Nano(?) AND TimeUnix <= fromUnixTimestamp64Nano(?)
			AND network_id = ?
			AND MetricName = ?
		%s
		GROUP BY bucket%s
		ORDER BY bucket ASC%s
		%s
	`, bucketFunc, aggregateValueExpression(info, aggFunc), grouping.selectAs, info.table,
		filters.whereClause, grouping.clause, grouping.clause, querySettings)
	return queryPlan{query: query, args: args, grouped: grouping.resolved != ""}
}

func aggregateValueExpression(info metricInfo, aggFunc string) string {
	if info.isHistogram {
		return "sum(Sum)/sum(Count)"
	}
	return fmt.Sprintf("%s(%s)", aggFunc, info.valueColumn)
}

func groupedSelect(grouping groupingPlan) string {
	if grouping.resolved == "" {
		return ""
	}
	return ", group_label"
}

// QueryInstant returns the latest matching samples for a metric.
func (b *ClickHouseOTELBackend) QueryInstant(ctx context.Context, params InstantParams) (*InstantResult, error) {
	info, ok := metricRegistry[params.Metric]
	if !ok {
		return &InstantResult{Samples: []Sample{}}, nil
	}

	plan := planInstantQuery(info, params, b.config.QuerySettings())
	rows, err := b.conn.Query(ctx, plan.query, plan.args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	samples, err := readSampleRows(rows, params.Metric, params.GroupBy, plan.grouped)
	if err != nil {
		return nil, err
	}
	return &InstantResult{Samples: samples}, nil
}

func planInstantQuery(info metricInfo, params InstantParams, querySettings string) queryPlan {
	filters := planFilters(filterParamsFromInstant(params), true)
	grouping := planGrouping(params.GroupBy, true)
	groupByClause := ""
	if grouping.resolved != "" {
		groupByClause = " GROUP BY group_label"
	}
	args := []any{params.NetworkID.String(), params.Metric}
	args = append(args, filters.args...)

	query := fmt.Sprintf(`
		SELECT
			%s as value,
			max(TimeUnix) as timestamp
			%s
		FROM %s
		PREWHERE TimeUnix >= now() - INTERVAL 5 MINUTE AND network_id = ? AND MetricName = ?
		%s
		%s
		%s
	`, instantValueExpression(info), grouping.selectAs, info.table, filters.whereClause, groupByClause, querySettings)
	return queryPlan{query: query, args: args, grouped: grouping.resolved != ""}
}

func instantValueExpression(info metricInfo) string {
	if info.isHistogram {
		return "sum(Sum)/sum(Count)"
	}
	return fmt.Sprintf("anyLast(%s)", info.valueColumn)
}

// queryFromHourlyView queries pre-aggregated hourly data for memory efficiency.
// This is used for large time ranges (>12h) where raw data queries would use too much memory.
func (b *ClickHouseOTELBackend) queryFromHourlyView(
	ctx context.Context,
	metricName string,
	info metricInfo,
	params TimeSeriesParams,
	step time.Duration,
) ([]Series, error) {
	plan := planHourlyTimeSeries(info, params, step, b.config.QuerySettings())
	rows, err := b.conn.Query(ctx, plan.query, plan.args...)
	if err != nil {
		return nil, fmt.Errorf("hourly view query failed: %w", err)
	}
	return readSeriesRows(rows, metricName, params.GroupBy, plan.grouped)
}

func planHourlyTimeSeries(
	info metricInfo,
	params TimeSeriesParams,
	step time.Duration,
	querySettings string,
) queryPlan {
	filters := planFilters(filterParamsFromTimeSeries(params), false)
	grouping := planGrouping(params.GroupBy, false)
	args := []any{params.From, params.To, params.NetworkID.String()}
	args = append(args, filters.args...)

	query := fmt.Sprintf(`
		SELECT
			bucket,
			avg(hour_value) as value
			%s
		FROM (
			SELECT
				%s(hour) as bucket,
				sum(server_value) as hour_value
				%s
			FROM (
				SELECT
					hour,
					server_name,
					%s as server_value
					%s
				FROM %s
				PREWHERE hour >= ? AND hour <= ? AND network_id = ?
				%s
				GROUP BY hour, server_name%s
			)
			GROUP BY bucket%s
		)
		GROUP BY bucket%s
		ORDER BY bucket ASC%s
		%s
	`, groupedSelect(grouping),
		stepToBucketFunc(step), groupedSelect(grouping), hourlyValueExpression(info), grouping.selectAs,
		info.hourlyView, filters.whereClause, grouping.clause,
		grouping.clause, grouping.clause, grouping.clause, querySettings)
	return queryPlan{query: query, args: args, grouped: grouping.resolved != ""}
}

func hourlyValueExpression(info metricInfo) string {
	if info.hourlyIsPreAgged {
		return "sum(sum_value)/sum(sum_count)"
	}
	return "sum(sum_value)/sum(sample_count)"
}

func shouldUseHourlyView(info metricInfo, timeRange time.Duration) bool {
	return timeRange > 12*time.Hour && info.hourlyView != ""
}

type metricRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

type seriesRow struct {
	bucket     time.Time
	value      float64
	groupLabel string
}

func readSeriesRows(
	rows metricRows,
	metricName string,
	requestedGroupBy string,
	grouped bool,
) (series []Series, err error) {
	defer func() {
		if closeErr := closeMetricRows(rows); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	seriesMap := make(map[string]*Series)
	for rows.Next() {
		row, scanErr := scanSeriesRow(rows, grouped)
		if scanErr != nil {
			return nil, fmt.Errorf("scan failed: %w", scanErr)
		}
		appendSeriesRow(seriesMap, metricName, requestedGroupBy, grouped, row)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("rows error: %w", rowsErr)
	}
	return seriesFromMap(seriesMap), nil
}

func scanSeriesRow(rows metricRows, grouped bool) (seriesRow, error) {
	var row seriesRow
	if grouped {
		err := rows.Scan(&row.bucket, &row.value, &row.groupLabel)
		return row, err
	}
	err := rows.Scan(&row.bucket, &row.value)
	return row, err
}

func appendSeriesRow(
	seriesMap map[string]*Series,
	metricName string,
	requestedGroupBy string,
	grouped bool,
	row seriesRow,
) {
	key := "_total"
	labels := map[string]string{}
	if grouped {
		key = row.groupLabel
		labels[requestedGroupBy] = row.groupLabel
	}
	if _, exists := seriesMap[key]; !exists {
		seriesMap[key] = &Series{
			Metric: metricName,
			Labels: labels,
			Points: []DataPoint{},
		}
	}
	seriesMap[key].Points = append(seriesMap[key].Points, DataPoint{
		Timestamp: row.bucket,
		Value:     row.value,
	})
}

func readSampleRows(
	rows metricRows,
	metricName string,
	requestedGroupBy string,
	grouped bool,
) (samples []Sample, err error) {
	defer func() {
		if closeErr := closeMetricRows(rows); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	for rows.Next() {
		sample, scanErr := scanSampleRow(rows, metricName, requestedGroupBy, grouped)
		if scanErr != nil {
			return nil, fmt.Errorf("scan failed: %w", scanErr)
		}
		samples = append(samples, sample)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("rows error: %w", rowsErr)
	}
	return samples, nil
}

func scanSampleRow(
	rows metricRows,
	metricName string,
	requestedGroupBy string,
	grouped bool,
) (Sample, error) {
	sample := Sample{
		Metric: metricName,
		Labels: map[string]string{},
	}
	if grouped {
		var groupLabel string
		err := rows.Scan(&sample.Value, &sample.Timestamp, &groupLabel)
		sample.Labels[requestedGroupBy] = groupLabel
		return sample, err
	}
	err := rows.Scan(&sample.Value, &sample.Timestamp)
	return sample, err
}

func closeMetricRows(rows metricRows) error {
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close rows: %w", err)
	}
	return nil
}

func seriesFromMap(seriesMap map[string]*Series) []Series {
	keys := make([]string, 0, len(seriesMap))
	for key := range seriesMap {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	series := make([]Series, 0, len(seriesMap))
	for _, key := range keys {
		series = append(series, *seriesMap[key])
	}
	return series
}

func stepToBucketFunc(step time.Duration) string {
	switch {
	case step <= time.Minute:
		return "toStartOfMinute"
	case step <= 5*time.Minute:
		return "toStartOfFiveMinutes"
	case step <= 15*time.Minute:
		return "toStartOfFifteenMinutes"
	case step <= time.Hour:
		return "toStartOfHour"
	default:
		return "toStartOfDay"
	}
}

// innerBucketFunc determines the granularity for the inner aggregation.
// For longer time ranges, we use larger buckets to reduce memory usage
// while still maintaining accuracy for concurrent usage calculations.
func innerBucketFunc(timeRange time.Duration) string {
	switch {
	case timeRange <= time.Hour:
		// For queries up to 1 hour, use minute-level precision
		return "toStartOfMinute"
	case timeRange <= 6*time.Hour:
		// For 1-6 hour queries, use 5-minute buckets (12x reduction vs minute)
		return "toStartOfFiveMinutes"
	case timeRange <= 24*time.Hour:
		// For 6-24 hour queries, use 15-minute buckets (4x reduction vs 5-min)
		return "toStartOfFifteenMinutes"
	default:
		// For queries over 24 hours, use hourly buckets
		return "toStartOfHour"
	}
}

var validAggregations = map[string]string{
	"":      "avg",
	"avg":   "avg",
	"sum":   "sum",
	"max":   "max",
	"min":   "min",
	"count": "count",
}

func aggregationToSQL(agg string) string {
	if sqlFunc, ok := validAggregations[strings.ToLower(agg)]; ok {
		return sqlFunc
	}
	return "avg"
}

// IsValidAggregation checks if an aggregation value is in the allowed whitelist
func IsValidAggregation(agg string) bool {
	_, ok := validAggregations[strings.ToLower(agg)]
	return ok
}

// ValidAggregationValues returns all valid aggregation parameter values
func ValidAggregationValues() []string {
	return []string{"avg", "sum", "max", "min", "count"}
}
