package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/readiness"
)

func TestReadyzAnswersFromTheLastCheckRound(t *testing.T) {
	// One step stays inside the controller's 15 s tolerance; two go past it.
	const step = 10 * time.Second
	now := time.Date(2026, 11, 8, 18, 11, 0, 0, time.UTC)
	var postgresErr error
	server := &HTTPServer{readiness: readiness.NewMonitor(
		map[string]readiness.CheckFunc{"postgres": func(context.Context) error { return postgresErr }},
		func() time.Time { return now },
	)}

	assertReadyz(t, server, http.StatusServiceUnavailable, "fail", "not checked yet")

	runOneRound(server)
	assertReadyz(t, server, http.StatusOK, "pass", "")

	postgresErr = errors.New("pool exhausted")
	now = now.Add(step)
	runOneRound(server)
	assertReadyz(t, server, http.StatusOK, "pass", "pool exhausted")

	now = now.Add(step)
	runOneRound(server)
	assertReadyz(t, server, http.StatusServiceUnavailable, "fail", "pool exhausted")
}

func runOneRound(server *HTTPServer) {
	// Run stops after its first round when its context is already cancelled.
	// The fake check ignores its context, so the round still records it.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	server.readiness.Run(ctx)
}

func assertReadyz(t *testing.T, server *HTTPServer, wantCode int, wantStatus, wantPostgresError string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	server.handleReadyz(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
	var body healthStatus
	if err := json.NewDecoder(recorder.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	wantPostgresStatus := "pass"
	if wantPostgresError != "" {
		wantPostgresStatus = "fail"
	}
	postgres := body.Checks["postgres"]
	if recorder.Code != wantCode || body.Status != wantStatus ||
		postgres.Status != wantPostgresStatus || postgres.Error != wantPostgresError {
		t.Fatalf("got %d %+v; want %d %q with postgres %q %q",
			recorder.Code, body, wantCode, wantStatus, wantPostgresStatus, wantPostgresError)
	}
}
