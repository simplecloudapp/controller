package web

import (
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"controller-v2/internal/clickhouse"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	metricsLogsStreamNetworkID = "15000000-0000-0000-0000-000000000031"
	metricsLogsStreamServerID  = "25000000-0000-0000-0000-000000000031"
	metricsLogsStreamGroupID   = "35000000-0000-0000-0000-000000000031"
	metricsLogsStreamPersistID = "45000000-0000-0000-0000-000000000031"
	metricsLogsStreamHostID    = "55000000-0000-0000-0000-000000000031"
)

func TestBuildMetricsLogsStreamDecisionConstructsBackendParams(t *testing.T) {
	networkID := uuid.MustParse(metricsLogsStreamNetworkID)
	cursorTime := time.Date(2032, time.June, 7, 8, 9, 10, 11, time.UTC)
	lastEventID := formatLogCursor(cursorTime, 42, uuid.MustParse(metricsLogsStreamServerID))
	query := url.Values{
		"server_ids":            {metricsLogsStreamServerID},
		"server_group_ids":      {metricsLogsStreamGroupID},
		"persistent_server_ids": {metricsLogsStreamPersistID},
		"serverhost_ids":        {metricsLogsStreamHostID},
		"severities":            {"info, warn"},
		"tags":                  {"proxy, player"},
		"search":                {"joined"},
		"limit":                 {"25"},
	}

	decision, err := buildMetricsLogsStreamDecision(networkID, query, lastEventID)

	require.NoError(t, err)
	assert.False(t, decision.startFromNow)
	assert.Equal(t, clickhouse.LogQueryParams{
		NetworkID:           networkID,
		ServerIDs:           []uuid.UUID{uuid.MustParse(metricsLogsStreamServerID)},
		ServerGroupIDs:      []uuid.UUID{uuid.MustParse(metricsLogsStreamGroupID)},
		PersistentServerIDs: []uuid.UUID{uuid.MustParse(metricsLogsStreamPersistID)},
		ServerhostIDs:       []uuid.UUID{uuid.MustParse(metricsLogsStreamHostID)},
		Severities:          []string{"INFO", "WARN"},
		Tags:                []string{"PROXY", "PLAYER"},
		Search:              "joined",
		Limit:               25,
		Cursor: &clickhouse.LogCursor{
			Timestamp: cursorTime,
			Sequence:  42,
			ServerID:  uuid.MustParse(metricsLogsStreamServerID),
		},
		Order: "asc",
	}, decision.params)
}

func TestBuildMetricsLogsStreamDecisionStartsFromNowWithoutValidCursor(t *testing.T) {
	networkID := uuid.MustParse(metricsLogsStreamNetworkID)

	for _, lastEventID := range []string{"", "invalid"} {
		t.Run(lastEventID, func(t *testing.T) {
			decision, err := buildMetricsLogsStreamDecision(networkID, url.Values{}, lastEventID)

			require.NoError(t, err)
			assert.True(t, decision.startFromNow)
			assert.Nil(t, decision.params.Cursor)
			assert.Equal(t, "asc", decision.params.Order)
		})
	}
}

func TestBuildMetricsLogsStreamDecisionPreservesQueryErrors(t *testing.T) {
	networkID := uuid.MustParse(metricsLogsStreamNetworkID)
	tests := []struct {
		param string
		want  string
	}{
		{param: "server_ids", want: "invalid server_ids: invalid UUID length: 7"},
		{param: "server_group_ids", want: "invalid server_group_ids: invalid UUID length: 7"},
		{param: "persistent_server_ids", want: "invalid persistent_server_ids: invalid UUID length: 7"},
		{param: "serverhost_ids", want: "invalid serverhost_ids: invalid UUID length: 7"},
		{param: "limit", want: `invalid limit: strconv.Atoi: parsing "invalid": invalid syntax`},
	}

	for _, test := range tests {
		t.Run(test.param, func(t *testing.T) {
			_, err := buildMetricsLogsStreamDecision(
				networkID,
				url.Values{test.param: {"invalid"}},
				"",
			)

			require.EqualError(t, err, test.want)
		})
	}
}

func TestWriteMetricsLogEntriesFormatsSSEAndSuppressesDuplicates(t *testing.T) {
	serverID := uuid.MustParse(metricsLogsStreamServerID)
	entry := clickhouse.LogEntry{
		Timestamp: time.Date(2032, time.June, 7, 8, 9, 10, 11, time.UTC),
		Sequence:  42,
		ServerID:  serverID,
		Severity:  "INFO",
		Message:   "player joined",
	}
	writer := httptest.NewRecorder()
	seenLogs := make(map[string]struct{})

	sentAny, writeOK := writeMetricsLogEntries(writer, []clickhouse.LogEntry{entry, entry}, seenLogs)

	assert.True(t, sentAny)
	assert.True(t, writeOK)
	assert.Len(t, seenLogs, 1)
	assert.Equal(
		t,
		"id: 2032-06-07T08:09:10.000000011Z|42|25000000-0000-0000-0000-000000000031\n"+
			"event: log\n"+
			"data: {\"timestamp\":\"2032-06-07T08:09:10.000000011Z\",\"sequence\":42,"+
			"\"server_id\":\"25000000-0000-0000-0000-000000000031\",\"server_name\":\"\","+
			"\"server_type\":\"\",\"numerical_id\":0,\"severity\":\"INFO\",\"message\":\"player joined\"}\n\n",
		writer.Body.String(),
	)

	secondWriter := httptest.NewRecorder()
	sentAny, writeOK = writeMetricsLogEntries(secondWriter, []clickhouse.LogEntry{entry}, seenLogs)
	assert.False(t, sentAny)
	assert.True(t, writeOK)
	assert.Empty(t, secondWriter.Body.String())
}
