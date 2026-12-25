// Package clickhouse stores and queries server logs in ClickHouse.
package clickhouse

import (
	"context"
	"os"
	"strconv"
	"sync"
	"time"

	"controller-v2/internal/logger"

	"github.com/google/uuid"
)

// BatchWriter buffers log entries and periodically writes them to ClickHouse.
type BatchWriter struct {
	client        *Client
	buffer        []LogEntry
	mutex         sync.Mutex
	bufferSize    int
	flushInterval time.Duration
	stopCh        chan struct{}
	wg            sync.WaitGroup
}

// NewBatchWriter starts a writer using the configured batch size and flush interval.
func NewBatchWriter(client *Client) *BatchWriter {
	bufferSize := 1000
	if envSize := os.Getenv("LOG_BATCH_SIZE"); envSize != "" {
		if parsed, err := strconv.Atoi(envSize); err == nil && parsed > 0 {
			bufferSize = parsed
		}
	}

	flushInterval := time.Second
	if envInterval := os.Getenv("LOG_FLUSH_INTERVAL"); envInterval != "" {
		if parsed, err := time.ParseDuration(envInterval); err == nil && parsed > 0 {
			flushInterval = parsed
		}
	}

	bw := &BatchWriter{
		client:        client,
		buffer:        make([]LogEntry, 0, bufferSize),
		bufferSize:    bufferSize,
		flushInterval: flushInterval,
		stopCh:        make(chan struct{}),
	}

	bw.wg.Add(1)
	go bw.flushLoop()

	return bw
}

func (bw *BatchWriter) Write(entry LogEntry) {
	bw.mutex.Lock()
	bw.buffer = append(bw.buffer, entry)
	shouldFlush := len(bw.buffer) >= bw.bufferSize
	bw.mutex.Unlock()

	if shouldFlush {
		go bw.flush()
	}
}

func (bw *BatchWriter) flushLoop() {
	defer bw.wg.Done()
	ticker := time.NewTicker(bw.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			bw.flush()
		case <-bw.stopCh:
			bw.flush()
			return
		}
	}
}

func (bw *BatchWriter) flush() {
	bw.mutex.Lock()
	if len(bw.buffer) == 0 {
		bw.mutex.Unlock()
		return
	}

	entries := bw.buffer
	bw.buffer = make([]LogEntry, 0, bw.bufferSize)
	bw.mutex.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := bw.insertBatch(ctx, entries); err != nil {
		logger.ErrorWithError("Failed to insert log batch to ClickHouse", err)
		bw.mutex.Lock()
		bw.buffer = append(entries, bw.buffer...)
		if len(bw.buffer) > bw.bufferSize*2 {
			bw.buffer = bw.buffer[len(bw.buffer)-bw.bufferSize*2:]
			logger.Warn("Log buffer overflow, dropping oldest logs")
		}
		bw.mutex.Unlock()
	}
}

func (bw *BatchWriter) insertBatch(ctx context.Context, entries []LogEntry) error {
	batch, err := bw.client.Conn().PrepareBatch(ctx, `
		INSERT INTO server_logs (
			network_id, network_name, server_id,
			server_group_id, server_group_name,
			persistent_server_id, persistent_server_name,
			server_name, server_type, numerical_id, tags,
			serverhost_id, serverhost_name,
			timestamp, sequence, trace_id, severity, message
		)
	`)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		err := batch.Append(
			entry.NetworkID,
			entry.NetworkName,
			entry.ServerID,
			nullableUUID(entry.ServerGroupID),
			entry.ServerGroupName,
			nullableUUID(entry.PersistentServerID),
			entry.PersistentServerName,
			entry.ServerName,
			entry.ServerType,
			entry.NumericalID,
			entry.Tags,
			nullableUUID(entry.ServerhostID),
			entry.ServerhostName,
			entry.Timestamp,
			entry.Sequence,
			nullableString(entry.TraceID),
			entry.Severity,
			entry.Message,
		)
		if err != nil {
			return err
		}
	}

	return batch.Send()
}

func nullableUUID(u *uuid.UUID) interface{} {
	if u == nil {
		return nil
	}
	return *u
}

func nullableString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// Close stops the writer and flushes its pending entries.
func (bw *BatchWriter) Close() error {
	close(bw.stopCh)
	bw.wg.Wait()
	return nil
}
