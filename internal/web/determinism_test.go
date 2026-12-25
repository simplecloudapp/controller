package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5/pgtype"
)

type sequenceIDGenerator struct {
	name          string
	password      string
	readableCalls int
	passwordCalls int
}

func (g *sequenceIDGenerator) UUIDv7() (string, error) {
	return "", errors.New("unexpected UUIDv7 call")
}

func (g *sequenceIDGenerator) ReadableName() (string, error) {
	g.readableCalls++
	return g.name, nil
}

func (g *sequenceIDGenerator) PasswordWithoutSymbols(_ int) (string, error) {
	g.passwordCalls++
	return g.password, nil
}

func TestWithReadinessCheckRegistersOnlyEnabledComponents(t *testing.T) {
	t.Parallel()

	check := func(context.Context) error { return errors.New("unavailable") }
	server := NewHTTPServer(
		nil,
		HTTPServerDatabaseDependencies{},
		networkscope.Factory{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		WithReadinessCheck("valkey", check),
		WithReadinessCheck("disabled", nil),
	)

	report := server.readiness.Report()
	names := make([]string, 0, len(report.Checks))
	for _, check := range report.Checks {
		names = append(names, check.Name)
	}
	want := []string{"nats", "postgres", "valkey"}
	if !slices.Equal(names, want) {
		t.Fatalf("readiness monitor checks = %v, want %v", names, want)
	}
}

func TestNewHTTPServerPassesServerhostRestartDispatcherToScopedRequests(t *testing.T) {
	t.Parallel()
	dispatcher := &recordingRestartDispatcher{}

	server := NewHTTPServer(
		nil,
		HTTPServerDatabaseDependencies{},
		networkscope.Factory{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		dispatcher,
	)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/serverhosts/restart", nil)
	scoped := server.newNetworkScopedRequest(request, networkscope.NetworkScope{}, AuthResult{})

	if scoped.serverhostRestartDispatcher != dispatcher {
		t.Fatal("NewHTTPServer() did not pass the serverhost restart dispatcher to the scoped request")
	}
}

func TestResolveNetworkNameUsesInjectedGeneratorOnlyForBlankName(t *testing.T) {
	t.Parallel()

	generator := &sequenceIDGenerator{name: "fixed-network"}

	generated, err := resolveNetworkName(generator, " \t")
	if err != nil {
		t.Fatalf("resolve generated network name: %v", err)
	}
	if generated != "fixed-network" {
		t.Fatalf("resolveNetworkName() = %q, want %q", generated, "fixed-network")
	}

	provided, err := resolveNetworkName(generator, "  customer-name  ")
	if err != nil {
		t.Fatalf("resolve provided network name: %v", err)
	}
	if provided != "customer-name" {
		t.Fatalf("resolveNetworkName() = %q, want %q", provided, "customer-name")
	}
	if generator.readableCalls != 1 {
		t.Fatalf("ReadableName() calls = %d, want 1", generator.readableCalls)
	}
}

func TestServerSummaryPreservesIPJSONField(t *testing.T) {
	t.Parallel()

	store := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close metrics store: %v", err)
		}
	})

	request := &HTTPNetworkScopedRequest{
		clock:        clock.NewFixed(time.Time{}),
		metricsStore: cache.NewMetricsStore(store, time.Minute),
	}
	summary, err := request.convertServerToSummary(context.Background(), db.Server{
		Ip:         pgtype.Text{String: "127.0.0.1", Valid: true},
		Properties: []byte("{}"),
	})
	if err != nil {
		t.Fatalf("convert server to summary: %v", err)
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("marshal server summary: %v", err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("unmarshal server summary: %v", err)
	}
	if got := string(fields["ip"]); got != `"127.0.0.1"` {
		t.Fatalf("serialized ip = %s, want %q", got, "127.0.0.1")
	}
	if _, exists := fields["IP"]; exists {
		t.Fatal("serialized server summary unexpectedly contains uppercase IP key")
	}
}
