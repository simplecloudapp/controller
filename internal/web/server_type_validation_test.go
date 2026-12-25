package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestServerGroupWriteRejectsInvalidServerType(t *testing.T) {
	recorder := httptest.NewRecorder()
	scoped := &HTTPNetworkScopedRequest{}

	ok := scoped.validateServerGroupWriteRequest(recorder, serverGroupWriteInput{
		Name: "lobby",
		Type: "LOBBY",
	})
	if ok {
		t.Fatal("expected invalid server type to be rejected")
	}
	assertNetworkHandlerJSON(t, recorder, http.StatusBadRequest, map[string]any{"error": "Server group type must be either 'SERVER' or 'PROXY'"})
}

func TestPersistentServerWriteRejectsInvalidServerType(t *testing.T) {
	recorder := httptest.NewRecorder()
	scoped := &HTTPNetworkScopedRequest{}

	ok := scoped.validatePersistentServerType(recorder, "LOBBY")
	if ok {
		t.Fatal("expected invalid server type to be rejected")
	}
	assertNetworkHandlerJSON(t, recorder, http.StatusBadRequest, map[string]any{"error": "Persistent server type must be either 'SERVER' or 'PROXY'"})
}

func TestPersistentServerPatchAllowsUnchangedLegacyServerType(t *testing.T) {
	existing := db.PersistentServer{
		Name:            "survival",
		Type:            "LEGACY",
		MinMemory:       512,
		MaxMemory:       1024,
		MaxPlayers:      20,
		Properties:      []byte("{}"),
		WorkflowsConfig: []byte("{}"),
		SourceType:      util.SourceTypeImage,
		Image:           pgtype.Text{String: "example/image:latest", Valid: true},
		Active:          true,
	}

	decision, err := buildPersistentServerPatchDecision(
		existing,
		models.PatchPersistentServerRequest{},
	)
	if err != nil {
		t.Fatalf("expected unchanged legacy type to be accepted: %v", err)
	}
	hostDecision, err := decision.afterBlueprint()
	if err != nil {
		t.Fatalf("expected unchanged legacy type to be accepted: %v", err)
	}
	payload := hostDecision.complete()
	if payload.Type != existing.Type {
		t.Fatalf("type = %q, want %q", payload.Type, existing.Type)
	}
}
