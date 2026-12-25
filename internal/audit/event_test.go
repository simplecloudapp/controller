package audit

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestUserActor(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		claims  *auth.Claims
		want    Actor
		wantErr bool
	}{
		{
			name:   "email is the name",
			claims: &auth.Claims{ID: "user-1", Email: "alice@example.com", Name: "Alice"},
			want:   Actor{Type: ActorUser, ID: "user-1", Name: "alice@example.com"},
		},
		{
			name:   "display name when email is missing",
			claims: &auth.Claims{ID: "user-1", Email: " ", Name: "Alice"},
			want:   Actor{Type: ActorUser, ID: "user-1", Name: "Alice"},
		},
		{
			name:   "no name",
			claims: &auth.Claims{ID: "user-1"},
			want:   Actor{Type: ActorUser, ID: "user-1"},
		},
		{name: "no claims", wantErr: true},
		{name: "no user ID", claims: &auth.Claims{Email: "alice@example.com"}, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			actor, err := UserActor(test.claims)

			if test.wantErr {
				require.ErrorIs(t, err, ErrUnknownActor)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, actor)
		})
	}
}

func TestAPIKeyActor(t *testing.T) {
	t.Parallel()

	named, err := APIKeyActor("key-1", pgtype.Text{String: "CI deploy", Valid: true})
	require.NoError(t, err)
	require.Equal(t, Actor{Type: ActorAPIKey, ID: "key-1", Name: "CI deploy"}, named)

	unnamed, err := APIKeyActor("key-1", pgtype.Text{})
	require.NoError(t, err)
	require.Equal(t, Actor{Type: ActorAPIKey, ID: "key-1"}, unnamed)

	_, err = APIKeyActor("", pgtype.Text{String: "CI deploy", Valid: true})
	require.ErrorIs(t, err, ErrUnknownActor)
}

func validDraft() Draft {
	return Draft{
		Action:   ActionServerGroupsUpdate,
		Resource: Resource{ID: "group-1", Name: "lobby"},
		Before:   Fields{"max_servers": 2, "secret": "a"},
		After:    Fields{"max_servers": 4, "secret": "b"},
		Fields:   FieldSpec{"max_servers": Record},
	}
}

func TestNewEventBuildsTheEventFromTheDraft(t *testing.T) {
	t.Parallel()

	actor := Actor{Type: ActorUser, ID: "user-1", Name: "alice@example.com"}

	event, err := NewEvent(actor, validDraft())

	require.NoError(t, err)
	require.Equal(t, actor, event.Actor)
	require.Equal(t, Action("server_groups.update"), event.Action)
	require.Equal(t, Resource{ID: "group-1", Name: "lobby"}, event.Resource)
	require.JSONEq(t, `{"max_servers": {"from": 2, "to": 4}}`, string(event.Changes))
}

func TestNewEventWithoutChangesHasNilChanges(t *testing.T) {
	t.Parallel()

	draft := validDraft()
	draft.Action = ActionServersStop
	draft.Resource = Resource{ID: "server-1"}
	draft.Before, draft.After, draft.Fields = nil, nil, nil

	event, err := NewEvent(Actor{Type: ActorAPIKey, ID: "key-1"}, draft)

	require.NoError(t, err)
	require.Nil(t, event.Changes)
	require.False(t, event.NoOp, "an action without before and after values is not a no-op")
}

func TestNewEventMarksOnlyUnchangedUpdatesAsNoOps(t *testing.T) {
	t.Parallel()

	actor := Actor{Type: ActorUser, ID: "user-1"}
	unchanged := Fields{"max_servers": 2}
	for _, test := range []struct {
		name          string
		before, after Fields
		want          bool
	}{
		{name: "update that changes nothing", before: unchanged, after: unchanged, want: true},
		{name: "update that changes only an unlisted field", before: Fields{"max_servers": 2, "plugins": 1}, after: Fields{"max_servers": 2, "plugins": 2}, want: true},
		{name: "update that changes a field", before: unchanged, after: Fields{"max_servers": 4}},
		{name: "create", after: unchanged},
		{name: "delete", before: unchanged},
		{name: "values left out as unreadable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			draft := validDraft()
			draft.Before, draft.After = test.before, test.after

			event, err := NewEvent(actor, draft)

			require.NoError(t, err)
			require.Equal(t, test.want, event.NoOp)
		})
	}
}

func TestNewEventRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	user := Actor{Type: ActorUser, ID: "user-1"}
	for _, test := range []struct {
		name        string
		actor       Actor
		mutate      func(*Draft)
		wantUnknown bool
	}{
		{name: "missing actor", wantUnknown: true},
		{name: "unknown actor type", actor: Actor{Type: "system", ID: "controller"}, wantUnknown: true},
		{name: "actor without ID", actor: Actor{Type: ActorAPIKey, ID: " "}, wantUnknown: true},
		{name: "empty action", actor: user, mutate: func(d *Draft) { d.Action = "" }},
		{name: "action without verb", actor: user, mutate: func(d *Draft) { d.Action = "server_groups." }},
		{name: "action without resource", actor: user, mutate: func(d *Draft) { d.Action = ".update" }},
		{name: "action without separator", actor: user, mutate: func(d *Draft) { d.Action = "update" }},
		{name: "action with extra separator", actor: user, mutate: func(d *Draft) { d.Action = "a.b.c" }},
		{name: "missing resource ID", actor: user, mutate: func(d *Draft) { d.Resource.ID = "" }},
		{name: "unencodable value", actor: user, mutate: func(d *Draft) { d.After["max_servers"] = make(chan int) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			draft := validDraft()
			if test.mutate != nil {
				test.mutate(&draft)
			}

			_, err := NewEvent(test.actor, draft)

			require.Error(t, err)
			if test.wantUnknown {
				require.ErrorIs(t, err, ErrUnknownActor)
			}
		})
	}
}

func TestEventInsertParams(t *testing.T) {
	t.Parallel()

	var id pgtype.UUID
	require.NoError(t, id.Scan("00000000-0000-0000-0000-000000000001"))
	occurredAt := time.Date(2026, time.October, 9, 12, 0, 0, 123456000, time.UTC)
	clientIP := netip.MustParseAddr("203.0.113.10")
	event, err := NewEvent(Actor{Type: ActorUser, ID: "user-1", Name: "alice@example.com"}, validDraft())
	require.NoError(t, err)

	params := event.InsertParams(id, occurredAt, "request-1", &clientIP)

	require.Equal(t, db.InsertAuditEventParams{
		ID:           id,
		OccurredAt:   pgtype.Timestamptz{Time: occurredAt, Valid: true},
		ActorType:    "user",
		ActorID:      "user-1",
		ActorName:    pgtype.Text{String: "alice@example.com", Valid: true},
		Action:       "server_groups.update",
		ResourceType: "server_groups",
		ResourceID:   "group-1",
		ResourceName: pgtype.Text{String: "lobby", Valid: true},
		Changes:      event.Changes,
		RequestID:    "request-1",
		ClientIp:     &clientIP,
	}, params)
}

func TestEventInsertParamsStoresUnknownNamesAsNull(t *testing.T) {
	t.Parallel()

	event := Event{
		Actor:    Actor{Type: ActorAPIKey, ID: "key-1"},
		Action:   "servers.stop",
		Resource: Resource{ID: "server-1"},
	}

	params := event.InsertParams(pgtype.UUID{}, time.Time{}, "", nil)

	require.False(t, params.ActorName.Valid)
	require.False(t, params.ResourceName.Valid)
	require.Nil(t, params.Changes)
	require.Nil(t, params.ClientIp)
}

func TestEventInsertParamsTruncatesNamesAndRequestIDOnRuneBoundaries(t *testing.T) {
	t.Parallel()

	event := Event{
		Actor:    Actor{Type: ActorAPIKey, ID: "key-1", Name: strings.Repeat("ä", MaxNameRunes+1)},
		Action:   "servers.stop",
		Resource: Resource{ID: "server-1", Name: strings.Repeat("€", MaxNameRunes+1)},
	}

	params := event.InsertParams(pgtype.UUID{}, time.Time{}, strings.Repeat("ß", MaxRequestIDRunes+1), nil)

	require.Equal(t, strings.Repeat("ä", MaxNameRunes), params.ActorName.String)
	require.Equal(t, strings.Repeat("€", MaxNameRunes), params.ResourceName.String)
	require.Equal(t, strings.Repeat("ß", MaxRequestIDRunes), params.RequestID)
}

func TestEventInsertParamsKeepsValuesAtTheLimit(t *testing.T) {
	t.Parallel()

	name := strings.Repeat("ä", MaxNameRunes)
	requestID := strings.Repeat("r", MaxRequestIDRunes)
	event := Event{
		Actor:    Actor{Type: ActorAPIKey, ID: "key-1", Name: name},
		Action:   "servers.stop",
		Resource: Resource{ID: "server-1", Name: name},
	}

	params := event.InsertParams(pgtype.UUID{}, time.Time{}, requestID, nil)

	require.Equal(t, name, params.ActorName.String)
	require.Equal(t, name, params.ResourceName.String)
	require.Equal(t, requestID, params.RequestID)
}
