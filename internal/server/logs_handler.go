package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/db"
	"controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protowire"
)

// ParsedLogMessage contains the decoded fields of a structured server log entry.
type ParsedLogMessage struct {
	Timestamp int64
	Sequence  uint64
	TraceID   string
	Message   string
}

func parseLogMessage(data []byte) (*ParsedLogMessage, bool) {
	msg := &ParsedLogMessage{}
	hasMessage := false

	for len(data) > 0 {
		fieldNum, wireType, n := protowire.ConsumeTag(data)
		if n < 0 {
			return nil, false
		}
		data = data[n:]

		var ok bool
		switch fieldNum {
		case 1: // timestamp (int64)
			var v uint64
			v, data, ok = consumeLogVarint(data, wireType)
			msg.Timestamp = int64(v)
		case 2: // sequence (uint64)
			var v uint64
			v, data, ok = consumeLogVarint(data, wireType)
			msg.Sequence = v
		case 3: // trace_id (string)
			var v []byte
			v, data, ok = consumeLogBytes(data, wireType)
			msg.TraceID = string(v)
		case 4: // message (string)
			var v []byte
			v, data, ok = consumeLogBytes(data, wireType)
			msg.Message = string(v)
			hasMessage = true
		default:
			data, ok = consumeUnknownLogField(data, fieldNum, wireType)
		}
		if !ok {
			return nil, false
		}
	}

	if !hasMessage {
		return nil, false
	}

	return msg, true
}

func consumeLogVarint(data []byte, wireType protowire.Type) (uint64, []byte, bool) {
	if wireType != protowire.VarintType {
		return 0, nil, false
	}
	value, n := protowire.ConsumeVarint(data)
	if n < 0 {
		return 0, nil, false
	}
	return value, data[n:], true
}

func consumeLogBytes(data []byte, wireType protowire.Type) ([]byte, []byte, bool) {
	if wireType != protowire.BytesType {
		return nil, nil, false
	}
	value, n := protowire.ConsumeBytes(data)
	if n < 0 {
		return nil, nil, false
	}
	return value, data[n:], true
}

func consumeUnknownLogField(data []byte, fieldNum protowire.Number, wireType protowire.Type) ([]byte, bool) {
	n := protowire.ConsumeFieldValue(fieldNum, wireType, data)
	if n < 0 {
		return nil, false
	}
	return data[n:], true
}

// maxSenderClockDifference is how far a log line's timestamp may be from the
// controller's clock before the controller's time replaces it. All networks share
// one ClickHouse batch, and ClickHouse rejects a batch that spans more than 100
// days, so one sender's dates could otherwise block every network's logs.
const maxSenderClockDifference = time.Hour

type normalizedLogMessage struct {
	timestamp time.Time
	sequence  uint64
	traceID   string
	severity  string
	message   string
	proto     bool
}

func normalizeStructuredLogMessage(data []byte) (normalizedLogMessage, bool) {
	message, ok := parseLogMessage(data)
	if !ok {
		return normalizedLogMessage{}, false
	}

	return normalizedLogMessage{
		timestamp: time.Unix(0, message.Timestamp),
		sequence:  message.Sequence,
		traceID:   message.TraceID,
		severity:  determineSeverity(message.Message),
		message:   message.Message,
		proto:     true,
	}, true
}

func normalizePlainLogMessage(data []byte, timestamp time.Time) normalizedLogMessage {
	message := string(data)
	return normalizedLogMessage{
		timestamp: timestamp,
		severity:  determineSeverity(message),
		message:   message,
	}
}

// LogsHandler subscribes to server logs and writes enriched entries to ClickHouse.
type LogsHandler struct {
	scopeFactory   networkscope.Factory
	metadataStore  cache.MetadataStore
	metadataLookup func(context.Context, networkscope.NetworkScope, cache.MetadataStore, uuid.UUID, *db.Server) *cache.ServerMetadata
	now            func() time.Time
	writeLog       func(clickhouse.LogEntry)
	recordEvent    func(context.Context, logEventData)
}

// NewLogsHandler creates a server log ingestion handler.
func NewLogsHandler(scopeFactory networkscope.Factory, batchWriter *clickhouse.BatchWriter, metadataStore cache.MetadataStore) *LogsHandler {
	handler := &LogsHandler{
		scopeFactory:   scopeFactory,
		metadataStore:  metadataStore,
		metadataLookup: GetOrFetchServerMetadata,
		now:            time.Now,
		recordEvent:    recordLogEvent,
	}
	if batchWriter != nil {
		handler.writeLog = batchWriter.Write
	}
	return handler
}

type logsScopedRequest struct {
	scope          networkscope.NetworkScope
	metadataStore  cache.MetadataStore
	metadataLookup func(context.Context, networkscope.NetworkScope, cache.MetadataStore, uuid.UUID, *db.Server) *cache.ServerMetadata
	now            func() time.Time
	writeLog       func(clickhouse.LogEntry)
	recordEvent    func(context.Context, logEventData)
}

func (l *logsScopedRequest) getServerMetadata(ctx context.Context, serverID uuid.UUID) *cache.ServerMetadata {
	return l.metadataLookup(ctx, l.scope, l.metadataStore, serverID, nil)
}

// SubscribeToLogs subscribes to the server log subject for a network.
func (l *LogsHandler) SubscribeToLogs(ctx context.Context, natsManager *nats.ConnectionManager, networkID string) error {
	ctx = normalizeContext(ctx)

	subject := fmt.Sprintf("%s.server.*.logs", networkID)

	_, err := natsManager.QueueSubscribe(subject, "controller-logs-handlers", wideevent.WrapNATSHandlerWithContext(ctx, subject, "controller-logs-handlers", "ingest_server_log", func(ctx context.Context, msg *natsgo.Msg) error {
		return l.dispatch(ctx, msg)
	}))

	return err
}

func (l *LogsHandler) dispatch(ctx context.Context, msg *natsgo.Msg) error {
	parts := strings.Split(msg.Subject, ".")
	if len(parts) != 4 || parts[1] != "server" || parts[3] != "logs" || parts[0] == "" || parts[2] == "" {
		return fmt.Errorf("invalid subject format: %s", msg.Subject)
	}
	networkIDFromSubject := parts[0]

	scope, err := l.scopeFactory.ForNetwork(networkIDFromSubject)
	if err != nil {
		return err
	}
	scoped := logsScopedRequest{
		scope:          scope,
		metadataStore:  l.metadataStore,
		metadataLookup: l.metadataLookup,
		now:            l.now,
		writeLog:       l.writeLog,
		recordEvent:    l.recordEvent,
	}
	return scoped.handle(ctx, parts[2], msg.Data)
}

func (l *logsScopedRequest) handle(ctx context.Context, serverIDStr string, data []byte) error {
	serverID, err := uuid.Parse(serverIDStr)
	if err != nil {
		return fmt.Errorf("parse server ID %q: %w", serverIDStr, err)
	}

	metadata := l.getServerMetadata(ctx, serverID)

	if metadata == nil {
		return fmt.Errorf("missing server metadata for %s", serverID)
	}
	if metadata.NetworkID != l.scope.NetworkID() {
		return fmt.Errorf("server %s does not belong to network %s", serverID, l.scope.NetworkID())
	}

	if l.writeLog == nil {
		return fmt.Errorf("batch writer not configured")
	}

	receivedAt := l.now()
	message, ok := normalizeStructuredLogMessage(data)
	if !ok {
		message = normalizePlainLogMessage(data, receivedAt)
	}
	clockDifference := message.timestamp.Sub(receivedAt).Abs()
	if clockDifference > maxSenderClockDifference {
		message.timestamp = receivedAt
	}

	eventData := newLogEventData(metadata, message)
	entry := newLogEntry(metadata, message)
	l.recordEvent(ctx, eventData)
	l.writeLog(entry)
	return nil
}

func newLogEntry(metadata *cache.ServerMetadata, message normalizedLogMessage) clickhouse.LogEntry {
	networkID, _ := uuid.Parse(metadata.NetworkID)
	serverUUID, _ := uuid.Parse(metadata.ServerID)

	return clickhouse.LogEntry{
		NetworkID:            networkID,
		NetworkName:          metadata.NetworkName,
		ServerID:             serverUUID,
		ServerGroupID:        parseOptionalUUID(metadata.ServerGroupID),
		ServerGroupName:      metadata.ServerGroupName,
		PersistentServerID:   parseOptionalUUID(metadata.PersistentServerID),
		PersistentServerName: metadata.PersistentServerName,
		ServerName:           metadata.ServerName,
		ServerType:           metadata.ServerType,
		NumericalID:          metadata.NumericalID,
		Tags:                 metadata.Tags,
		ServerhostID:         parseOptionalUUID(metadata.ServerhostID),
		ServerhostName:       metadata.ServerhostName,
		Timestamp:            message.timestamp,
		Sequence:             message.sequence,
		TraceID:              message.traceID,
		Severity:             message.severity,
		Message:              message.message,
	}
}

func parseOptionalUUID(value *string) *uuid.UUID {
	if value == nil {
		return nil
	}
	parsed, _ := uuid.Parse(*value)
	return &parsed
}

type logEventData struct {
	networkID          string
	serverID           string
	serverGroupID      string
	persistentServerID string
	serverhostID       string
	severity           string
	sequence           uint64
	traceID            string
	proto              bool
}

func newLogEventData(metadata *cache.ServerMetadata, message normalizedLogMessage) logEventData {
	return logEventData{
		networkID:          metadata.NetworkID,
		serverID:           metadata.ServerID,
		serverGroupID:      derefString(metadata.ServerGroupID),
		persistentServerID: derefString(metadata.PersistentServerID),
		serverhostID:       derefString(metadata.ServerhostID),
		severity:           message.severity,
		sequence:           message.sequence,
		traceID:            message.traceID,
		proto:              message.proto,
	}
}

func recordLogEvent(ctx context.Context, data logEventData) {
	event := wideevent.FromContext(ctx)
	if event == nil {
		return
	}
	event.MessageType = "ServerLogEntry"
	event.NetworkID = data.networkID
	event.ServerID = data.serverID
	event.ServerGroupID = data.serverGroupID
	event.PersistentServerID = data.persistentServerID
	event.ServerhostID = data.serverhostID
	event.Add(
		zap.String("log_severity", data.severity),
		zap.Uint64("log_sequence", data.sequence),
		zap.Bool("log_proto", data.proto),
	)
	if data.traceID != "" {
		event.Add(zap.String("log_trace_id", data.traceID))
	}
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		panic("nil context")
	}
	return ctx
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func determineSeverity(message string) string {
	lowerMsg := strings.ToLower(message)

	switch {
	case strings.Contains(lowerMsg, "error") || strings.Contains(lowerMsg, "fatal") || strings.Contains(lowerMsg, "panic"):
		return "ERROR"
	case strings.Contains(lowerMsg, "warn"):
		return "WARN"
	case strings.Contains(lowerMsg, "info"):
		return "INFO"
	case strings.Contains(lowerMsg, "debug"):
		return "DEBUG"
	default:
		return "INFO"
	}
}
