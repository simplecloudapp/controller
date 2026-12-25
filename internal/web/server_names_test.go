package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestServerNameAvailabilityRejectsSameTypeCollisions(t *testing.T) {
	groupID := testServerNameUUID(t, "00000000-0000-0000-0000-000000000001")
	persistentServerID := testServerNameUUID(t, "00000000-0000-0000-0000-000000000002")
	lookup := fakeServerNameLookup{
		groups: map[string]db.ServerGroup{
			"lobby": {ID: groupID},
		},
		persistentServers: map[string]db.PersistentServer{
			"survival": {ID: persistentServerID},
		},
	}

	tests := []struct {
		name     string
		validate func() error
		want     string
	}{
		{
			name: "same group name",
			validate: func() error {
				return ensureServerGroupNameAvailable(context.Background(), lookup, "lobby", pgtype.UUID{})
			},
			want: "Server group with this name already exists",
		},
		{
			name: "case variant of persistent server",
			validate: func() error {
				return ensurePersistentServerNameAvailable(context.Background(), lookup, "SuRvIvAl", pgtype.UUID{})
			},
			want: "Persistent server with this name already exists",
		},
		{
			name: "group rename collision",
			validate: func() error {
				return ensureServerGroupNameAvailable(
					context.Background(),
					lookup,
					"LOBBY",
					testServerNameUUID(t, "00000000-0000-0000-0000-000000000003"),
				)
			},
			want: "Server group with this name already exists",
		},
		{
			name: "persistent server rename collision",
			validate: func() error {
				return ensurePersistentServerNameAvailable(
					context.Background(),
					lookup,
					"SURVIVAL",
					testServerNameUUID(t, "00000000-0000-0000-0000-000000000004"),
				)
			},
			want: "Persistent server with this name already exists",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.validate()

			var opErr *operationError
			if !errors.As(err, &opErr) {
				t.Fatalf("error = %v, want operation error", err)
			}
			if opErr.kind != operationErrorConflict {
				t.Fatalf("error kind = %v, want conflict", opErr.kind)
			}
			if opErr.message != tt.want {
				t.Fatalf("error message = %q, want %q", opErr.message, tt.want)
			}
		})
	}
}

func TestServerNameAvailabilityAllowsCurrentOwnerAndCrossTypeReuse(t *testing.T) {
	groupID := testServerNameUUID(t, "00000000-0000-0000-0000-000000000001")
	persistentServerID := testServerNameUUID(t, "00000000-0000-0000-0000-000000000002")
	lookup := fakeServerNameLookup{
		groups: map[string]db.ServerGroup{
			"lobby": {ID: groupID},
		},
		persistentServers: map[string]db.PersistentServer{
			"survival": {ID: persistentServerID},
		},
	}

	tests := []struct {
		name     string
		validate func() error
	}{
		{
			name: "group case-only rename",
			validate: func() error {
				return ensureServerGroupNameAvailable(context.Background(), lookup, "LOBBY", groupID)
			},
		},
		{
			name: "persistent server case-only rename",
			validate: func() error {
				return ensurePersistentServerNameAvailable(context.Background(), lookup, "SURVIVAL", persistentServerID)
			},
		},
		{
			name: "persistent server reuses group name",
			validate: func() error {
				return ensurePersistentServerNameAvailable(context.Background(), lookup, "Lobby", pgtype.UUID{})
			},
		},
		{
			name: "group reuses persistent server name",
			validate: func() error {
				return ensureServerGroupNameAvailable(context.Background(), lookup, "Survival", pgtype.UUID{})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.validate(); err != nil {
				t.Fatalf("name was rejected: %v", err)
			}
		})
	}
}

func TestPersistentIsReservedOnlyAsAnExactGroupName(t *testing.T) {
	lookup := fakeServerNameLookup{}
	if err := ensureServerGroupNameAvailable(t.Context(), lookup, "persistent-1", pgtype.UUID{}); err != nil {
		t.Fatalf("group with a similar name was rejected: %v", err)
	}
	if err := ensurePersistentServerNameAvailable(t.Context(), lookup, "persistent", pgtype.UUID{}); err != nil {
		t.Fatalf("persistent server name was rejected: %v", err)
	}
}

func TestServerNameConflictResponseIgnoresOtherUniqueConstraints(t *testing.T) {
	request := HTTPNetworkScopedRequest{}
	recorder := httptest.NewRecorder()

	handled := request.respondWithServerNameConflict(
		recorder,
		&pgconn.PgError{
			Code:           uniqueViolationCode,
			ConstraintName: "plugin_assignments_pkey",
		},
		serverGroupNameResource,
	)

	if handled {
		t.Fatal("unrelated unique violation was handled as a server name conflict")
	}
	if recorder.Body.Len() != 0 || len(recorder.Header()) != 0 || recorder.Code != http.StatusOK {
		t.Fatal("unrelated unique violation wrote an HTTP response")
	}
}

func TestPersistentServerPatchDoesNotRevalidateStoredLegacyName(t *testing.T) {
	active := false
	legacyName := "legacy name!"
	existing := db.PersistentServer{
		Name:            legacyName,
		Type:            "SERVER",
		MinMemory:       512,
		MaxMemory:       1024,
		MaxPlayers:      20,
		Properties:      []byte(`{}`),
		WorkflowsConfig: []byte(`{}`),
		SourceType:      "image",
		Image:           pgtype.Text{String: "example", Valid: true},
		Active:          true,
	}
	decision, err := buildPersistentServerPatchDecision(
		existing,
		models.PatchPersistentServerRequest{Name: &legacyName, Active: &active},
	)
	if err != nil {
		t.Fatalf("unrelated patch rejected a stored legacy name: %v", err)
	}
	hostDecision, err := decision.afterBlueprint()
	if err != nil {
		t.Fatalf("unrelated patch rejected a stored legacy name: %v", err)
	}
	payload := hostDecision.complete()
	if payload.Name != existing.Name {
		t.Fatalf("name = %q, want stored name %q", payload.Name, existing.Name)
	}
}

func TestPutAllowsOnlyUnchangedLegacyServerNames(t *testing.T) {
	const legacyName = "legacy name!"
	image := "example/image:latest"

	tests := []struct {
		name     string
		validate func(t *testing.T, candidate string) bool
	}{
		{
			name: "server group",
			validate: func(t *testing.T, candidate string) bool {
				t.Helper()
				request := HTTPNetworkScopedRequest{}
				return request.validateServerGroupWriteRequest(
					httptest.NewRecorder(),
					serverGroupWriteInput{
						Name:         candidate,
						ExistingName: stringPointer(legacyName),
						Type:         "SERVER",
						MinMemory:    512,
						MaxMemory:    1024,
						MaxPlayers:   20,
						Deployment:   models.DeploymentConfig{Strategy: "balanced"},
						Scaling: models.ScalingConfig{
							MaxServers:      1,
							ScalingMode:     models.ScalingModeServers,
							PlayerThreshold: 0.8,
						},
						Source: models.SourceConfig{
							Type:  util.SourceTypeImage,
							Image: &image,
						},
					},
				)
			},
		},
		{
			name: "persistent server",
			validate: func(t *testing.T, candidate string) bool {
				t.Helper()
				request := HTTPNetworkScopedRequest{}
				_, ok := request.buildPersistentServerWritePayload(
					context.Background(),
					httptest.NewRecorder(),
					persistentServerWriteInput{
						Name:         candidate,
						ExistingName: stringPointer(legacyName),
						Type:         "SERVER",
						MinMemory:    512,
						MaxMemory:    1024,
						MaxPlayers:   20,
						Source: models.SourceConfig{
							Type:  util.SourceTypeImage,
							Image: &image,
						},
					},
				)
				return ok
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.validate(t, legacyName) {
				t.Fatal("unchanged legacy name was rejected")
			}
			if tt.validate(t, "changed name!") {
				t.Fatal("changed invalid name was accepted")
			}
		})
	}
}

type fakeServerNameLookup struct {
	groups            map[string]db.ServerGroup
	persistentServers map[string]db.PersistentServer
}

func (f fakeServerNameLookup) GetServerGroupByName(_ context.Context, name string) (db.ServerGroup, error) {
	group, ok := f.groups[strings.ToLower(name)]
	if !ok {
		return db.ServerGroup{}, pgx.ErrNoRows
	}
	return group, nil
}

func (f fakeServerNameLookup) GetPersistentServerByName(_ context.Context, name string) (db.PersistentServer, error) {
	server, ok := f.persistentServers[strings.ToLower(name)]
	if !ok {
		return db.PersistentServer{}, pgx.ErrNoRows
	}
	return server, nil
}

func testServerNameUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()

	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		t.Fatalf("parse UUID %q: %v", value, err)
	}
	return id
}

func stringPointer(value string) *string {
	return &value
}
