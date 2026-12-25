package server

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clickhouse"
	"controller-v2/internal/db"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/encoding/protowire"
)

func encodeLogMessage(timestamp int64, sequence uint64, traceID string, message string) []byte {
	var data []byte
	data = protowire.AppendTag(data, 1, protowire.VarintType)
	data = protowire.AppendVarint(data, uint64(timestamp))
	data = protowire.AppendTag(data, 2, protowire.VarintType)
	data = protowire.AppendVarint(data, sequence)
	data = protowire.AppendTag(data, 3, protowire.BytesType)
	data = protowire.AppendBytes(data, []byte(traceID))
	data = protowire.AppendTag(data, 4, protowire.BytesType)
	data = protowire.AppendBytes(data, []byte(message))
	return data
}

func TestParseLogMessageParsesWireFormat(t *testing.T) {
	data := encodeLogMessage(1700000000, 42, "trace-123", "hello from server")

	// Ensure unknown fields are skipped safely.
	data = protowire.AppendTag(data, 9, protowire.VarintType)
	data = protowire.AppendVarint(data, 999)

	parsed, ok := parseLogMessage(data)

	assert.True(t, ok)
	assert.NotNil(t, parsed)
	assert.Equal(t, int64(1700000000), parsed.Timestamp)
	assert.Equal(t, uint64(42), parsed.Sequence)
	assert.Equal(t, "trace-123", parsed.TraceID)
	assert.Equal(t, "hello from server", parsed.Message)
}

func TestNormalizeLogMessageFormats(t *testing.T) {
	fallbackTime := time.Date(2026, time.July, 29, 10, 11, 12, 13, time.UTC)
	structuredTime := time.Unix(0, time.Date(2025, time.January, 2, 3, 4, 5, 6, time.UTC).UnixNano())
	structured := encodeLogMessage(structuredTime.UnixNano(), 42, "trace-123", "WARN structured")

	missingMessage := protowire.AppendTag(nil, 1, protowire.VarintType)
	missingMessage = protowire.AppendVarint(missingMessage, uint64(structuredTime.UnixNano()))
	wrongMessageWireType := protowire.AppendTag(nil, 4, protowire.VarintType)
	wrongMessageWireType = protowire.AppendVarint(wrongMessageWireType, 12)
	truncatedMessage := protowire.AppendTag(nil, 4, protowire.BytesType)
	truncatedMessage = protowire.AppendVarint(truncatedMessage, 10)
	truncatedMessage = append(truncatedMessage, "short"...)

	tests := []struct {
		name       string
		data       []byte
		want       normalizedLogMessage
		structured bool
	}{
		{
			name: "structured protobuf",
			data: structured,
			want: normalizedLogMessage{
				timestamp: structuredTime,
				sequence:  42,
				traceID:   "trace-123",
				severity:  "WARN",
				message:   "WARN structured",
				proto:     true,
			},
			structured: true,
		},
		{
			name:       "plain text",
			data:       []byte("INFO plain"),
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "INFO", message: "INFO plain"},
			structured: false,
		},
		{
			name:       "json remains plain text",
			data:       []byte(`{"level":"ERROR","message":"json"}`),
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "ERROR", message: `{"level":"ERROR","message":"json"}`},
			structured: false,
		},
		{
			name:       "empty payload remains plain text",
			data:       []byte{},
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "INFO", message: ""},
			structured: false,
		},
		{
			name:       "protobuf without message falls back unchanged",
			data:       missingMessage,
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "INFO", message: string(missingMessage)},
			structured: false,
		},
		{
			name:       "wrong message wire type falls back unchanged",
			data:       wrongMessageWireType,
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "INFO", message: string(wrongMessageWireType)},
			structured: false,
		},
		{
			name:       "truncated message falls back unchanged",
			data:       truncatedMessage,
			want:       normalizedLogMessage{timestamp: fallbackTime, severity: "INFO", message: string(truncatedMessage)},
			structured: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := normalizeStructuredLogMessage(tt.data)
			if !ok {
				got = normalizePlainLogMessage(tt.data, fallbackTime)
			}

			assert.Equal(t, tt.structured, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDetermineSeverityPrecedence(t *testing.T) {
	tests := []struct {
		message string
		want    string
	}{
		{message: "debug details", want: "DEBUG"},
		{message: "INFO startup", want: "INFO"},
		{message: "warning: retry", want: "WARN"},
		{message: "fatal panic error", want: "ERROR"},
		{message: "debug then warn", want: "WARN"},
		{message: "warn then error", want: "ERROR"},
		{message: "informational debug", want: "INFO"},
		{message: "unclassified message", want: "INFO"},
	}

	for _, tt := range tests {
		t.Run(tt.message, func(t *testing.T) {
			assert.Equal(t, tt.want, determineSeverity(tt.message))
		})
	}
}

func TestLogsScopedRequestHandleRecordsEffectsInOrder(t *testing.T) {
	networkID := uuid.New()
	serverID := uuid.New()
	serverGroupID := uuid.New().String()
	persistentServerID := uuid.New().String()
	serverhostID := uuid.New().String()
	scope, err := networkscope.NewFactory(nil, nil).ForNetwork(networkID.String())
	require.NoError(t, err)

	metadata := &cache.ServerMetadata{
		ServerID:             serverID.String(),
		ServerName:           "lobby-1",
		ServerType:           "LOBBY",
		NumericalID:          12,
		Tags:                 []string{"production", "lobby"},
		NetworkID:            networkID.String(),
		NetworkName:          "network",
		ServerGroupID:        &serverGroupID,
		ServerGroupName:      "lobbies",
		PersistentServerID:   &persistentServerID,
		PersistentServerName: "persistent-lobby",
		ServerhostID:         &serverhostID,
		ServerhostName:       "host-1",
	}
	timestamp := time.Date(2026, time.July, 29, 10, 11, 12, 13, time.UTC)
	event := wideevent.NewNATSEvent("subject", "queue")
	ctx := wideevent.WithEvent(t.Context(), event)
	var effects []string
	var written clickhouse.LogEntry

	request := logsScopedRequest{
		scope: scope,
		metadataLookup: func(
			context.Context,
			networkscope.NetworkScope,
			cache.MetadataStore,
			uuid.UUID,
			*db.Server,
		) *cache.ServerMetadata {
			effects = append(effects, "metadata")
			return metadata
		},
		now: func() time.Time {
			effects = append(effects, "clock")
			return timestamp
		},
		recordEvent: func(ctx context.Context, data logEventData) {
			effects = append(effects, "event")
			recordLogEvent(ctx, data)
		},
		writeLog: func(entry clickhouse.LogEntry) {
			effects = append(effects, "write")
			assert.Equal(t, "ServerLogEntry", event.MessageType)
			written = entry
		},
	}

	err = request.handle(ctx, serverID.String(), []byte("WARN plain log"))

	require.NoError(t, err)
	assert.Equal(t, []string{"metadata", "clock", "event", "write"}, effects)
	assert.Equal(t, clickhouse.LogEntry{
		NetworkID:            networkID,
		NetworkName:          "network",
		ServerID:             serverID,
		ServerGroupID:        uuidPointer(serverGroupID),
		ServerGroupName:      "lobbies",
		PersistentServerID:   uuidPointer(persistentServerID),
		PersistentServerName: "persistent-lobby",
		ServerName:           "lobby-1",
		ServerType:           "LOBBY",
		NumericalID:          12,
		Tags:                 []string{"production", "lobby"},
		ServerhostID:         uuidPointer(serverhostID),
		ServerhostName:       "host-1",
		Timestamp:            timestamp,
		Severity:             "WARN",
		Message:              "WARN plain log",
	}, written)
	assert.Equal(t, networkID.String(), event.NetworkID)
	assert.Equal(t, serverID.String(), event.ServerID)
	assert.Equal(t, serverGroupID, event.ServerGroupID)
	assert.Equal(t, persistentServerID, event.PersistentServerID)
	assert.Equal(t, serverhostID, event.ServerhostID)
	assertLogEventFields(t, event, map[string]any{
		"log_proto":    false,
		"log_sequence": uint64(0),
		"log_severity": "WARN",
	})
}

func TestLogsScopedRequestHandleStructuredMessageKeepsSenderTime(t *testing.T) {
	networkID := uuid.New()
	serverID := uuid.New()
	scope, err := networkscope.NewFactory(nil, nil).ForNetwork(networkID.String())
	require.NoError(t, err)

	metadata := &cache.ServerMetadata{NetworkID: networkID.String(), ServerID: serverID.String()}
	timestamp := time.Date(2026, time.July, 29, 10, 11, 12, 13, time.UTC)
	event := wideevent.NewNATSEvent("subject", "queue")
	var effects []string
	var written clickhouse.LogEntry
	request := logsScopedRequest{
		scope: scope,
		metadataLookup: func(
			context.Context,
			networkscope.NetworkScope,
			cache.MetadataStore,
			uuid.UUID,
			*db.Server,
		) *cache.ServerMetadata {
			effects = append(effects, "metadata")
			return metadata
		},
		now: func() time.Time {
			effects = append(effects, "clock")
			return timestamp.Add(time.Minute)
		},
		recordEvent: func(ctx context.Context, data logEventData) {
			effects = append(effects, "event")
			recordLogEvent(ctx, data)
		},
		writeLog: func(entry clickhouse.LogEntry) {
			effects = append(effects, "write")
			written = entry
		},
	}

	err = request.handle(
		wideevent.WithEvent(t.Context(), event),
		serverID.String(),
		encodeLogMessage(timestamp.UnixNano(), 99, "trace-id", "ERROR structured"),
	)

	require.NoError(t, err)
	assert.Equal(t, []string{"metadata", "clock", "event", "write"}, effects)
	assert.Equal(t, time.Unix(0, timestamp.UnixNano()), written.Timestamp)
	assert.Equal(t, uint64(99), written.Sequence)
	assert.Equal(t, "trace-id", written.TraceID)
	assert.Equal(t, "ERROR", written.Severity)
	assert.Equal(t, "ERROR structured", written.Message)
	assertLogEventFields(t, event, map[string]any{
		"log_proto":    true,
		"log_sequence": uint64(99),
		"log_severity": "ERROR",
		"log_trace_id": "trace-id",
	})
}

func TestLogsScopedRequestHandleReplacesTimeOfWrongSenderClock(t *testing.T) {
	receivedAt := time.Date(2026, time.July, 29, 10, 11, 12, 0, time.UTC)
	tests := []struct {
		name       string
		senderTime time.Time
		stored     time.Time
	}{
		{"one hour behind", receivedAt.Add(-time.Hour), receivedAt.Add(-time.Hour)},
		{"one hour ahead", receivedAt.Add(time.Hour), receivedAt.Add(time.Hour)},
		{"more than one hour behind", receivedAt.Add(-time.Hour - time.Second), receivedAt},
		{"more than one hour ahead", receivedAt.Add(time.Hour + time.Second), receivedAt},
		{"earliest possible time", time.Unix(0, math.MinInt64), receivedAt},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			networkID := uuid.New()
			serverID := uuid.New()
			scope, err := networkscope.NewFactory(nil, nil).ForNetwork(networkID.String())
			require.NoError(t, err)

			var written clickhouse.LogEntry
			request := logsScopedRequest{
				scope: scope,
				metadataLookup: func(
					context.Context,
					networkscope.NetworkScope,
					cache.MetadataStore,
					uuid.UUID,
					*db.Server,
				) *cache.ServerMetadata {
					return &cache.ServerMetadata{NetworkID: networkID.String(), ServerID: serverID.String()}
				},
				now:         func() time.Time { return receivedAt },
				recordEvent: func(context.Context, logEventData) {},
				writeLog:    func(entry clickhouse.LogEntry) { written = entry },
			}

			err = request.handle(t.Context(), serverID.String(), encodeLogMessage(test.senderTime.UnixNano(), 1, "", "line"))

			require.NoError(t, err)
			assert.WithinDuration(t, test.stored, written.Timestamp, 0)
			assert.Equal(t, "line", written.Message)
		})
	}
}

func TestLogsScopedRequestHandleStopsAfterFailure(t *testing.T) {
	networkID := uuid.New()
	serverID := uuid.New()
	scope, err := networkscope.NewFactory(nil, nil).ForNetwork(networkID.String())
	require.NoError(t, err)

	tests := []struct {
		name        string
		serverID    string
		metadata    *cache.ServerMetadata
		writer      bool
		wantError   string
		wantEffects []string
	}{
		{
			name:        "invalid server ID",
			serverID:    "not-a-uuid",
			metadata:    &cache.ServerMetadata{NetworkID: networkID.String()},
			writer:      true,
			wantError:   `parse server ID "not-a-uuid": invalid UUID length: 10`,
			wantEffects: nil,
		},
		{
			name:        "missing metadata",
			serverID:    serverID.String(),
			metadata:    nil,
			writer:      true,
			wantError:   fmt.Sprintf("missing server metadata for %s", serverID),
			wantEffects: []string{"metadata"},
		},
		{
			name:        "wrong network",
			serverID:    serverID.String(),
			metadata:    &cache.ServerMetadata{NetworkID: uuid.New().String()},
			writer:      true,
			wantError:   fmt.Sprintf("server %s does not belong to network %s", serverID, networkID),
			wantEffects: []string{"metadata"},
		},
		{
			name:        "missing writer",
			serverID:    serverID.String(),
			metadata:    &cache.ServerMetadata{NetworkID: networkID.String()},
			writer:      false,
			wantError:   "batch writer not configured",
			wantEffects: []string{"metadata"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var effects []string
			event := wideevent.NewNATSEvent("subject", "queue")
			request := logsScopedRequest{
				scope: scope,
				metadataLookup: func(
					context.Context,
					networkscope.NetworkScope,
					cache.MetadataStore,
					uuid.UUID,
					*db.Server,
				) *cache.ServerMetadata {
					effects = append(effects, "metadata")
					return tt.metadata
				},
				now: func() time.Time {
					effects = append(effects, "clock")
					return time.Now()
				},
				recordEvent: func(context.Context, logEventData) {
					effects = append(effects, "event")
				},
			}
			if tt.writer {
				request.writeLog = func(clickhouse.LogEntry) {
					effects = append(effects, "write")
				}
			}

			err := request.handle(
				wideevent.WithEvent(t.Context(), event),
				tt.serverID,
				[]byte("plain"),
			)

			require.EqualError(t, err, tt.wantError)
			assert.Equal(t, tt.wantEffects, effects)
			assert.Empty(t, event.MessageType)
			assert.Empty(t, event.NetworkID)
			assert.Empty(t, event.ServerID)
		})
	}
}

func FuzzParseLogMessage(f *testing.F) {
	f.Add(encodeLogMessage(1700000000, 42, "trace-123", "hello"))
	f.Add([]byte(`{"level":"INFO","message":"hello"}`))
	f.Add([]byte{0x22, 0xff})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		parsed, ok := parseLogMessage(data)
		if ok {
			require.NotNil(t, parsed)
		} else {
			assert.Nil(t, parsed)
		}
	})
}

func uuidPointer(value string) *uuid.UUID {
	parsed := uuid.MustParse(value)
	return &parsed
}

func assertLogEventFields(t *testing.T, event *wideevent.WideEvent, want map[string]any) {
	t.Helper()

	fields := make(map[string]any)
	for _, field := range event.ToFields() {
		switch field.Type {
		case zapcore.BoolType:
			fields[field.Key] = field.Integer == 1
		case zapcore.Uint64Type:
			fields[field.Key] = uint64(field.Integer)
		case zapcore.StringType:
			fields[field.Key] = field.String
		default:
			continue
		}
	}

	for key, value := range want {
		assert.Equal(t, value, fields[key], key)
	}
}
