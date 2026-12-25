// Package logger provides the controller's shared structured logger.
package logger

import (
	"io"
	"os"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	logger           *zap.Logger
	baseLogger       *zap.Logger
	once             sync.Once
	rateLimitedLogs  = make(map[string]time.Time)
	rateLimitedMutex sync.Mutex
	defaultInterval  = 1 * time.Minute
	controllerID     string
	controllerMutex  sync.RWMutex
)

func envOrDefault(defaultValue string, keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return defaultValue
}

func envFirst(keys ...string) (string, bool) {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value, true
		}
	}
	return "", false
}

func deploymentMetadataFields() []zap.Field {
	fields := []zap.Field{
		zap.String("commit_hash", envOrDefault("unknown", "COMMIT_SHA", "GIT_COMMIT", "GIT_SHA", "SOURCE_VERSION")),
	}

	if version, ok := envFirst("SERVICE_VERSION", "APP_VERSION", "VERSION"); ok {
		fields = append(fields, zap.String("service_version", version))
	}

	return fields
}

// Initialize configures the shared logger to write JSON logs to standard output.
func Initialize(level string) {
	InitializeWithWriter(level, os.Stdout)
}

// InitializeWithWriter configures the shared logger to write JSON logs to writer.
func InitializeWithWriter(level string, writer io.Writer) {
	once.Do(func() {
		var zapLevel zapcore.Level
		switch level {
		case "debug":
			zapLevel = zapcore.DebugLevel
		case "info":
			zapLevel = zapcore.InfoLevel
		case "warn":
			zapLevel = zapcore.WarnLevel
		case "error":
			zapLevel = zapcore.ErrorLevel
		default:
			zapLevel = zapcore.InfoLevel
		}

		encoderConfig := zap.NewProductionEncoderConfig()
		encoderConfig.TimeKey = "timestamp"
		encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
		encoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder

		core := zapcore.NewCore(
			zapcore.NewJSONEncoder(encoderConfig),
			zapcore.AddSync(writer),
			zapLevel,
		)

		baseLogger = zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1)).With(deploymentMetadataFields()...)
		logger = baseLogger
	})
}

// InitializeWithMultipleWriters configures the shared logger to write JSON logs to every writer.
func InitializeWithMultipleWriters(level string, writers ...io.Writer) {
	once.Do(func() {
		var zapLevel zapcore.Level
		switch level {
		case "debug":
			zapLevel = zapcore.DebugLevel
		case "info":
			zapLevel = zapcore.InfoLevel
		case "warn":
			zapLevel = zapcore.WarnLevel
		case "error":
			zapLevel = zapcore.ErrorLevel
		default:
			zapLevel = zapcore.InfoLevel
		}

		encoderConfig := zap.NewProductionEncoderConfig()
		encoderConfig.TimeKey = "timestamp"
		encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
		encoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder

		var cores []zapcore.Core
		for _, writer := range writers {
			cores = append(cores, zapcore.NewCore(
				zapcore.NewJSONEncoder(encoderConfig),
				zapcore.AddSync(writer),
				zapLevel,
			))
		}

		core := zapcore.NewTee(cores...)
		baseLogger = zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1)).With(deploymentMetadataFields()...)
		logger = baseLogger
	})
}

// SetControllerID adds id to subsequent log entries as controller_id.
func SetControllerID(id string) {
	controllerMutex.Lock()
	defer controllerMutex.Unlock()

	controllerID = id
	if baseLogger != nil {
		logger = baseLogger.With(zap.String("controller_id", controllerID))
	}
}

// Get returns the shared logger, initializing it at info level when necessary.
func Get() *zap.Logger {
	Initialize("info")
	controllerMutex.RLock()
	defer controllerMutex.RUnlock()
	return logger
}

// With returns a child of the shared logger with fields attached.
func With(fields ...zap.Field) *zap.Logger {
	return Get().With(fields...)
}

// Debug logs a structured message at debug level.
func Debug(msg string, fields ...zap.Field) {
	Get().Debug(msg, fields...)
}

// Info logs a structured message at info level.
func Info(msg string, fields ...zap.Field) {
	Get().Info(msg, fields...)
}

// Warn logs a structured message at warning level.
func Warn(msg string, fields ...zap.Field) {
	Get().Warn(msg, fields...)
}

// Error logs a structured message at error level.
func Error(msg string, fields ...zap.Field) {
	Get().Error(msg, fields...)
}

// Fatal logs a structured message at fatal level and then exits the process.
func Fatal(msg string, fields ...zap.Field) {
	Get().Fatal(msg, fields...)
}

// SetRateLimitInterval sets the interval for a specific rate limit key
// If not set, the default interval (1 minute) will be used
func SetRateLimitInterval(key string, interval time.Duration) {
	rateLimitedMutex.Lock()
	defer rateLimitedMutex.Unlock()

	rateLimitedLogs[key+"_interval"] = time.Unix(-int64(interval.Seconds()), 0)
}

// ShouldLog checks if a message with the given key should be logged
// based on the time elapsed since the last log with the same key
func ShouldLog(key string) bool {
	rateLimitedMutex.Lock()
	defer rateLimitedMutex.Unlock()

	lastLog, exists := rateLimitedLogs[key]
	now := time.Now()

	interval := defaultInterval
	if intervalTime, exists := rateLimitedLogs[key+"_interval"]; exists {
		// Convert the negative time back to a duration
		interval = time.Duration(-intervalTime.Unix()) * time.Second
	}

	if !exists || now.Sub(lastLog) >= interval {
		rateLimitedLogs[key] = now
		return true
	}

	return false
}

// WithRateLimit returns a logger that will only log once per duration
// This is useful for preventing log spam in loops
func WithRateLimit(key string) *zap.Logger {
	return Get().With(zap.String("rate_limited", key))
}

// Debugf logs a formatted message at debug level.
func Debugf(format string, args ...interface{}) {
	Get().Sugar().Debugf(format, args...)
}

// Infof logs a formatted message at info level.
func Infof(format string, args ...interface{}) {
	Get().Sugar().Infof(format, args...)
}

// Warnf logs a formatted message at warning level.
func Warnf(format string, args ...interface{}) {
	Get().Sugar().Warnf(format, args...)
}

// Errorf logs a formatted message at error level.
func Errorf(format string, args ...interface{}) {
	Get().Sugar().Errorf(format, args...)
}

// Fatalf logs a formatted message at fatal level and then exits the process.
func Fatalf(format string, args ...interface{}) {
	Get().Sugar().Fatalf(format, args...)
}

// InfoWithError logs an info-level message with err attached.
func InfoWithError(msg string, err error) {
	Get().Info(msg, zap.Error(err))
}

// ErrorWithError logs an error-level message with err attached.
func ErrorWithError(msg string, err error) {
	Get().Error(msg, zap.Error(err))
}

// FatalWithError logs a fatal-level message with err attached and then exits the process.
func FatalWithError(msg string, err error) {
	Get().Fatal(msg, zap.Error(err))
}

// InfoWithField logs an info-level message with one structured field.
func InfoWithField(msg string, key string, value interface{}) {
	Get().Sugar().Infow(msg, key, value)
}

// ErrorWithField logs an error-level message with one structured field.
func ErrorWithField(msg string, key string, value interface{}) {
	Get().Sugar().Errorw(msg, key, value)
}
