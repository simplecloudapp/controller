package web

import (
	"context"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/models"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// handleMetricsLogsQuery godoc
// @Summary Query logs with flexible filters
// @Description Query logs using POST body with array-based filters for maximum flexibility
// @Tags metrics
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param body body models.LogQueryRequest true "Query filters"
// @Success 200 {object} models.LogsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID query_logs
// @Router /v0/metrics/logs/query [post]
func (s *HTTPNetworkScopedRequest) handleMetricsLogsQuery(writer http.ResponseWriter, request *http.Request) {

	networkUUID, err := uuid.Parse(s.networkID)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid network ID format")
		return
	}

	if s.logsRepository == nil {
		respondWithError(writer, http.StatusServiceUnavailable, "Logs service not available")
		return
	}

	var req models.LogQueryRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	params := s.buildLogQueryParams(networkUUID, &req)

	result, err := s.logsRepository.QueryLogs(request.Context(), params)
	if err != nil {
		respondWithServiceError(writer, request, err, "Failed to query logs")
		return
	}

	response := s.convertLogQueryResult(result)
	respondWithJSON(writer, http.StatusOK, response)
}

// handleMetricsLogsStream godoc
// @Summary Stream logs in real-time via SSE
// @Description Server-Sent Events endpoint for real-time log streaming with filters
// @Tags metrics
// @Produce text/event-stream
// @Param X-Network-ID header string true "Network ID"
// @Param server_ids query string false "Comma-separated server IDs"
// @Param server_group_ids query string false "Comma-separated server group IDs"
// @Param persistent_server_ids query string false "Comma-separated persistent server IDs"
// @Param serverhost_ids query string false "Comma-separated serverhost IDs"
// @Param severities query string false "Comma-separated severities (ERROR, WARN, INFO, DEBUG)"
// @Param tags query string false "Comma-separated tags"
// @Param search query string false "Full-text search in messages"
// @Success 200 {string} string "SSE stream"
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID stream_logs
// @Router /v0/metrics/logs/stream [get]
func (s *HTTPNetworkScopedRequest) handleMetricsLogsStream(writer http.ResponseWriter, request *http.Request) {
	networkUUID, err := uuid.Parse(s.networkID)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid network ID format")
		return
	}

	if s.logsRepository == nil {
		respondWithError(writer, http.StatusServiceUnavailable, "Logs service not available")
		return
	}

	flusher, ok := writer.(http.Flusher)
	if !ok {
		respondWithError(writer, http.StatusInternalServerError, "Streaming not supported")
		return
	}

	// Disable the connection-level write deadline for this long-lived SSE response.
	// Global server WriteTimeout remains in effect for non-streaming endpoints.
	if err := http.NewResponseController(writer).SetWriteDeadline(time.Time{}); err != nil {
		respondWithInternalError(writer, err, "Streaming not supported")
		return
	}

	decision, err := buildMetricsLogsStreamDecision(
		networkUUID,
		request.URL.Query(),
		request.Header.Get("Last-Event-ID"),
	)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return
	}
	params := decision.params
	if decision.startFromNow {
		params.Cursor = &clickhouse.LogCursor{
			Timestamp: time.Now(),
			Sequence:  0,
			ServerID:  uuid.Nil,
		}
	}

	writer.Header().Set("Content-Type", "text/event-stream")
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("Connection", "keep-alive")
	writer.Header().Set("X-Accel-Buffering", "no")
	flusher.Flush()

	s.streamMetricsLogs(request, writer, flusher, params)
}

func (s *HTTPNetworkScopedRequest) streamMetricsLogs(
	request *http.Request,
	writer http.ResponseWriter,
	flusher http.Flusher,
	params clickhouse.LogQueryParams,
) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	params.Order = "asc"
	if params.Limit <= 0 {
		params.Limit = 100
	}

	ctx := request.Context()
	seenLogs := make(map[string]struct{})

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.pollMetricsLogs(ctx, writer, flusher, &params, &seenLogs) {
				return
			}
		}
	}
}

func (s *HTTPNetworkScopedRequest) pollMetricsLogs(
	ctx context.Context,
	writer http.ResponseWriter,
	flusher http.Flusher,
	params *clickhouse.LogQueryParams,
	seenLogs *map[string]struct{},
) bool {
	result, err := s.logsRepository.QueryLogs(ctx, *params)
	if err != nil {
		return writeMetricsLogStreamError(ctx, writer, flusher, err)
	}

	sentAny, writeOK := writeMetricsLogEntries(writer, result.Logs, *seenLogs)
	if !writeOK {
		return false
	}
	if sentAny {
		flusher.Flush()
	}
	if len(result.Logs) > 0 {
		params.Cursor = result.Cursor
	}

	// Limit seen logs cache size to prevent memory growth
	if len(*seenLogs) > 10000 {
		*seenLogs = make(map[string]struct{})
	}
	return true
}

func writeMetricsLogStreamError(
	ctx context.Context,
	writer http.ResponseWriter,
	flusher http.Flusher,
	streamErr error,
) bool {
	if ctx.Err() != nil {
		return false
	}
	if _, err := fmt.Fprintf(writer, "event: error\ndata: %s\n\n", streamErr.Error()); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func writeMetricsLogEntries(
	writer http.ResponseWriter,
	entries []clickhouse.LogEntry,
	seenLogs map[string]struct{},
) (bool, bool) {
	sentAny := false
	for _, entry := range entries {
		logHash := hashLogEntry(entry)
		if _, seen := seenLogs[logHash]; seen {
			continue
		}
		seenLogs[logHash] = struct{}{}

		data, err := json.Marshal(convertLogEntry(entry))
		if err != nil {
			continue
		}
		eventID := formatLogCursor(entry.Timestamp, entry.Sequence, entry.ServerID)
		if _, err = fmt.Fprintf(writer, "id: %s\nevent: log\ndata: %s\n\n", eventID, data); err != nil {
			return false, false
		}
		sentAny = true
	}
	return sentAny, true
}

func (s *HTTPNetworkScopedRequest) buildLogQueryParams(networkID uuid.UUID, req *models.LogQueryRequest) clickhouse.LogQueryParams {
	params := clickhouse.LogQueryParams{
		NetworkID:           networkID,
		ServerIDs:           req.ServerIDs,
		ServerGroupIDs:      req.ServerGroupIDs,
		PersistentServerIDs: req.PersistentServerIDs,
		ServerhostIDs:       req.ServerhostIDs,
		Severities:          req.Severities,
		Tags:                req.Tags,
		Search:              req.Search,
		From:                req.From,
		To:                  req.To,
		Limit:               req.Limit,
		Order:               req.Order,
	}

	if params.Order == "" {
		params.Order = "desc"
	}

	if req.Cursor != nil {
		params.Cursor = parseLogCursor(*req.Cursor)
	}

	return params
}

func parseStreamQueryParams(query url.Values, networkID uuid.UUID) (clickhouse.LogQueryParams, error) {
	params := clickhouse.LogQueryParams{
		NetworkID: networkID,
		Order:     "asc",
	}

	if serverIDs := query.Get("server_ids"); serverIDs != "" {
		ids, err := parseUUIDList(serverIDs)
		if err != nil {
			return params, fmt.Errorf("invalid server_ids: %w", err)
		}
		params.ServerIDs = ids
	}

	if groupIDs := query.Get("server_group_ids"); groupIDs != "" {
		ids, err := parseUUIDList(groupIDs)
		if err != nil {
			return params, fmt.Errorf("invalid server_group_ids: %w", err)
		}
		params.ServerGroupIDs = ids
	}

	if psIDs := query.Get("persistent_server_ids"); psIDs != "" {
		ids, err := parseUUIDList(psIDs)
		if err != nil {
			return params, fmt.Errorf("invalid persistent_server_ids: %w", err)
		}
		params.PersistentServerIDs = ids
	}

	if hostIDs := query.Get("serverhost_ids"); hostIDs != "" {
		ids, err := parseUUIDList(hostIDs)
		if err != nil {
			return params, fmt.Errorf("invalid serverhost_ids: %w", err)
		}
		params.ServerhostIDs = ids
	}

	if severities := getCSVQueryParam(query, "severities"); len(severities) > 0 {
		params.Severities = uppercaseStrings(severities)
	}

	if tags := getCSVQueryParam(query, "tags"); len(tags) > 0 {
		params.Tags = uppercaseStrings(tags)
	}

	params.Search = query.Get("search")

	if limitParam := query.Get("limit"); limitParam != "" {
		limit, err := strconv.Atoi(limitParam)
		if err != nil {
			return params, fmt.Errorf("invalid limit: %w", err)
		}
		params.Limit = limit
	}

	return params, nil
}

func parseUUIDList(s string) ([]uuid.UUID, error) {
	parts := splitCSVValues(s)
	result := make([]uuid.UUID, 0, len(parts))
	for _, part := range parts {
		id, err := uuid.Parse(part)
		if err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, nil
}

func formatLogCursor(timestamp time.Time, sequence uint64, serverID uuid.UUID) string {
	return fmt.Sprintf("%s|%d|%s", timestamp.Format(time.RFC3339Nano), sequence, serverID.String())
}

func parseLogCursor(s string) *clickhouse.LogCursor {
	parts := strings.Split(s, "|")

	// New format: timestamp|sequence|server_id
	if len(parts) == 3 {
		timestamp, err := time.Parse(time.RFC3339Nano, parts[0])
		if err != nil {
			return nil
		}
		sequence, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			return nil
		}
		serverID, err := uuid.Parse(parts[2])
		if err != nil {
			return nil
		}
		return &clickhouse.LogCursor{
			Timestamp: timestamp,
			Sequence:  sequence,
			ServerID:  serverID,
		}
	}

	// Backwards compat: timestamp|server_id
	if len(parts) == 2 {
		timestamp, err := time.Parse(time.RFC3339Nano, parts[0])
		if err != nil {
			return nil
		}
		serverID, err := uuid.Parse(parts[1])
		if err != nil {
			return nil
		}
		return &clickhouse.LogCursor{
			Timestamp: timestamp,
			Sequence:  0,
			ServerID:  serverID,
		}
	}

	return nil
}

func hashLogEntry(entry clickhouse.LogEntry) string {
	h := sha256.New()
	h.Write([]byte(entry.Timestamp.Format(time.RFC3339Nano)))
	_, _ = fmt.Fprintf(h, "%d", entry.Sequence)
	h.Write([]byte(entry.ServerID.String()))
	h.Write([]byte(entry.Message))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *HTTPNetworkScopedRequest) convertLogQueryResult(result *clickhouse.LogQueryResult) models.LogsResponse {
	logs := make([]models.LogEntry, len(result.Logs))
	for i, entry := range result.Logs {
		logs[i] = convertLogEntry(entry)
	}

	var cursor *string
	if result.Cursor != nil {
		cursorStr := formatLogCursor(result.Cursor.Timestamp, result.Cursor.Sequence, result.Cursor.ServerID)
		cursor = &cursorStr
	}

	return models.LogsResponse{
		Logs:    logs,
		Cursor:  cursor,
		HasMore: result.HasMore,
	}
}

func convertLogEntry(entry clickhouse.LogEntry) models.LogEntry {
	return models.LogEntry{
		Timestamp:            entry.Timestamp,
		Sequence:             entry.Sequence,
		TraceID:              entry.TraceID,
		ServerID:             entry.ServerID,
		ServerName:           entry.ServerName,
		ServerType:           entry.ServerType,
		NumericalID:          entry.NumericalID,
		ServerGroupID:        entry.ServerGroupID,
		ServerGroupName:      entry.ServerGroupName,
		PersistentServerID:   entry.PersistentServerID,
		PersistentServerName: entry.PersistentServerName,
		ServerhostID:         entry.ServerhostID,
		ServerhostName:       entry.ServerhostName,
		Tags:                 entry.Tags,
		Severity:             entry.Severity,
		Message:              entry.Message,
	}
}
