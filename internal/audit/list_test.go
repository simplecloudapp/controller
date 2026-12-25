package audit

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestCursorRoundTripKeepsFullPrecision(t *testing.T) {
	t.Parallel()

	for _, occurredAt := range []time.Time{
		time.Date(2026, time.October, 9, 12, 0, 0, 0, time.UTC),
		time.Date(2026, time.October, 9, 12, 0, 0, 123456000, time.UTC),
		time.Date(2026, time.October, 9, 12, 0, 0, 1, time.UTC),
		time.Date(2026, time.October, 9, 14, 0, 0, 999999999, time.FixedZone("CEST", 2*60*60)),
	} {
		cursor := Cursor{OccurredAt: occurredAt, ID: uuid.MustParse("0192a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b")}

		encoded := EncodeCursor(cursor)
		decoded, err := DecodeCursor(encoded)

		require.NoError(t, err)
		require.True(t, cursor.OccurredAt.Equal(decoded.OccurredAt), "%s != %s", cursor.OccurredAt, decoded.OccurredAt)
		require.Equal(t, cursor.ID, decoded.ID)
		require.NotContains(t, encoded, "=", "cursor is unpadded")
		require.NotContains(t, encoded, "+")
		require.NotContains(t, encoded, "/")
	}
}

func TestDecodeCursorRejectsGarbage(t *testing.T) {
	t.Parallel()

	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	validID := "0192a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	for _, test := range []struct {
		name    string
		encoded string
	}{
		{name: "empty", encoded: ""},
		{name: "not base64", encoded: "not a cursor!"},
		{name: "padded base64", encoded: base64.URLEncoding.EncodeToString([]byte("2026-10-09T12:00:00.1Z|" + validID))},
		{name: "standard alphabet", encoded: "ab+/cd"},
		{name: "no separator", encoded: encode("2026-10-09T12:00:00Z" + validID)},
		{name: "bad time", encoded: encode("yesterday|" + validID)},
		{name: "bad ID", encoded: encode("2026-10-09T12:00:00Z|not-a-uuid")},
		{name: "non-canonical ID", encoded: encode("2026-10-09T12:00:00Z|{" + validID + "}")},
		{name: "upper-case ID", encoded: encode("2026-10-09T12:00:00Z|" + strings.ToUpper(validID))},
		{name: "trailing data", encoded: encode("2026-10-09T12:00:00Z|" + validID + "|x")},
		{name: "too long", encoded: strings.Repeat("A", 4096)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := DecodeCursor(test.encoded)

			require.ErrorIs(t, err, ErrInvalidCursor)
		})
	}
}

func TestParseListRequestDefaults(t *testing.T) {
	t.Parallel()

	request, err := ParseListRequest(ListQuery{})

	require.NoError(t, err)
	require.Equal(t, ListRequest{Limit: DefaultListLimit}, request)
}

func TestParseListRequestReadsEveryFilter(t *testing.T) {
	t.Parallel()

	cursor := Cursor{OccurredAt: time.Date(2026, time.October, 9, 11, 0, 0, 5000, time.UTC), ID: uuid.New()}

	request, err := ParseListRequest(ListQuery{
		From:         "2026-10-01T00:00:00Z",
		To:           " 2026-10-09T12:00:00.5+02:00 ",
		Action:       " server_groups.update ",
		ResourceType: "server_groups",
		ResourceID:   "group-1",
		ActorID:      "user-1",
		Limit:        "200",
		Cursor:       EncodeCursor(cursor),
	})

	require.NoError(t, err)
	require.True(t, request.From.Equal(time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)))
	require.True(t, request.To.Equal(time.Date(2026, time.October, 9, 10, 0, 0, 500000000, time.UTC)))
	require.Equal(t, "server_groups.update", request.Action)
	require.Equal(t, "server_groups", request.ResourceType)
	require.Equal(t, "group-1", request.ResourceID)
	require.Equal(t, "user-1", request.ActorID)
	require.Equal(t, int32(MaxListLimit), request.Limit)
	require.NotNil(t, request.Cursor)
	require.True(t, cursor.OccurredAt.Equal(request.Cursor.OccurredAt))
	require.Equal(t, cursor.ID, request.Cursor.ID)
}

func TestParseListRequestRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		query   ListQuery
		wantErr string
	}{
		{name: "zero limit", query: ListQuery{Limit: "0"}, wantErr: "limit must be an integer between 1 and 200"},
		{name: "negative limit", query: ListQuery{Limit: "-1"}, wantErr: "limit must be an integer between 1 and 200"},
		{name: "limit above max", query: ListQuery{Limit: "201"}, wantErr: "limit must be an integer between 1 and 200"},
		{name: "non-numeric limit", query: ListQuery{Limit: "ten"}, wantErr: "limit must be an integer between 1 and 200"},
		{name: "overflowing limit", query: ListQuery{Limit: "99999999999"}, wantErr: "limit must be an integer between 1 and 200"},
		{name: "bad from", query: ListQuery{From: "2026-10-01"}, wantErr: "from must be an RFC 3339 timestamp"},
		{name: "bad to", query: ListQuery{To: "1696852800"}, wantErr: "to must be an RFC 3339 timestamp"},
		{name: "zero to", query: ListQuery{From: "2026-10-01T00:00:00Z", To: "0001-01-01T00:00:00Z"}, wantErr: "to must be an RFC 3339 timestamp"},
		{name: "from equals to", query: ListQuery{From: "2026-10-01T00:00:00Z", To: "2026-10-01T02:00:00+02:00"}, wantErr: "from must be before to"},
		{name: "from after to", query: ListQuery{From: "2026-10-02T00:00:00Z", To: "2026-10-01T00:00:00Z"}, wantErr: "from must be before to"},
		{name: "bad cursor", query: ListQuery{Cursor: "garbage"}, wantErr: ErrInvalidCursor.Error()},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := ParseListRequest(test.query)

			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestListRequestQueryParams(t *testing.T) {
	t.Parallel()

	from := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	cursor := Cursor{OccurredAt: time.Date(2026, time.October, 9, 0, 0, 0, 7000, time.UTC), ID: uuid.New()}

	unfiltered := ListRequest{Limit: 50}.QueryParams()
	require.Equal(t, db.ListAuditEventsParams{PageLimit: 51}, unfiltered)

	filtered := ListRequest{
		From:         from,
		Action:       "servers.execute",
		ResourceType: "servers",
		ResourceID:   "server-1",
		ActorID:      "key-1",
		Limit:        10,
		Cursor:       &cursor,
	}.QueryParams()
	require.Equal(t, db.ListAuditEventsParams{
		CursorOccurredAt: pgtype.Timestamptz{Time: cursor.OccurredAt, Valid: true},
		CursorID:         pgtype.UUID{Bytes: cursor.ID, Valid: true},
		OccurredFrom:     pgtype.Timestamptz{Time: from, Valid: true},
		Action:           pgtype.Text{String: "servers.execute", Valid: true},
		ResourceType:     pgtype.Text{String: "servers", Valid: true},
		ResourceID:       pgtype.Text{String: "server-1", Valid: true},
		ActorID:          pgtype.Text{String: "key-1", Valid: true},
		PageLimit:        11,
	}, filtered)
}

func TestListRequestPage(t *testing.T) {
	t.Parallel()

	row := func(second int) db.AuditEvent {
		return db.AuditEvent{
			ID:         pgtype.UUID{Bytes: uuid.New(), Valid: true},
			OccurredAt: pgtype.Timestamptz{Time: time.Date(2026, time.October, 9, 0, 0, second, 1000, time.UTC), Valid: true},
		}
	}
	rows := []db.AuditEvent{row(3), row(2), row(1)}
	request := ListRequest{Limit: 2}

	page, next := request.Page(rows)
	require.Equal(t, rows[:2], page)
	require.NotNil(t, next)
	require.Equal(t, Cursor{OccurredAt: rows[1].OccurredAt.Time, ID: rows[1].ID.Bytes}, *next)

	exact, next := request.Page(rows[:2])
	require.Equal(t, rows[:2], exact)
	require.Nil(t, next, "a page that fits is the last page")

	empty, next := request.Page(nil)
	require.Empty(t, empty)
	require.Nil(t, next)
}

// Postgres stores microseconds and pgx truncates sub-microsecond parameters,
// so bounds round up to the next microsecond to keep from inclusive and to
// exclusive for stored events.
func TestParseListRequestRoundsSubMicrosecondBoundsUp(t *testing.T) {
	t.Parallel()

	eventTime := time.Date(2026, time.October, 9, 12, 0, 0, 123456000, time.UTC)
	nextMicrosecond := eventTime.Add(time.Microsecond)
	for _, test := range []struct {
		name     string
		raw      string
		wantTime time.Time
	}{
		{name: "one nanosecond after the event", raw: "2026-10-09T12:00:00.123456001Z", wantTime: nextMicrosecond},
		{name: "last nanosecond of the microsecond", raw: "2026-10-09T12:00:00.123456999Z", wantTime: nextMicrosecond},
		{name: "exact microsecond", raw: "2026-10-09T12:00:00.123456Z", wantTime: eventTime},
		{name: "exact microsecond with trailing zeros", raw: "2026-10-09T12:00:00.123456000Z", wantTime: eventTime},
		{name: "whole second", raw: "2026-10-09T12:00:00Z", wantTime: eventTime.Truncate(time.Second)},
		{name: "offset zone", raw: "2026-10-09T14:00:00.123456001+02:00", wantTime: nextMicrosecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			fromRequest, err := ParseListRequest(ListQuery{From: test.raw})
			require.NoError(t, err)
			require.True(t, test.wantTime.Equal(fromRequest.From), "from = %s, want %s", fromRequest.From, test.wantTime)
			require.True(t, test.wantTime.Equal(fromRequest.QueryParams().OccurredFrom.Time))

			toRequest, err := ParseListRequest(ListQuery{To: test.raw})
			require.NoError(t, err)
			require.True(t, test.wantTime.Equal(toRequest.To), "to = %s, want %s", toRequest.To, test.wantTime)
			require.True(t, test.wantTime.Equal(toRequest.QueryParams().OccurredTo.Time))
		})
	}

	// An event at .123456 is outside from=.123456001 and inside to=.123456001.
	from, err := ParseListRequest(ListQuery{From: "2026-10-09T12:00:00.123456001Z"})
	require.NoError(t, err)
	require.True(t, eventTime.Before(from.From), "from excludes the earlier event")
	to, err := ParseListRequest(ListQuery{To: "2026-10-09T12:00:00.123456001Z"})
	require.NoError(t, err)
	require.True(t, eventTime.Before(to.To), "to includes the earlier event")
}

func TestParseListRequestComparesBoundsBeforeRounding(t *testing.T) {
	t.Parallel()

	// Both bounds round to the same microsecond: an empty range, not an error.
	request, err := ParseListRequest(ListQuery{
		From: "2026-10-09T12:00:00.123456001Z",
		To:   "2026-10-09T12:00:00.123456999Z",
	})

	require.NoError(t, err)
	require.True(t, request.From.Equal(request.To))
}
