package clickhouse

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

func TestBuildLogQueryTimestampPlaceholders(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000001")

	tests := []struct {
		name             string
		from             *time.Time
		to               *time.Time
		wantPrewhere     string
		wantNetworkWhere string
		wantArgs         []any
	}{
		{
			name:             "no timestamps",
			wantNetworkWhere: "WHERE network_id = $1",
			wantArgs:         []any{networkID},
		},
		{
			name:             "from only",
			from:             &from,
			wantPrewhere:     "PREWHERE timestamp >= $1",
			wantNetworkWhere: "WHERE network_id = $2",
			wantArgs:         []any{from, networkID},
		},
		{
			name:             "to only",
			to:               &to,
			wantPrewhere:     "PREWHERE timestamp <= $1",
			wantNetworkWhere: "WHERE network_id = $2",
			wantArgs:         []any{to, networkID},
		},
		{
			name:             "both timestamps",
			from:             &from,
			to:               &to,
			wantPrewhere:     "PREWHERE timestamp >= $1 AND timestamp <= $2",
			wantNetworkWhere: "WHERE network_id = $3",
			wantArgs:         []any{from, to, networkID},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			query := buildLogQuery(LogQueryParams{
				NetworkID: networkID,
				From:      test.from,
				To:        test.to,
			}, "SETTINGS max_threads = 1")

			if !strings.Contains(query.statement, test.wantNetworkWhere) {
				t.Fatalf("query does not contain %q:\n%s", test.wantNetworkWhere, query.statement)
			}
			if test.wantPrewhere != "" && !strings.Contains(query.statement, test.wantPrewhere) {
				t.Fatalf("query does not contain %q:\n%s", test.wantPrewhere, query.statement)
			}
			if test.wantPrewhere == "" && strings.Contains(query.statement, "PREWHERE") {
				t.Fatalf("query unexpectedly contains PREWHERE:\n%s", query.statement)
			}
			if !reflect.DeepEqual(query.args, test.wantArgs) {
				t.Fatalf("args = %#v, want %#v", query.args, test.wantArgs)
			}
			if query.pageSize != 100 {
				t.Fatalf("page size = %d, want 100", query.pageSize)
			}
			if !strings.Contains(query.statement, "ORDER BY timestamp DESC, sequence DESC, server_id DESC") {
				t.Fatalf("query does not use descending default order:\n%s", query.statement)
			}
			if !strings.Contains(query.statement, "LIMIT 101") {
				t.Fatalf("query does not request the default page plus one row:\n%s", query.statement)
			}
		})
	}
}

func TestBuildLogQueryFilterAndCursorOrdering(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	serverID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	serverGroupID := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	persistentServerID := uuid.MustParse("00000000-0000-0000-0000-000000000004")
	serverhostID := uuid.MustParse("00000000-0000-0000-0000-000000000005")
	cursorServerID := uuid.MustParse("00000000-0000-0000-0000-000000000006")
	cursor := LogCursor{
		Timestamp: to,
		Sequence:  42,
		ServerID:  cursorServerID,
	}

	query := buildLogQuery(LogQueryParams{
		NetworkID:           networkID,
		ServerIDs:           []uuid.UUID{serverID},
		ServerGroupIDs:      []uuid.UUID{serverGroupID},
		PersistentServerIDs: []uuid.UUID{persistentServerID},
		ServerhostIDs:       []uuid.UUID{serverhostID},
		Severities:          []string{"info", "error"},
		Tags:                []string{"proxy", "lobby"},
		Search:              "connected",
		From:                &from,
		To:                  &to,
		Limit:               2000,
		Cursor:              &cursor,
		Order:               "asc",
	}, "SETTINGS max_threads = 2")

	wantWhere := "WHERE network_id = $3" +
		" AND server_id IN $4" +
		" AND server_group_id IN $5" +
		" AND persistent_server_id IN $6" +
		" AND serverhost_id IN $7" +
		" AND severity IN $8" +
		" AND hasAny(tags, $9)" +
		" AND positionCaseInsensitive(message, $10) > 0" +
		" AND (timestamp > $11 OR (timestamp = $11 AND sequence > $12)" +
		" OR (timestamp = $11 AND sequence = $12 AND server_id > $13))"
	if !strings.Contains(query.statement, wantWhere) {
		t.Fatalf("query WHERE clause does not preserve filter ordering:\n%s", query.statement)
	}

	wantArgs := []any{
		from,
		to,
		networkID,
		[]uuid.UUID{serverID},
		[]uuid.UUID{serverGroupID},
		[]uuid.UUID{persistentServerID},
		[]uuid.UUID{serverhostID},
		[]string{"info", "error"},
		[]string{"proxy", "lobby"},
		"connected",
		cursor.Timestamp,
		cursor.Sequence,
		cursor.ServerID,
	}
	if !reflect.DeepEqual(query.args, wantArgs) {
		t.Fatalf("args = %#v, want %#v", query.args, wantArgs)
	}
	if query.pageSize != 1000 {
		t.Fatalf("page size = %d, want 1000", query.pageSize)
	}
	if !strings.Contains(query.statement, "ORDER BY timestamp ASC, sequence ASC, server_id ASC") {
		t.Fatalf("query does not use ascending order:\n%s", query.statement)
	}
	if !strings.Contains(query.statement, "LIMIT 1001") {
		t.Fatalf("query does not request the maximum page plus one row:\n%s", query.statement)
	}
	if !strings.Contains(query.statement, "SETTINGS max_threads = 2") {
		t.Fatalf("query does not include settings:\n%s", query.statement)
	}
}

func TestBuildLogQueryCursorDefaultsToDescendingOrder(t *testing.T) {
	t.Parallel()

	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	cursor := LogCursor{
		Timestamp: time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC),
		Sequence:  42,
		ServerID:  uuid.MustParse("00000000-0000-0000-0000-000000000002"),
	}
	wantArgs := []any{networkID, cursor.Timestamp, cursor.Sequence, cursor.ServerID}
	wantCondition := "(timestamp < $2 OR (timestamp = $2 AND sequence < $3)" +
		" OR (timestamp = $2 AND sequence = $3 AND server_id < $4))"

	query := buildLogQuery(LogQueryParams{NetworkID: networkID, Cursor: &cursor}, "")

	if !strings.Contains(query.statement, wantCondition) {
		t.Fatalf("query does not contain %q:\n%s", wantCondition, query.statement)
	}
	if !reflect.DeepEqual(query.args, wantArgs) {
		t.Fatalf("args = %#v, want %#v", query.args, wantArgs)
	}
}

type logQueryRows struct {
	driver.Rows

	closeErr     error
	iterationErr error
	closed       bool
}

func (r *logQueryRows) Next() bool {
	return false
}

func (r *logQueryRows) Close() error {
	r.closed = true

	return r.closeErr
}

func (r *logQueryRows) Err() error {
	return r.iterationErr
}

type logQueryConn struct {
	driver.Conn

	rows driver.Rows
}

func (c *logQueryConn) Query(context.Context, string, ...any) (driver.Rows, error) {
	return c.rows, nil
}

func TestQueryLogsCloseErrors(t *testing.T) {
	t.Parallel()

	iterationErr := errors.New("iteration failed")
	closeErr := errors.New("close failed")

	tests := []struct {
		name             string
		iterationErr     error
		closeErr         error
		wantResult       bool
		wantIterationErr bool
		wantCloseErr     bool
	}{
		{
			name:       "success",
			wantResult: true,
		},
		{
			name:         "close error",
			closeErr:     closeErr,
			wantCloseErr: true,
		},
		{
			name:             "iteration error",
			iterationErr:     iterationErr,
			wantIterationErr: true,
		},
		{
			name:             "iteration and close errors",
			iterationErr:     iterationErr,
			closeErr:         closeErr,
			wantIterationErr: true,
			wantCloseErr:     true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			rows := &logQueryRows{
				closeErr:     test.closeErr,
				iterationErr: test.iterationErr,
			}
			repository := NewLogsRepository(&Client{conn: &logQueryConn{rows: rows}})

			result, err := repository.QueryLogs(context.Background(), LogQueryParams{})
			if (result != nil) != test.wantResult {
				t.Fatalf("result present = %t, want %t", result != nil, test.wantResult)
			}
			if errors.Is(err, iterationErr) != test.wantIterationErr {
				t.Fatalf(
					"errors.Is(err, iterationErr) = %t, want %t",
					errors.Is(err, iterationErr),
					test.wantIterationErr,
				)
			}
			if errors.Is(err, closeErr) != test.wantCloseErr {
				t.Fatalf("errors.Is(err, closeErr) = %t, want %t", errors.Is(err, closeErr), test.wantCloseErr)
			}
			if !rows.closed {
				t.Fatal("rows were not closed")
			}
		})
	}
}
