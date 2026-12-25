package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestBuildPersistentServerWritePayloadRejectsInt32OverflowBeforeLookups(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("int32 overflow inputs require a 64-bit int target")
	}
	int32Cycle := int64(1) << 32
	blueprintID := "550e8400-e29b-41d4-a716-446655440000"

	tests := []struct {
		name        string
		change      func(*persistentServerWriteInput)
		wantMessage string
	}{
		{
			name: "min memory above int32",
			change: func(req *persistentServerWriteInput) {
				req.MinMemory = int(int32Cycle + 512)
			},
			wantMessage: "Min memory is out of range for a 32-bit integer",
		},
		{
			name: "min memory below int32",
			change: func(req *persistentServerWriteInput) {
				req.MinMemory = int(-int32Cycle + 512)
			},
			wantMessage: "Min memory is out of range for a 32-bit integer",
		},
		{
			name: "max memory above int32",
			change: func(req *persistentServerWriteInput) {
				req.MaxMemory = int(int32Cycle + 1024)
			},
			wantMessage: "Max memory is out of range for a 32-bit integer",
		},
		{
			name: "max memory below int32",
			change: func(req *persistentServerWriteInput) {
				req.MaxMemory = int(-int32Cycle + 1024)
			},
			wantMessage: "Max memory is out of range for a 32-bit integer",
		},
		{
			name: "max players above int32",
			change: func(req *persistentServerWriteInput) {
				req.MaxPlayers = int(int32Cycle + 20)
			},
			wantMessage: "Max players is out of range for a 32-bit integer",
		},
		{
			name: "max players below int32",
			change: func(req *persistentServerWriteInput) {
				req.MaxPlayers = int(-int32Cycle + 20)
			},
			wantMessage: "Max players is out of range for a 32-bit integer",
		},
		{
			name: "priority above int32",
			change: func(req *persistentServerWriteInput) {
				req.Priority = int(int32Cycle + 5)
			},
			wantMessage: "Priority is out of range for a 32-bit integer",
		},
		{
			name: "priority below int32",
			change: func(req *persistentServerWriteInput) {
				req.Priority = int(-int32Cycle + 5)
			},
			wantMessage: "Priority is out of range for a 32-bit integer",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := validPersistentServerWriteInput()
			req.Source = models.SourceConfig{
				Type:      util.SourceTypeBlueprint,
				Blueprint: &blueprintID,
			}
			test.change(&req)
			recorder := httptest.NewRecorder()
			queryCounter := &persistentServerWriteQueryCounter{}

			payload, ok := newPersistentServerWriteTestRequest(t, queryCounter).buildPersistentServerWritePayload(
				context.Background(),
				recorder,
				req,
			)

			assertPersistentServerWriteError(t, recorder, payload, ok, test.wantMessage)
			if queryCounter.calls != 0 {
				t.Fatalf("blueprint/host/database lookup calls = %d, want 0", queryCounter.calls)
			}
		})
	}
}

func TestBuildPersistentServerWritePayloadAcceptsInt32Boundaries(t *testing.T) {
	const (
		maxInt32 = 1<<31 - 1
		minInt32 = -1 << 31
	)

	tests := []struct {
		name     string
		change   func(*persistentServerWriteInput)
		validate func(*testing.T, *persistentServerWritePayload)
	}{
		{
			name: "maximum values",
			change: func(req *persistentServerWriteInput) {
				req.MinMemory = maxInt32
				req.MaxMemory = maxInt32
				req.MaxPlayers = maxInt32
				req.Priority = maxInt32
			},
			validate: func(t *testing.T, payload *persistentServerWritePayload) {
				t.Helper()
				if payload.MinMemory != maxInt32 || payload.MaxMemory != maxInt32 ||
					payload.MaxPlayers != maxInt32 || payload.Priority != maxInt32 {
					t.Fatalf("payload int32 fields = (%d, %d, %d, %d), want all %d",
						payload.MinMemory, payload.MaxMemory, payload.MaxPlayers, payload.Priority, maxInt32)
				}
			},
		},
		{
			name: "minimum priority",
			change: func(req *persistentServerWriteInput) {
				req.Priority = minInt32
			},
			validate: func(t *testing.T, payload *persistentServerWritePayload) {
				t.Helper()
				if payload.Priority != minInt32 {
					t.Fatalf("payload priority = %d, want %d", payload.Priority, minInt32)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := validPersistentServerWriteInput()
			test.change(&req)
			recorder := httptest.NewRecorder()
			queryCounter := &persistentServerWriteQueryCounter{}

			payload, ok := newPersistentServerWriteTestRequest(t, queryCounter).buildPersistentServerWritePayload(
				context.Background(),
				recorder,
				req,
			)

			if !ok {
				t.Fatalf("build persistent server payload ok = false; body = %s", recorder.Body)
			}
			if payload == nil {
				t.Fatal("build persistent server payload = nil, want payload")
			}
			test.validate(t, payload)
			if queryCounter.calls != 0 {
				t.Fatalf("blueprint/host/database lookup calls = %d, want 0", queryCounter.calls)
			}
		})
	}
}

func validPersistentServerWriteInput() persistentServerWriteInput {
	image := "example/image:latest"
	return persistentServerWriteInput{
		Name:       "lobby",
		Type:       "SERVER",
		MinMemory:  512,
		MaxMemory:  1024,
		MaxPlayers: 20,
		Priority:   5,
		Properties: map[string]interface{}{},
		Source: models.SourceConfig{
			Type:  util.SourceTypeImage,
			Image: &image,
		},
	}
}

func newPersistentServerWriteTestRequest(
	t *testing.T,
	queryCounter *persistentServerWriteQueryCounter,
) *HTTPNetworkScopedRequest {
	t.Helper()

	networkID := pgtype.UUID{Bytes: [16]byte{15: 1}, Valid: true}
	scope, err := networkscope.NewFactory(queryCounter, nil).ForNetworkUUID(networkID)
	if err != nil {
		t.Fatalf("create network scope: %v", err)
	}
	return &HTTPNetworkScopedRequest{
		networkID: scope.NetworkID(),
		scope:     scope,
		queries:   scope.Queries(),
	}
}

func assertPersistentServerWriteError(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	payload *persistentServerWritePayload,
	ok bool,
	wantMessage string,
) {
	t.Helper()

	if ok {
		t.Fatalf("build persistent server payload ok = true, want false; payload = %#v", payload)
	}
	if payload != nil {
		t.Fatalf("build persistent server payload = %#v, want nil", payload)
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	var response models.ErrorResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if response.Error != wantMessage {
		t.Fatalf("error = %q, want %q", response.Error, wantMessage)
	}
}

type persistentServerWriteQueryCounter struct {
	calls int
}

func (c *persistentServerWriteQueryCounter) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	c.calls++
	return pgconn.CommandTag{}, errors.New("unexpected persistent-server write database exec")
}

func (c *persistentServerWriteQueryCounter) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	c.calls++
	return nil, errors.New("unexpected persistent-server write database query")
}

func (c *persistentServerWriteQueryCounter) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	c.calls++
	return persistentServerWriteUnexpectedRow{}
}

type persistentServerWriteUnexpectedRow struct{}

func (persistentServerWriteUnexpectedRow) Scan(...interface{}) error {
	return errors.New("unexpected persistent-server write database query row")
}
