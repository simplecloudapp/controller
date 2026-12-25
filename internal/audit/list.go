package audit

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// DefaultListLimit is the page size when the request sets none.
	DefaultListLimit = 50
	// MaxListLimit is the largest page size a request may ask for.
	MaxListLimit = 200

	cursorSeparator     = "|"
	maxEncodedCursorLen = 128
)

// ErrInvalidCursor reports a cursor that this package did not produce.
var ErrInvalidCursor = errors.New("cursor is invalid")

// Cursor marks the last event of a page: the next page starts strictly after
// it in (occurred_at DESC, id DESC) order.
type Cursor struct {
	OccurredAt time.Time
	ID         uuid.UUID
}

// EncodeCursor returns c as an opaque URL-safe string. It keeps the time's full
// precision so no event at the page boundary is skipped or repeated.
func EncodeCursor(c Cursor) string {
	raw := c.OccurredAt.UTC().Format(time.RFC3339Nano) + cursorSeparator + c.ID.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor parses a string produced by EncodeCursor.
func DecodeCursor(encoded string) (Cursor, error) {
	if encoded == "" || len(encoded) > maxEncodedCursorLen {
		return Cursor{}, ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	rawTime, rawID, found := strings.Cut(string(raw), cursorSeparator)
	if !found {
		return Cursor{}, ErrInvalidCursor
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, rawTime)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	id, err := uuid.Parse(rawID)
	if err != nil || id.String() != rawID {
		return Cursor{}, ErrInvalidCursor
	}
	return Cursor{OccurredAt: occurredAt, ID: id}, nil
}

// ListQuery holds the raw list parameters of a request.
type ListQuery struct {
	From         string
	To           string
	Action       string
	ResourceType string
	ResourceID   string
	ActorID      string
	Limit        string
	Cursor       string
}

// ListRequest is a validated audit event list request. Zero times and empty
// strings mean the filter is not set.
type ListRequest struct {
	// From is inclusive and To is exclusive.
	From         time.Time
	To           time.Time
	Action       string
	ResourceType string
	ResourceID   string
	ActorID      string
	Limit        int32
	Cursor       *Cursor
}

// ParseListRequest validates query. Its errors are meant for the client.
func ParseListRequest(query ListQuery) (ListRequest, error) {
	from, err := parseListTime("from", query.From)
	if err != nil {
		return ListRequest{}, err
	}
	to, err := parseListTime("to", query.To)
	if err != nil {
		return ListRequest{}, err
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		return ListRequest{}, errors.New("from must be before to")
	}
	// Compared before rounding: bounds that round to the same microsecond
	// are an empty range, not an invalid one.
	from, to = ceilMicrosecond(from), ceilMicrosecond(to)
	limit, err := parseListLimit(query.Limit)
	if err != nil {
		return ListRequest{}, err
	}
	request := ListRequest{
		From:         from,
		To:           to,
		Action:       strings.TrimSpace(query.Action),
		ResourceType: strings.TrimSpace(query.ResourceType),
		ResourceID:   strings.TrimSpace(query.ResourceID),
		ActorID:      strings.TrimSpace(query.ActorID),
		Limit:        limit,
	}
	if rawCursor := strings.TrimSpace(query.Cursor); rawCursor != "" {
		cursor, err := DecodeCursor(rawCursor)
		if err != nil {
			return ListRequest{}, err
		}
		request.Cursor = &cursor
	}
	return request, nil
}

func parseListTime(name, raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	// The zero time means "no bound" to the caller, so it is not a valid bound.
	if err != nil || parsed.IsZero() {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 timestamp", name)
	}
	return parsed, nil
}

// ceilMicrosecond rounds t up to the next microsecond when it has
// sub-microsecond precision. Events are stored with microsecond precision and
// pgx truncates finer parameters, which would make an inclusive from include,
// and an exclusive to exclude, an event just before the requested instant.
func ceilMicrosecond(t time.Time) time.Time {
	truncated := t.Truncate(time.Microsecond)
	if truncated.Equal(t) {
		return t
	}
	return truncated.Add(time.Microsecond)
}

func parseListLimit(raw string) (int32, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultListLimit, nil
	}
	limit, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || limit < 1 || limit > MaxListLimit {
		return 0, fmt.Errorf("limit must be an integer between 1 and %d", MaxListLimit)
	}
	return int32(limit), nil
}

// QueryParams returns the list query for r. It asks for one row more than the
// page size so Page can tell whether another page follows. The network ID is
// left for the network-scoped query to set.
func (r ListRequest) QueryParams() db.ListAuditEventsParams {
	params := db.ListAuditEventsParams{
		OccurredFrom: optionalTimestamptz(r.From),
		OccurredTo:   optionalTimestamptz(r.To),
		Action:       optionalText(r.Action),
		ResourceType: optionalText(r.ResourceType),
		ResourceID:   optionalText(r.ResourceID),
		ActorID:      optionalText(r.ActorID),
		PageLimit:    r.Limit + 1,
	}
	if r.Cursor != nil {
		params.CursorOccurredAt = pgtype.Timestamptz{Time: r.Cursor.OccurredAt, Valid: true}
		params.CursorID = pgtype.UUID{Bytes: r.Cursor.ID, Valid: true}
	}
	return params
}

// Page trims rows fetched with QueryParams to the page size and returns the
// cursor for the next page, or nil when this is the last page.
func (r ListRequest) Page(rows []db.AuditEvent) ([]db.AuditEvent, *Cursor) {
	if r.Limit < 1 || len(rows) <= int(r.Limit) {
		return rows, nil
	}
	page := rows[:r.Limit]
	last := page[len(page)-1]
	return page, &Cursor{OccurredAt: last.OccurredAt.Time, ID: last.ID.Bytes}
}

func optionalTimestamptz(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value, Valid: !value.IsZero()}
}
