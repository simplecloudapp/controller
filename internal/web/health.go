package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"controller-v2/internal/nats"
	"controller-v2/internal/readiness"

	"github.com/jackc/pgx/v5/pgxpool"
)

type healthStatus struct {
	Status string                    `json:"status"`
	Checks map[string]componentCheck `json:"checks"`
}

type componentCheck struct {
	Status    string `json:"status"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

func handleLivez(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"pass"}`))
}

// handleReadyz only reads the background monitor's last decision. It does
// no I/O, so it answers while the database pool is exhausted and an outside
// caller cannot cause work through it.
func (s *HTTPServer) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	report := s.readiness.Report()

	checks := make(map[string]componentCheck, len(report.Checks))
	for _, check := range report.Checks {
		reported := componentCheck{Status: "pass", LatencyMs: check.Latency.Milliseconds()}
		if check.Err != nil {
			reported.Status = "fail"
			reported.Error = check.Err.Error()
		}
		checks[check.Name] = reported
	}

	resp := healthStatus{Status: "pass", Checks: checks}
	httpStatus := http.StatusOK
	if !report.Ready {
		resp.Status = "fail"
		httpStatus = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(resp)
}

// newReadinessChecks returns the checks every setup has. WithReadinessCheck
// adds the checks of components that only some setups run, such as Valkey.
func newReadinessChecks(dbPool *pgxpool.Pool, natsManager *nats.ConnectionManager) map[string]readiness.CheckFunc {
	return map[string]readiness.CheckFunc{
		"postgres": dbPool.Ping,
		"nats": func(context.Context) error {
			if !natsManager.IsConnected() {
				return errors.New("not connected")
			}
			return nil
		},
	}
}
