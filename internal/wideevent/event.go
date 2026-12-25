package wideevent

import (
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// StateTransition represents a state change for a server
type StateTransition struct {
	From string
	To   string
}

// WideEvent represents a single context-rich log event for HTTP requests or NATS messages.
// Instead of scattered logging throughout handlers, this enables a single structured event
// emitted at completion time with all relevant context.
type WideEvent struct {
	// Common fields
	EventType  string    // "http_request" | "nats_message"
	RequestID  string    // Unique identifier for this request
	StartTime  time.Time // When the request started
	DurationMS int64     // Duration in milliseconds (set at emit time)
	Outcome    string    // "success" | "error" | "client_error"
	Component  string    // Component that initiated the request

	// HTTP-specific fields
	Method     string // HTTP method (GET, POST, etc.)
	Path       string // URL path
	StatusCode int    // HTTP status code

	// NATS-specific fields
	Subject     string // NATS subject
	QueueGroup  string // NATS queue group
	MessageType string // Type of protobuf message

	// Business context fields
	NetworkID          string
	ServerID           string
	ServerGroupID      string
	PersistentServerID string
	BlueprintID        string
	PluginID           string
	ServerhostID       string
	PlayerID           string
	PlayerName         string
	SessionID          string
	UserID             string
	AuthMethod         string
	Operation          string // e.g., "start_server", "stop_server", "list_servers"
	ResultCount        *int   // Number of items returned (for list operations)
	StateTransition    *StateTransition

	// Error fields
	ErrorType    string
	ErrorMessage string

	// Extra fields for extensibility
	extra []zap.Field
}

// New creates a new WideEvent with the specified event type.
func New(eventType string) *WideEvent {
	return &WideEvent{
		EventType: eventType,
		StartTime: time.Now(),
		RequestID: GenerateRequestID(),
	}
}

// NewHTTPEvent creates a new WideEvent for an HTTP request.
func NewHTTPEvent(method, path string) *WideEvent {
	e := New("http_request")
	e.Method = method
	e.Path = path
	return e
}

// NewNATSEvent creates a new WideEvent for a NATS message.
func NewNATSEvent(subject, queueGroup string) *WideEvent {
	e := New("nats_message")
	e.Subject = subject
	e.QueueGroup = queueGroup
	return e
}

// Add adds custom zap fields to the event.
func (e *WideEvent) Add(fields ...zap.Field) {
	e.extra = append(e.extra, fields...)
}

// SetError sets the error information on the event.
func (e *WideEvent) SetError(errType, message string) {
	e.ErrorType = errType
	e.ErrorMessage = message
	if e.Outcome == "" {
		e.Outcome = "error"
	}
}

// SetClientError marks the event as a client error with the given message.
func (e *WideEvent) SetClientError(message string) {
	e.ErrorType = "client_error"
	e.ErrorMessage = message
	e.Outcome = "client_error"
}

// SetSuccess marks the event as successful.
func (e *WideEvent) SetSuccess() {
	e.Outcome = "success"
}

// SetOutcomeFromStatus sets the outcome based on HTTP status code.
func (e *WideEvent) SetOutcomeFromStatus(statusCode int) {
	e.StatusCode = statusCode
	switch {
	case statusCode >= 500:
		e.Outcome = "error"
	case statusCode >= 400:
		e.Outcome = "client_error"
	default:
		e.Outcome = "success"
	}
}

// SetStateTransition sets the state transition information.
func (e *WideEvent) SetStateTransition(from, to string) {
	e.StateTransition = &StateTransition{From: from, To: to}
}

// ToFields converts the WideEvent to a slice of zap.Field for logging.
func (e *WideEvent) ToFields() []zap.Field {
	fields := make([]zap.Field, 0, 20)
	fields = appendCommonFields(fields, e)
	fields = appendHTTPFields(fields, e)
	fields = appendNATSFields(fields, e)
	fields = appendBusinessContextFields(fields, e)
	fields = appendErrorFields(fields, e)
	return append(fields, e.extra...)
}

func appendCommonFields(fields []zap.Field, event *WideEvent) []zap.Field {
	fields = appendStringField(fields, "request_id", event.RequestID)
	if event.DurationMS > 0 {
		fields = append(fields, zap.Int64("duration_ms", event.DurationMS))
	}
	fields = appendStringField(fields, "outcome", event.Outcome)
	return appendStringField(fields, "component", event.Component)
}

func appendHTTPFields(fields []zap.Field, event *WideEvent) []zap.Field {
	fields = appendStringField(fields, "method", event.Method)
	fields = appendStringField(fields, "path", event.Path)
	if event.StatusCode != 0 {
		fields = append(fields, zap.Int("status_code", event.StatusCode))
	}
	return fields
}

func appendNATSFields(fields []zap.Field, event *WideEvent) []zap.Field {
	fields = appendStringField(fields, "subject", event.Subject)
	fields = appendStringField(fields, "queue_group", event.QueueGroup)
	return appendStringField(fields, "message_type", event.MessageType)
}

func appendBusinessContextFields(fields []zap.Field, event *WideEvent) []zap.Field {
	fields = appendStringField(fields, "network_id", event.NetworkID)
	fields = appendStringField(fields, "server_id", event.ServerID)
	fields = appendStringField(fields, "server_group_id", event.ServerGroupID)
	fields = appendStringField(fields, "persistent_server_id", event.PersistentServerID)
	fields = appendStringField(fields, "blueprint_id", event.BlueprintID)
	fields = appendStringField(fields, "plugin_id", event.PluginID)
	fields = appendStringField(fields, "serverhost_id", event.ServerhostID)
	fields = appendStringField(fields, "player_id", event.PlayerID)
	fields = appendStringField(fields, "player_name", event.PlayerName)
	fields = appendStringField(fields, "session_id", event.SessionID)
	fields = appendStringField(fields, "user_id", event.UserID)
	fields = appendStringField(fields, "auth_method", event.AuthMethod)
	fields = appendStringField(fields, "operation", event.Operation)
	if event.ResultCount != nil {
		fields = append(fields, zap.Int("result_count", *event.ResultCount))
	}
	if event.StateTransition != nil {
		fields = append(fields, zap.Object("state_transition", zapStateTransition{event.StateTransition}))
	}
	return fields
}

func appendErrorFields(fields []zap.Field, event *WideEvent) []zap.Field {
	fields = appendStringField(fields, "error_type", event.ErrorType)
	return appendStringField(fields, "error_message", event.ErrorMessage)
}

func appendStringField(fields []zap.Field, key, value string) []zap.Field {
	if value == "" {
		return fields
	}
	return append(fields, zap.String(key, value))
}

// zapStateTransition implements zap.ObjectMarshaler for StateTransition
type zapStateTransition struct {
	st *StateTransition
}

func (z zapStateTransition) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("from", z.st.From)
	enc.AddString("to", z.st.To)
	return nil
}
