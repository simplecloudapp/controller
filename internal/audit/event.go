package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// ActorType identifies who performed an audited action.
type ActorType string

const (
	// ActorUser is a dashboard user authenticated by JWT.
	ActorUser ActorType = "user"
	// ActorAPIKey is a network password (API key).
	ActorAPIKey ActorType = "api_key"
)

// MaxNameRunes and MaxRequestIDRunes cap the stored actor and resource names
// and the request ID. Longer values are truncated on a rune boundary.
const (
	MaxNameRunes      = 256
	MaxRequestIDRunes = 128
)

// ErrUnknownActor reports that an event's actor could not be determined. The
// event must not be recorded anonymously.
var ErrUnknownActor = errors.New("audit event actor is unknown")

// Actor is who performed an audited action. Name is a display snapshot taken
// when the event is recorded; empty means unknown and is stored as NULL.
type Actor struct {
	Type ActorType
	ID   string
	Name string
}

// UserActor returns the actor for a JWT-authenticated user. Its name is the
// user's email, falling back to their display name.
func UserActor(claims *auth.Claims) (Actor, error) {
	if claims == nil || strings.TrimSpace(claims.ID) == "" {
		return Actor{}, ErrUnknownActor
	}
	name := claims.Email
	if strings.TrimSpace(name) == "" {
		name = claims.Name
	}
	return Actor{Type: ActorUser, ID: claims.ID, Name: strings.TrimSpace(name)}, nil
}

// APIKeyActor returns the actor for a network password. Keys may be unnamed.
func APIKeyActor(id string, name pgtype.Text) (Actor, error) {
	if strings.TrimSpace(id) == "" {
		return Actor{}, ErrUnknownActor
	}
	actor := Actor{Type: ActorAPIKey, ID: id}
	if name.Valid {
		actor.Name = strings.TrimSpace(name.String)
	}
	return actor, nil
}

// Action names an audited action as "<resource type>.<verb>", for example
// "server_groups.update" or "servers.stop". actions.go lists them all.
type Action string

func (a Action) valid() bool {
	resourceType, verb, found := strings.Cut(string(a), ".")
	return found && resourceType != "" && verb != "" && !strings.Contains(verb, ".")
}

// resourceType is the type of resource a acts on, which events store as
// their resource_type: "servers" for "servers.stop".
func (a Action) resourceType() string {
	resourceType, _, _ := strings.Cut(string(a), ".")
	return resourceType
}

// Resource is what an audited action affected. Its type is the action's. Name
// is a display snapshot; empty means unknown and is stored as NULL.
type Resource struct {
	ID   string
	Name string
}

// Draft is what a handler knows about an audited action: everything except who
// performed it and the request metadata, which the recording shell supplies.
type Draft struct {
	Action   Action
	Resource Resource
	// Before and After are the resource's field values before and after the
	// action. Either may be nil, for example on create or delete.
	Before Fields
	After  Fields
	// Fields lists which fields may be recorded and how. Fields outside it are
	// never recorded.
	Fields FieldSpec
}

// Event is an audit event ready to be stored.
type Event struct {
	Actor    Actor
	Action   Action
	Resource Resource
	// Changes is the encoded change set, or nil when nothing recordable changed.
	Changes json.RawMessage
	// NoOp reports an update that left every recordable field as it was: the
	// draft had values on both sides and none differ. Such an event is not
	// worth recording. Actions without before and after values, such as a
	// stop or a console command, are never no-ops.
	NoOp bool
}

// NewEvent builds the event for draft performed by actor.
func NewEvent(actor Actor, draft Draft) (Event, error) {
	if actor.Type != ActorUser && actor.Type != ActorAPIKey {
		return Event{}, fmt.Errorf("%w: actor type %q", ErrUnknownActor, actor.Type)
	}
	if strings.TrimSpace(actor.ID) == "" {
		return Event{}, ErrUnknownActor
	}
	if !draft.Action.valid() {
		return Event{}, fmt.Errorf("audit action %q must have the form <resource>.<verb>", draft.Action)
	}
	if strings.TrimSpace(draft.Resource.ID) == "" {
		return Event{}, fmt.Errorf("audit action %q needs a resource ID", draft.Action)
	}
	changes, err := Changes(draft.Fields, draft.Before, draft.After)
	if err != nil {
		return Event{}, err
	}
	return Event{
		Actor:    actor,
		Action:   draft.Action,
		Resource: draft.Resource,
		Changes:  changes,
		NoOp:     draft.Before != nil && draft.After != nil && changes == nil,
	}, nil
}

// InsertParams returns the row for e with the metadata the shell supplies. The
// network ID is left for the network-scoped query to set.
func (e Event) InsertParams(
	id pgtype.UUID,
	occurredAt time.Time,
	requestID string,
	clientIP *netip.Addr,
) db.InsertAuditEventParams {
	return db.InsertAuditEventParams{
		ID:           id,
		OccurredAt:   pgtype.Timestamptz{Time: occurredAt, Valid: true},
		ActorType:    string(e.Actor.Type),
		ActorID:      e.Actor.ID,
		ActorName:    optionalText(truncateRunes(e.Actor.Name, MaxNameRunes)),
		Action:       string(e.Action),
		ResourceType: e.Action.resourceType(),
		ResourceID:   e.Resource.ID,
		ResourceName: optionalText(truncateRunes(e.Resource.Name, MaxNameRunes)),
		Changes:      e.Changes,
		RequestID:    truncateRunes(requestID, MaxRequestIDRunes),
		ClientIp:     clientIP,
	}
}

func optionalText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

// truncateRunes returns at most limit runes of value without splitting one.
func truncateRunes(value string, limit int) string {
	runes := 0
	for index := range value {
		if runes == limit {
			return value[:index]
		}
		runes++
	}
	return value
}
