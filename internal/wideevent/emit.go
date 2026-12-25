package wideevent

import (
	"context"
	"hash/fnv"
	"os"
	"strconv"
	"strings"
	"time"

	"controller-v2/internal/logger"
)

const defaultSuccessSampleRate = 0.01
const defaultSampledSuccessOperations = "server_status,server_heap_usage,ingest_server_log"

var successSampleDisabled = os.Getenv("WIDEEVENT_SUCCESS_SAMPLE_DISABLED") == "true"
var successSampleRate = loadSuccessSampleRate()
var sampledSuccessOperations = loadSampledSuccessOperations()

func loadSuccessSampleRate() float64 {
	rateStr := os.Getenv("WIDEEVENT_SUCCESS_SAMPLE_RATE")
	if rateStr == "" {
		return defaultSuccessSampleRate
	}

	parsed, err := strconv.ParseFloat(rateStr, 64)
	if err != nil {
		return defaultSuccessSampleRate
	}

	switch {
	case parsed < 0:
		return 0
	case parsed > 1:
		return 1
	default:
		return parsed
	}
}

func shouldSampleSuccess(event *WideEvent) bool {
	if successSampleRate <= 0 {
		return false
	}
	if successSampleRate >= 1 {
		return true
	}

	sampleKey := event.RequestID
	if sampleKey == "" {
		sampleKey = event.EventType + "|" + event.Subject + "|" + event.Path
	}

	hash := fnv.New32a()
	_, _ = hash.Write([]byte(sampleKey))
	bucket := float64(hash.Sum32()%10000) / 10000.0
	return bucket < successSampleRate
}

func loadSampledSuccessOperations() map[string]struct{} {
	ops := os.Getenv("WIDEEVENT_SUCCESS_SAMPLE_OPERATIONS")
	if strings.TrimSpace(ops) == "" {
		ops = defaultSampledSuccessOperations
	}

	parsed := make(map[string]struct{})
	for _, op := range strings.Split(ops, ",") {
		trimmed := strings.ToLower(strings.TrimSpace(op))
		if trimmed == "" {
			continue
		}
		parsed[trimmed] = struct{}{}
	}

	return parsed
}

func shouldSampleSuccessType(event *WideEvent) bool {
	if event == nil || len(sampledSuccessOperations) == 0 {
		return false
	}

	operation := strings.ToLower(strings.TrimSpace(event.Operation))
	if operation == "" {
		return false
	}

	_, exists := sampledSuccessOperations[operation]
	return exists
}

func shouldEmit(event *WideEvent) bool {
	if event == nil {
		return false
	}

	if event.Outcome != "success" {
		return true
	}

	if successSampleDisabled {
		return true
	}

	if !shouldSampleSuccessType(event) {
		return true
	}

	return shouldSampleSuccess(event)
}

// Emit logs the WideEvent using the application's logger.
// It calculates the duration from StartTime and logs with the appropriate level.
func Emit(event *WideEvent) {
	// Sampling happens before logger invocation, so sampled-out events are dropped
	// for all logger sinks (stdout, file).
	if !shouldEmit(event) {
		return
	}

	// Calculate duration
	event.DurationMS = time.Since(event.StartTime).Milliseconds()

	// Get the message based on event type
	msg := event.EventType

	// Log at appropriate level based on outcome
	fields := event.ToFields()
	switch event.Outcome {
	case "error":
		logger.Error(msg, fields...)
	default:
		logger.Info(msg, fields...)
	}
}

// EmitFromContext extracts the WideEvent from context and emits it.
// Does nothing if no event is found in context.
func EmitFromContext(ctx context.Context) {
	if ctx == nil {
		return
	}
	if event := FromContext(ctx); event != nil {
		Emit(event)
	}
}
