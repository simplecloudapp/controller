package metrics

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPlanFilters(t *testing.T) {
	t.Parallel()

	serverID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	groupID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	persistentID := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	allFilters := filterParams{
		serverIDs:           []uuid.UUID{serverID},
		serverGroupIDs:      []uuid.UUID{groupID},
		persistentServerIDs: []uuid.UUID{persistentID},
		serverTypes:         []string{"LOBBY", "GAME"},
	}

	tests := []struct {
		name          string
		params        filterParams
		useAttributes bool
		wantWhere     string
		wantArgs      []any
	}{
		{
			name: "empty",
		},
		{
			name:          "raw attribute filters",
			params:        allFilters,
			useAttributes: true,
			wantWhere: "WHERE Attributes['server_id'] IN (?)" +
				" AND Attributes['group_id'] IN (?)" +
				" AND Attributes['persistent_server_id'] IN (?)" +
				" AND Attributes['server_type'] IN (?,?)",
			wantArgs: []any{serverID.String(), groupID.String(), persistentID.String(), "LOBBY", "GAME"},
		},
		{
			name:      "hourly columns",
			params:    allFilters,
			wantWhere: "WHERE server_id IN (?) AND group_id IN (?) AND persistent_server_id IN (?) AND server_type IN (?,?)",
			wantArgs:  []any{serverID.String(), groupID.String(), persistentID.String(), "LOBBY", "GAME"},
		},
		{
			name: "single filter keeps its position",
			params: filterParams{
				serverTypes: []string{"PROXY"},
			},
			useAttributes: true,
			wantWhere:     "WHERE Attributes['server_type'] IN (?)",
			wantArgs:      []any{"PROXY"},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := planFilters(test.params, test.useAttributes)
			if got.whereClause != test.wantWhere {
				t.Fatalf("whereClause = %q, want %q", got.whereClause, test.wantWhere)
			}
			if !reflect.DeepEqual(got.args, test.wantArgs) {
				t.Fatalf("args = %#v, want %#v", got.args, test.wantArgs)
			}
		})
	}
}

func TestPlanGrouping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		groupBy       string
		useAttributes bool
		want          groupingPlan
	}{
		{name: "empty"},
		{name: "unknown", groupBy: "not_a_column"},
		{
			name:          "attribute alias",
			groupBy:       "server",
			useAttributes: true,
			want: groupingPlan{
				resolved: "server_name",
				selectAs: ", Attributes['server_name'] as group_label",
				clause:   ", group_label",
			},
		},
		{
			name:          "attribute group fallback",
			groupBy:       "server_group_name",
			useAttributes: true,
			want: groupingPlan{
				resolved: "group_name",
				selectAs: ", COALESCE(NULLIF(Attributes['group_name'], ''), Attributes['persistent_server_name']) as group_label",
				clause:   ", group_label",
			},
		},
		{
			name:    "hourly group fallback",
			groupBy: "group_name",
			want: groupingPlan{
				resolved: "group_name",
				selectAs: ", COALESCE(NULLIF(group_name, ''), persistent_server_name) as group_label",
				clause:   ", group_label",
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := planGrouping(test.groupBy, test.useAttributes); got != test.want {
				t.Fatalf("planGrouping() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestQueryPlanningMatrix(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, time.July, 28, 8, 0, 0, 0, time.UTC)
	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000010")
	serverID := uuid.MustParse("00000000-0000-0000-0000-000000000011")
	params := TimeSeriesParams{
		NetworkID: networkID,
		From:      from,
		To:        from.Add(6 * time.Hour),
		ServerIDs: []uuid.UUID{serverID},
		GroupBy:   "server_group_name",
	}

	tests := []struct {
		name         string
		plan         queryPlan
		wantContains []string
		wantArgs     []any
		wantGrouped  bool
	}{
		{
			name: "entity raw histogram",
			plan: planRawTimeSeries(
				"server.cpu_usage_percent",
				metricRegistry["server.cpu_usage_percent"],
				params,
				15*time.Minute,
				"max",
				"SETTINGS marker",
			),
			wantContains: []string{
				"max(inner_concurrent) as value",
				"toStartOfFifteenMinutes(TimeUnix) as bucket",
				"toStartOfFiveMinutes(TimeUnix) as inner_bucket",
				"Attributes['server_name'] as server_id",
				"sum(Sum)/sum(Count) as server_value",
				"WHERE Attributes['server_id'] IN (?)",
				"COALESCE(NULLIF(Attributes['group_name'], ''), Attributes['persistent_server_name']) as group_label",
				"ORDER BY bucket ASC, group_label",
			},
			wantArgs: []any{
				from.UnixNano(),
				from.Add(6 * time.Hour).UnixNano(),
				networkID.String(),
				"server.cpu_usage_percent",
				serverID.String(),
			},
			wantGrouped: true,
		},
		{
			name: "flat raw sum",
			plan: planRawTimeSeries(
				"reconciler.executions_total",
				metricRegistry["reconciler.executions_total"],
				TimeSeriesParams{NetworkID: networkID, From: from, To: from.Add(time.Hour)},
				time.Minute,
				"sum",
				"SETTINGS marker",
			),
			wantContains: []string{
				"toStartOfMinute(TimeUnix) as bucket",
				"sum(Value) as value",
				"FROM otel_metrics_sum",
				"ORDER BY bucket ASC",
			},
			wantArgs: []any{
				from.UnixNano(),
				from.Add(time.Hour).UnixNano(),
				networkID.String(),
				"reconciler.executions_total",
			},
		},
		{
			name: "hourly gauge",
			plan: planHourlyTimeSeries(
				metricRegistry["server.player_count"],
				params,
				time.Hour,
				"SETTINGS marker",
			),
			wantContains: []string{
				"avg(hour_value) as value",
				"sum(sum_value)/sum(sample_count) as server_value",
				"FROM otel_metrics_players_hourly",
				"WHERE server_id IN (?)",
				"COALESCE(NULLIF(group_name, ''), persistent_server_name) as group_label",
			},
			wantArgs:    []any{params.From, params.To, networkID.String(), serverID.String()},
			wantGrouped: true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			for _, fragment := range test.wantContains {
				if !strings.Contains(test.plan.query, fragment) {
					t.Errorf("query missing %q:\n%s", fragment, test.plan.query)
				}
			}
			if !reflect.DeepEqual(test.plan.args, test.wantArgs) {
				t.Errorf("args = %#v, want %#v", test.plan.args, test.wantArgs)
			}
			if test.plan.grouped != test.wantGrouped {
				t.Errorf("grouped = %v, want %v", test.plan.grouped, test.wantGrouped)
			}
		})
	}
}

func TestInstantQueryPlanning(t *testing.T) {
	t.Parallel()

	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000020")
	groupID := uuid.MustParse("00000000-0000-0000-0000-000000000021")
	plan := planInstantQuery(metricRegistry["server.player_count"], InstantParams{
		NetworkID:      networkID,
		Metric:         "server.player_count",
		GroupBy:        "server_group_id",
		ServerGroupIDs: []uuid.UUID{groupID},
	}, "SETTINGS marker")

	for _, fragment := range []string{
		"anyLast(Value) as value",
		"Attributes['group_id'] as group_label",
		"WHERE Attributes['group_id'] IN (?)",
		" GROUP BY group_label",
		"SETTINGS marker",
	} {
		if !strings.Contains(plan.query, fragment) {
			t.Errorf("query missing %q:\n%s", fragment, plan.query)
		}
	}
	wantArgs := []any{networkID.String(), "server.player_count", groupID.String()}
	if !reflect.DeepEqual(plan.args, wantArgs) {
		t.Errorf("args = %#v, want %#v", plan.args, wantArgs)
	}
	if !plan.grouped {
		t.Error("grouped = false, want true")
	}
}

func TestShouldUseHourlyView(t *testing.T) {
	t.Parallel()

	withView := metricRegistry["server.player_count"]
	withoutView := metricRegistry["server.online_count"]
	tests := []struct {
		name      string
		info      metricInfo
		timeRange time.Duration
		want      bool
	}{
		{name: "below threshold", info: withView, timeRange: 12*time.Hour - time.Nanosecond},
		{name: "at threshold", info: withView, timeRange: 12 * time.Hour},
		{name: "above threshold", info: withView, timeRange: 12*time.Hour + time.Nanosecond, want: true},
		{name: "no view", info: withoutView, timeRange: 24 * time.Hour},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := shouldUseHourlyView(test.info, test.timeRange); got != test.want {
				t.Fatalf("shouldUseHourlyView() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestReadSeriesRowsMapsGroupedResults(t *testing.T) {
	t.Parallel()

	first := time.Date(2026, time.July, 28, 8, 0, 0, 0, time.UTC)
	second := first.Add(time.Minute)
	rows := &fakeMetricRows{data: [][]any{
		{first, 2.0, "zeta"},
		{first, 1.0, "alpha"},
		{second, 3.0, "zeta"},
	}}

	got, err := readSeriesRows(rows, "server.player_count", "server_group_name", true)
	if err != nil {
		t.Fatalf("readSeriesRows() error = %v", err)
	}
	want := []Series{
		{
			Metric: "server.player_count",
			Labels: map[string]string{"server_group_name": "alpha"},
			Points: []DataPoint{{Timestamp: first, Value: 1}},
		},
		{
			Metric: "server.player_count",
			Labels: map[string]string{"server_group_name": "zeta"},
			Points: []DataPoint{
				{Timestamp: first, Value: 2},
				{Timestamp: second, Value: 3},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readSeriesRows() = %#v, want %#v", got, want)
	}
	if !rows.closed {
		t.Error("rows were not closed")
	}
}

func TestReadSampleRowsMapsUngroupedAndGroupedResults(t *testing.T) {
	t.Parallel()

	timestamp := time.Date(2026, time.July, 28, 8, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		grouped bool
		data    [][]any
		want    []Sample
		groupBy string
		metric  string
	}{
		{
			name:   "ungrouped",
			data:   [][]any{{4.0, timestamp}},
			metric: "network.server_count",
			want: []Sample{{
				Metric:    "network.server_count",
				Labels:    map[string]string{},
				Value:     4,
				Timestamp: timestamp,
			}},
		},
		{
			name:    "grouped",
			grouped: true,
			data:    [][]any{{7.0, timestamp, "lobby"}},
			groupBy: "server_type",
			metric:  "server.player_count",
			want: []Sample{{
				Metric:    "server.player_count",
				Labels:    map[string]string{"server_type": "lobby"},
				Value:     7,
				Timestamp: timestamp,
			}},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			rows := &fakeMetricRows{data: test.data}
			got, err := readSampleRows(rows, test.metric, test.groupBy, test.grouped)
			if err != nil {
				t.Fatalf("readSampleRows() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("readSampleRows() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestReadSeriesRowsJoinsScanAndCloseErrors(t *testing.T) {
	t.Parallel()

	scanErr := errors.New("scan")
	closeErr := errors.New("close")
	rows := &fakeMetricRows{
		data:     [][]any{{time.Time{}, 1.0}},
		scanErr:  scanErr,
		closeErr: closeErr,
	}

	_, err := readSeriesRows(rows, "server.player_count", "", false)
	if !errors.Is(err, scanErr) {
		t.Errorf("error = %v, want wrapping scan error", err)
	}
	if !errors.Is(err, closeErr) {
		t.Errorf("error = %v, want wrapping close error", err)
	}
}

type fakeMetricRows struct {
	data     [][]any
	current  int
	scanErr  error
	rowsErr  error
	closeErr error
	closed   bool
}

func (r *fakeMetricRows) Next() bool {
	if r.current >= len(r.data) {
		return false
	}
	r.current++
	return r.current <= len(r.data)
}

func (r *fakeMetricRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.current-1]
	if len(dest) != len(row) {
		return errors.New("unexpected destination count")
	}
	for i, value := range row {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}

func (r *fakeMetricRows) Err() error {
	return r.rowsErr
}

func (r *fakeMetricRows) Close() error {
	r.closed = true
	return r.closeErr
}
