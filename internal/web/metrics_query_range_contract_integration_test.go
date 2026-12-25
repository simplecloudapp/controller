//go:build integration

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/metrics"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/stretchr/testify/assert"
)

const (
	metricsRangeNetworkAID = "15000000-0000-0000-0000-000000000011"
	metricsRangeNetworkBID = "15000000-0000-0000-0000-000000000012"
	metricsRangePasswordA  = "metrics-network-a-password"
	metricsRangePasswordB  = "metrics-network-b-password"
)

type metricsQueryRangeScenario struct {
	name               string
	query              string
	networkID          string
	password           string
	authorization      string
	omitNetworkHeader  bool
	omitCredential     bool
	backendResult      *metrics.TimeSeriesResult
	backendErr         error
	backendUnavailable bool
	cacheHit           *metrics.TimeSeriesResult
	cacheSetErr        error
	wantParams         *metrics.TimeSeriesParams
	wantCacheKey       string
	wantBackendCalls   int
	wantCacheGets      int
	wantCacheSets      int
	want               httpContractExpectation
}

func TestMetricsQueryRangeHTTPContract(t *testing.T) {
	for _, test := range metricsQueryRangeScenarios() {
		t.Run(test.name, func(t *testing.T) {
			err := webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				if err := seedMetricsQueryRangeNetworks(t.Context(), database); err != nil {
					return err
				}

				backend := newMetricsRangeBackend(test)
				responseCache := newMetricsRangeCache(test)
				handler := newMetricsQueryRangeHandler(database, backend, responseCache, test.backendUnavailable)
				response := exerciseMetricsQueryRangeRoute(handler, test)

				assertMetricsRangeInteractions(t, test, backend, responseCache)
				assertHTTPContract(t, response, test.want)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func newMetricsQueryRangeHandler(
	database testsupport.DBTX,
	backend *metricsRangeBackend,
	responseCache *metricsRangeCache,
	backendUnavailable bool,
) http.Handler {
	queries := db.New(database)
	var metricsBackend metrics.Backend = backend
	if backendUnavailable {
		metricsBackend = nil
	}

	server := &HTTPServer{
		scopeFactory:         networkscope.NewFactory(database, nil),
		metricsBackend:       metricsBackend,
		responseCache:        responseCache,
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
	}
	route := scopedRoute{
		pattern:    "GET /v0/metrics/query_range",
		operation:  "query_metrics_range",
		permission: scopedPermission(auth.ResourceMetrics, auth.ActionRead),
		handler:    (*HTTPNetworkScopedRequest).handleMetricsQueryRange,
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, []scopedRoute{route}, server.networkScoped)
	return mux
}

func exerciseMetricsQueryRangeRoute(
	handler http.Handler,
	test metricsQueryRangeScenario,
) *httptest.ResponseRecorder {
	path := "/v0/metrics/query_range"
	if test.query != "" {
		path += "?" + test.query
	}
	request := httptest.NewRequest(http.MethodGet, path, nil)
	if !test.omitNetworkHeader {
		networkID := test.networkID
		if networkID == "" {
			networkID = metricsRangeNetworkAID
		}
		request.Header.Set("X-Network-ID", networkID)
	}
	if !test.omitCredential {
		password := test.password
		if password == "" {
			password = metricsRangePasswordA
		}
		request.Header.Set("X-Network-Credential", password)
	}
	if test.authorization != "" {
		request.Header.Set("Authorization", test.authorization)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertMetricsRangeInteractions(
	t *testing.T,
	test metricsQueryRangeScenario,
	backend *metricsRangeBackend,
	responseCache *metricsRangeCache,
) {
	t.Helper()

	assert.Equal(t, test.wantBackendCalls, len(backend.calls), "backend call count")
	if test.wantParams != nil && assert.Len(t, backend.calls, 1, "captured backend params") {
		assert.Equal(t, *test.wantParams, backend.calls[0], "captured backend params")
	}
	assert.Equal(t, test.wantCacheGets, len(responseCache.getKeys), "cache get count")
	assert.Equal(t, test.wantCacheSets, len(responseCache.sets), "cache set count")
	if test.wantCacheGets > 0 {
		assert.Equal(t, []string{test.wantCacheKey}, responseCache.getKeys, "range cache read key")
	}
	for _, set := range responseCache.sets {
		assert.Equal(t, test.wantCacheKey, set.key, "range cache write key")
		assert.Equal(t, 5*time.Second, set.ttl, "range cache TTL")
		assert.Equal(t, backend.result, set.value, "cached backend result")
	}
	if len(responseCache.getKeys) > 0 && len(responseCache.sets) > 0 {
		assert.Equal(t, responseCache.getKeys[0], responseCache.sets[0].key, "cache read/write key")
	}
}

func seedMetricsQueryRangeNetworks(ctx context.Context, database testsupport.DBTX) error {
	passwordA := networkpassword.Hash(metricsRangePasswordA)
	passwordB := networkpassword.Hash(metricsRangePasswordB)

	createdAt := time.Date(2032, time.June, 7, 7, 0, 0, 0, time.UTC)
	_, err := database.Exec(ctx, `WITH inserted_networks AS (
			INSERT INTO mc_networks (id, name, created_at, updated_at)
			VALUES ($1, 'metrics-contract-a', $5, $5),
			       ($2, 'metrics-contract-b', $5, $5)
		)
		INSERT INTO mc_network_passwords
			(mc_network_id, password_hash, password_sha256, name, active, created_at, updated_at)
		VALUES ($1, '', $3, 'primary', true, $5, $5),
		       ($2, '', $4, 'primary', true, $5, $5)`,
		metricsRangeNetworkAID,
		metricsRangeNetworkBID,
		passwordA,
		passwordB,
		createdAt,
	)
	if err != nil {
		return fmt.Errorf("seed metrics query range networks: %w", err)
	}
	return nil
}

type metricsRangeBackend struct {
	result *metrics.TimeSeriesResult
	err    error
	calls  []metrics.TimeSeriesParams
}

func newMetricsRangeBackend(test metricsQueryRangeScenario) *metricsRangeBackend {
	result := test.backendResult
	if result == nil {
		result = metricsRangeSingleResult()
	}
	return &metricsRangeBackend{result: result, err: test.backendErr}
}

func (b *metricsRangeBackend) QueryTimeSeries(
	_ context.Context,
	params metrics.TimeSeriesParams,
) (*metrics.TimeSeriesResult, error) {
	b.calls = append(b.calls, params)
	if err := metrics.ValidateTimeSeriesParams(params); err != nil {
		return nil, fmt.Errorf("invalid query parameters: %w", err)
	}
	if b.err != nil {
		return nil, b.err
	}
	return b.result, nil
}

func (b *metricsRangeBackend) QueryInstant(
	context.Context,
	metrics.InstantParams,
) (*metrics.InstantResult, error) {
	return nil, errors.New("unexpected instant metrics query")
}

func (b *metricsRangeBackend) Name() string {
	return "metrics-query-range-contract"
}

type metricsRangeCacheSet struct {
	key   string
	value interface{}
	ttl   time.Duration
}

type metricsRangeCache struct {
	hit     *metrics.TimeSeriesResult
	setErr  error
	getKeys []string
	sets    []metricsRangeCacheSet
}

func newMetricsRangeCache(test metricsQueryRangeScenario) *metricsRangeCache {
	return &metricsRangeCache{hit: test.cacheHit, setErr: test.cacheSetErr}
}

func (c *metricsRangeCache) Get(_ context.Context, key string, dest interface{}) error {
	c.getKeys = append(c.getKeys, key)
	if c.hit == nil {
		return cache.ErrKeyNotFound
	}
	result, ok := dest.(*metrics.TimeSeriesResult)
	if !ok {
		return fmt.Errorf("unexpected cache destination %T", dest)
	}
	*result = *c.hit
	return nil
}

func (c *metricsRangeCache) Set(
	_ context.Context,
	key string,
	value interface{},
	ttl time.Duration,
) error {
	c.sets = append(c.sets, metricsRangeCacheSet{key: key, value: value, ttl: ttl})
	return c.setErr
}

func (c *metricsRangeCache) Delete(context.Context, string) error { return nil }
func (c *metricsRangeCache) Exists(context.Context, string) bool  { return false }
func (c *metricsRangeCache) Close() error                         { return nil }
