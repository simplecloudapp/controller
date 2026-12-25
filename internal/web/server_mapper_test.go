package web

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/jackc/pgx/v5/pgtype"
)

type serverMapperContextKey struct{}

type serverMapperMetricsCall struct {
	contextValue interface{}
	serverID     string
}

type serverMapperMetricsStore struct {
	cache.MetricsStore
	metrics      map[string]cache.ServerMetrics
	heapUsagesMB map[string]float64
	err          error
	calls        []serverMapperMetricsCall
}

func (s *serverMapperMetricsStore) GetServerHeapUsage(_ context.Context, serverID string) (*float64, error) {
	heapUsageMB, reported := s.heapUsagesMB[serverID]
	if !reported {
		return nil, nil
	}
	return &heapUsageMB, nil
}

func (s *serverMapperMetricsStore) GetServerMetrics(
	ctx context.Context,
	serverID string,
) (cache.ServerMetrics, error) {
	s.calls = append(s.calls, serverMapperMetricsCall{
		contextValue: ctx.Value(serverMapperContextKey{}),
		serverID:     serverID,
	})
	return s.metrics[serverID], s.err
}

func TestConvertServerRowToSummaryMapsReachableJoinedRows(t *testing.T) {
	testServerSummaryRowAdapter(t, func(
		ctx context.Context,
		request *HTTPNetworkScopedRequest,
		row db.ListServersWithFiltersRow,
	) (models.ServerSummary, error) {
		return request.convertServerRowToSummary(ctx, row)
	})
}

func TestConvertServerWithDetailsToSummaryMapsReachableJoinedRows(t *testing.T) {
	testServerSummaryRowAdapter(t, func(
		ctx context.Context,
		request *HTTPNetworkScopedRequest,
		row db.ListServersWithFiltersRow,
	) (models.ServerSummary, error) {
		return request.convertServerWithDetailsToSummary(ctx, db.GetServerWithDetailsRow(row))
	})
}

func TestConvertServerRowToSummaryReturnsMetricsStoreFailure(t *testing.T) {
	fixture := reachableServerSummaryRows(t)[0]
	fallbackTime := time.Date(2026, time.July, 30, 12, 13, 14, 987654321, time.UTC)
	contextValue := new(int)
	metricsStore := &serverMapperMetricsStore{
		metrics: map[string]cache.ServerMetrics{
			fixture.row.ID.String(): {
				PlayerCount:  999,
				CPUUsage:     98.75,
				MemoryUsage:  6144.5,
				LastActivity: fallbackTime.Add(-24 * time.Hour),
			},
		},
		err: errors.New("metrics store unavailable"),
	}
	request := &HTTPNetworkScopedRequest{
		metricsStore: metricsStore,
		clock:        clock.NewFixed(fallbackTime),
	}
	ctx := context.WithValue(t.Context(), serverMapperContextKey{}, contextValue)

	got, err := request.convertServerRowToSummary(ctx, fixture.row)
	if !errors.Is(err, metricsStore.err) {
		t.Fatalf("convert server summary error = %v, want metrics store failure", err)
	}
	if !reflect.DeepEqual(got, models.ServerSummary{}) {
		t.Fatalf("summary = %#v, want zero value after metrics store failure", got)
	}
	if len(metricsStore.calls) != 1 {
		t.Fatalf("metrics calls = %d, want 1", len(metricsStore.calls))
	}
	call := metricsStore.calls[0]
	if got := call.contextValue; got != contextValue {
		t.Fatalf("metrics context value = %v, want original request context value", got)
	}
	if got, want := call.serverID, fixture.row.ID.String(); got != want {
		t.Fatalf("metrics server ID = %q, want %q", got, want)
	}
}

func TestConvertServerToSummaryDistinguishesFreshStaleAndMissingMetrics(t *testing.T) {
	now := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	serverID := mustUUID(t, "10000000-0000-0000-0000-000000000099")
	tests := []struct {
		name        string
		metrics     map[string]cache.ServerMetrics
		wantPlayers int
		wantCPU     float64
		wantMemory  float64
		wantLast    string
	}{
		{
			name: "fresh observation is projected",
			metrics: map[string]cache.ServerMetrics{serverID.String(): {
				PlayerCount:  7,
				CPUUsage:     12.5,
				MemoryUsage:  768,
				LastActivity: now.Add(-time.Minute),
				UpdatedAt:    now.Add(-cache.DefaultMetricsFreshness),
			}},
			wantPlayers: 7,
			wantCPU:     12.5,
			wantMemory:  768,
			wantLast:    formatTimestamp(now.Add(-time.Minute)),
		},
		{
			name: "stale retained observation is unavailable",
			metrics: map[string]cache.ServerMetrics{serverID.String(): {
				PlayerCount:  7,
				CPUUsage:     12.5,
				MemoryUsage:  768,
				LastActivity: now.Add(-time.Minute),
				UpdatedAt:    now.Add(-cache.DefaultMetricsFreshness - time.Nanosecond),
			}},
		},
		{name: "missing observation is unavailable"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &HTTPNetworkScopedRequest{
				metricsStore: &serverMapperMetricsStore{metrics: test.metrics},
				clock:        clock.NewFixed(now),
			}

			summary, err := request.convertServerToSummary(t.Context(), db.Server{
				ID:         serverID,
				Properties: []byte("{}"),
			})

			if err != nil {
				t.Fatalf("convert server summary: %v", err)
			}
			if summary.PlayerCount != test.wantPlayers ||
				summary.CPUUsage != test.wantCPU ||
				summary.MemoryUsage != test.wantMemory ||
				summary.LastActivity != test.wantLast {
				t.Fatalf("live metrics projection = %#v, want players=%d cpu=%v memory=%v last=%q",
					summary, test.wantPlayers, test.wantCPU, test.wantMemory, test.wantLast)
			}
		})
	}
}

func TestConvertServerToSummaryReturnsReportedHeapUsage(t *testing.T) {
	serverID := mustUUID(t, "10000000-0000-0000-0000-000000000098")
	request := &HTTPNetworkScopedRequest{metricsStore: &serverMapperMetricsStore{
		heapUsagesMB: map[string]float64{serverID.String(): 384.5},
	}}

	summary, err := request.convertServerToSummary(t.Context(), db.Server{ID: serverID, Properties: []byte("{}")})

	if err != nil {
		t.Fatalf("convert server summary: %v", err)
	}
	if summary.HeapUsage == nil || *summary.HeapUsage != 384.5 {
		t.Fatalf("HeapUsage = %v, want 384.5", summary.HeapUsage)
	}
}

func TestConvertServerToSummaryOmitsHeapUsageWithoutReport(t *testing.T) {
	serverID := mustUUID(t, "10000000-0000-0000-0000-000000000097")
	request := &HTTPNetworkScopedRequest{metricsStore: &serverMapperMetricsStore{}}

	summary, err := request.convertServerToSummary(t.Context(), db.Server{ID: serverID, Properties: []byte("{}")})
	if err != nil {
		t.Fatalf("convert server summary: %v", err)
	}

	summaryJSON, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("marshal server summary: %v", err)
	}
	if strings.Contains(string(summaryJSON), "heap_usage") {
		t.Fatalf("summary JSON = %s, want no heap_usage", summaryJSON)
	}
}

func TestConvertServerRowToSummaryRejectsStoredPropertiesThatAreNotAnObject(t *testing.T) {
	row := reachableServerSummaryRows(t)[0].row
	row.Properties = []byte(`[]`)
	request := &HTTPNetworkScopedRequest{metricsStore: &serverMapperMetricsStore{}}

	got, err := request.convertServerRowToSummary(t.Context(), row)
	if err == nil {
		t.Fatal("convert server summary error = nil, want JSON shape error")
	}
	if !reflect.DeepEqual(got, models.ServerSummary{}) {
		t.Fatalf("summary = %#v, want zero value", got)
	}
}

func testServerSummaryRowAdapter(
	t *testing.T,
	convert func(
		context.Context,
		*HTTPNetworkScopedRequest,
		db.ListServersWithFiltersRow,
	) (models.ServerSummary, error),
) {
	t.Helper()

	fixtures := reachableServerSummaryRows(t)

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			contextValue := new(int)
			metricsStore := &serverMapperMetricsStore{
				metrics: map[string]cache.ServerMetrics{
					fixture.row.ID.String(): fixture.metrics,
				},
			}
			request := &HTTPNetworkScopedRequest{
				metricsStore: metricsStore,
				clock:        clock.NewFixed(fixture.metrics.UpdatedAt),
			}
			ctx := context.WithValue(t.Context(), serverMapperContextKey{}, contextValue)

			got, err := convert(ctx, request, fixture.row)
			if err != nil {
				t.Fatalf("convert server summary: %v", err)
			}
			if !reflect.DeepEqual(got, fixture.want) {
				t.Fatalf("summary = %#v, want %#v", got, fixture.want)
			}
			if len(metricsStore.calls) != 1 {
				t.Fatalf("metrics calls = %d, want 1", len(metricsStore.calls))
			}
			call := metricsStore.calls[0]
			if got := call.contextValue; got != contextValue {
				t.Fatalf("metrics context value = %v, want original request context value", got)
			}
			if got, want := call.serverID, fixture.row.ID.String(); got != want {
				t.Fatalf("metrics server ID = %q, want %q", got, want)
			}
		})
	}
}

func reachableServerSummaryRows(t *testing.T) []struct {
	name    string
	row     db.ListServersWithFiltersRow
	metrics cache.ServerMetrics
	want    models.ServerSummary
} {
	t.Helper()

	groupServerID := mustUUID(t, "10000000-0000-0000-0000-000000000001")
	groupNetworkID := mustUUID(t, "20000000-0000-0000-0000-000000000001")
	groupID := mustUUID(t, "30000000-0000-0000-0000-000000000001")
	groupServerhostID := mustUUID(t, "40000000-0000-0000-0000-000000000001")
	blueprintID := mustUUID(t, "50000000-0000-0000-0000-000000000001")
	groupCreatedAt := mapperTimestamptz(2026, time.July, 1, 2, 3, 4)
	groupUpdatedAt := mapperTimestamptz(2026, time.July, 2, 3, 4, 5)
	blueprintCreatedAt := mapperTimestamptz(2026, time.June, 3, 4, 5, 6)
	blueprintUpdatedAt := mapperTimestamptz(2026, time.June, 4, 5, 6, 7)
	groupServerCreatedAt := mapperTimestamptz(2026, time.July, 3, 4, 5, 6)
	groupServerUpdatedAt := mapperTimestamptz(2026, time.July, 4, 5, 6, 7)
	groupLastActivity := time.Date(2026, time.July, 5, 6, 7, 8, 900, time.UTC)
	groupIDString := groupID.String()
	groupServerhostIDString := groupServerhostID.String()
	blueprintIDString := blueprintID.String()
	groupSourceType := "blueprint"
	groupName := "lobby"
	groupType := "PROXY"
	groupDeploymentStrategy := "rolling"
	blueprintName := "velocity"
	blueprintConfigurator := "simplecloud"
	blueprintMinecraftVersion := "1.21.8"
	blueprintServerURL := "https://example.invalid/velocity.jar"
	blueprintServerSoftware := "VELOCITY"
	blueprintSoftwareVersion := "3.4.0"

	persistentServerID := mustUUID(t, "10000000-0000-0000-0000-000000000002")
	persistentNetworkID := mustUUID(t, "20000000-0000-0000-0000-000000000002")
	persistentID := mustUUID(t, "60000000-0000-0000-0000-000000000002")
	persistentServerhostID := mustUUID(t, "40000000-0000-0000-0000-000000000002")
	persistentDetailServerhostID := mustUUID(t, "70000000-0000-0000-0000-000000000002")
	persistentCreatedAt := mapperTimestamptz(2026, time.May, 1, 2, 3, 4)
	persistentUpdatedAt := mapperTimestamptz(2026, time.May, 2, 3, 4, 5)
	persistentServerCreatedAt := mapperTimestamptz(2026, time.May, 3, 4, 5, 6)
	persistentServerUpdatedAt := mapperTimestamptz(2026, time.May, 4, 5, 6, 7)
	persistentLastActivity := time.Date(2026, time.May, 5, 6, 7, 8, 901, time.UTC)
	persistentIDString := persistentID.String()
	persistentServerhostIDString := persistentServerhostID.String()
	persistentDetailServerhostIDString := persistentDetailServerhostID.String()
	persistentName := "survival"
	persistentType := "SERVER"
	persistentSourceType := "image"
	persistentImage := "ghcr.io/simplecloud/minecraft:1.21.8"

	return []struct {
		name    string
		row     db.ListServersWithFiltersRow
		metrics cache.ServerMetrics
		want    models.ServerSummary
	}{
		{
			name: "server group with blueprint and absent persistent server join",
			row: db.ListServersWithFiltersRow{
				ID:                groupServerID,
				McNetworkID:       groupNetworkID,
				ServerGroupID:     groupID,
				ServerhostID:      groupServerhostID,
				NumericalID:       17,
				Ip:                pgtype.Text{String: "192.0.2.17", Valid: true},
				Port:              pgtype.Int8{Int64: 25577, Valid: true},
				MinMemory:         768,
				MaxMemory:         2304,
				MaxPlayers:        120,
				Properties:        []byte(`{"motd":"group server","online_mode":false}`),
				State:             "AVAILABLE",
				CreatedAt:         groupServerCreatedAt,
				UpdatedAt:         groupServerUpdatedAt,
				ServerGroupIDFull: groupID,
				ServerGroupName:   pgtype.Text{String: groupName, Valid: true},
				ServerGroupType:   pgtype.Text{String: groupType, Valid: true},
				ServerGroupTags:   []string{"public", "proxy"},
				ServerGroupProperties: []byte(
					`{"forced_hosts":{"play.example.invalid":"lobby"},"prevent_client_proxy_connections":false}`,
				),
				ServerGroupDeploymentStrategy: pgtype.Text{
					String: groupDeploymentStrategy,
					Valid:  true,
				},
				ServerGroupDeploymentConfig: []byte(
					`{"strategy":"whitelist","hosts":[{"name":"edge-a","priority":0}]}`,
				),
				ServerGroupScalingConfig: []byte(
					`{"min_servers":0,"max_servers":4,"scaling_mode":"SERVERS","available_slots":10}`,
				),
				ServerGroupWorkflowsConfig: []byte(
					`{"when":{"start":["prepare"],"stop":[]},"manual":["restart"]}`,
				),
				ServerGroupSourceType:     pgtype.Text{String: groupSourceType, Valid: true},
				ServerGroupBlueprintID:    blueprintID,
				ServerGroupCreatedAt:      groupCreatedAt,
				ServerGroupUpdatedAt:      groupUpdatedAt,
				BlueprintIDFull:           blueprintID,
				BlueprintName:             pgtype.Text{String: blueprintName, Valid: true},
				BlueprintConfigurator:     pgtype.Text{String: blueprintConfigurator, Valid: true},
				BlueprintMinecraftVersion: pgtype.Text{String: blueprintMinecraftVersion, Valid: true},
				BlueprintServerUrl:        pgtype.Text{String: blueprintServerURL, Valid: true},
				BlueprintServerSoftware:   pgtype.Text{String: blueprintServerSoftware, Valid: true},
				BlueprintSoftwareVersion:  pgtype.Text{String: blueprintSoftwareVersion, Valid: true},
				BlueprintRuntimeConfig:    []byte(`{"java_version":21,"flags":["-XX:+UseG1GC"]}`),
				BlueprintWorkflowSteps:    []string{"download", "configure"},
				BlueprintCreatedAt:        blueprintCreatedAt,
				BlueprintUpdatedAt:        blueprintUpdatedAt,
			},
			metrics: cache.ServerMetrics{
				PlayerCount:  37,
				CPUUsage:     42.25,
				MemoryUsage:  1536.5,
				LastActivity: groupLastActivity,
				UpdatedAt:    groupLastActivity,
			},
			want: models.ServerSummary{
				ServerID:      groupServerID.String(),
				NetworkID:     groupNetworkID.String(),
				ServerGroupID: &groupIDString,
				ServerhostID:  &groupServerhostIDString,
				NumericalID:   17,
				IP:            mapperPointer("192.0.2.17"),
				Port:          mapperPointer(int64(25577)),
				MinMemory:     768,
				MaxMemory:     2304,
				MaxPlayers:    120,
				PlayerCount:   37,
				State:         "AVAILABLE",
				CPUUsage:      42.25,
				MemoryUsage:   1536.5,
				Properties: map[string]interface{}{
					"motd":        "group server",
					"online_mode": false,
				},
				LastActivity: formatTimestamp(groupLastActivity),
				CreatedAt:    formatTimestamptz(groupServerCreatedAt),
				UpdatedAt:    formatTimestamptz(groupServerUpdatedAt),
				ServerGroup: &models.ServerGroupInfo{
					ID:   &groupIDString,
					Name: &groupName,
					Type: &groupType,
					Tags: []string{"public", "proxy"},
					Properties: map[string]interface{}{
						"forced_hosts": map[string]interface{}{
							"play.example.invalid": "lobby",
						},
						"prevent_client_proxy_connections": false,
					},
					DeploymentStrategy: &groupDeploymentStrategy,
					DeploymentConfig: map[string]interface{}{
						"strategy": "whitelist",
						"hosts": []interface{}{
							map[string]interface{}{
								"name":     "edge-a",
								"priority": float64(0),
							},
						},
					},
					ScalingConfig: map[string]interface{}{
						"min_servers":     float64(0),
						"max_servers":     float64(4),
						"scaling_mode":    "SERVERS",
						"available_slots": float64(10),
					},
					WorkflowsConfig: map[string]interface{}{
						"when": map[string]interface{}{
							"start": []interface{}{"prepare"},
							"stop":  []interface{}{},
						},
						"manual": []interface{}{"restart"},
					},
					Source: &models.SourceInfo{
						Type: &groupSourceType,
						Blueprint: &models.BlueprintInfo{
							ID:               &blueprintIDString,
							Name:             &blueprintName,
							Configurator:     &blueprintConfigurator,
							MinecraftVersion: &blueprintMinecraftVersion,
							ServerURL:        &blueprintServerURL,
							ServerSoftware:   &blueprintServerSoftware,
							SoftwareVersion:  &blueprintSoftwareVersion,
							RuntimeConfig: map[string]interface{}{
								"java_version": float64(21),
								"flags":        []interface{}{"-XX:+UseG1GC"},
							},
							WorkflowSteps: []string{"download", "configure"},
							CreatedAt:     mapperPointer(formatTimestamptz(blueprintCreatedAt)),
							UpdatedAt:     mapperPointer(formatTimestamptz(blueprintUpdatedAt)),
						},
					},
					CreatedAt: mapperPointer(formatTimestamptz(groupCreatedAt)),
					UpdatedAt: mapperPointer(formatTimestamptz(groupUpdatedAt)),
				},
			},
		},
		{
			name: "persistent server with image and absent server group join",
			row: db.ListServersWithFiltersRow{
				ID:                              persistentServerID,
				McNetworkID:                     persistentNetworkID,
				PersistentServerID:              persistentID,
				ServerhostID:                    persistentServerhostID,
				NumericalID:                     0,
				Ip:                              pgtype.Text{String: "198.51.100.24", Valid: true},
				Port:                            pgtype.Int8{Int64: 25565, Valid: true},
				MinMemory:                       1024,
				MaxMemory:                       8192,
				MaxPlayers:                      64,
				Properties:                      []byte(`{"difficulty":"hard","spawn_protection":0}`),
				State:                           "INGAME",
				CreatedAt:                       persistentServerCreatedAt,
				UpdatedAt:                       persistentServerUpdatedAt,
				PersistentServerIDFull:          persistentID,
				PersistentServerName:            pgtype.Text{String: persistentName, Valid: true},
				PersistentServerType:            pgtype.Text{String: persistentType, Valid: true},
				PersistentServerMinMemory:       pgtype.Int4{Int32: 0, Valid: true},
				PersistentServerMaxMemory:       pgtype.Int4{Int32: 4096, Valid: true},
				PersistentServerMaxPlayers:      pgtype.Int4{Int32: 0, Valid: true},
				PersistentServerTags:            []string{"survival", "private"},
				PersistentServerProperties:      []byte(`{"view-distance":12,"hardcore":false}`),
				PersistentServerServerhostID:    persistentDetailServerhostID,
				PersistentServerWorkflowsConfig: []byte(`{"when":{"start":["restore"],"stop":[]},"manual":["backup"]}`),
				PersistentServerSourceType:      pgtype.Text{String: persistentSourceType, Valid: true},
				PersistentServerImage:           pgtype.Text{String: persistentImage, Valid: true},
				PersistentServerActive:          pgtype.Bool{Bool: false, Valid: true},
				PersistentServerCreatedAt:       persistentCreatedAt,
				PersistentServerUpdatedAt:       persistentUpdatedAt,
			},
			metrics: cache.ServerMetrics{
				PlayerCount:  0,
				CPUUsage:     0,
				MemoryUsage:  0,
				LastActivity: persistentLastActivity,
				UpdatedAt:    persistentLastActivity,
			},
			want: models.ServerSummary{
				ServerID:           persistentServerID.String(),
				NetworkID:          persistentNetworkID.String(),
				PersistentServerID: &persistentIDString,
				ServerhostID:       &persistentServerhostIDString,
				NumericalID:        0,
				IP:                 mapperPointer("198.51.100.24"),
				Port:               mapperPointer(int64(25565)),
				MinMemory:          1024,
				MaxMemory:          8192,
				MaxPlayers:         64,
				PlayerCount:        0,
				State:              "INGAME",
				CPUUsage:           0,
				MemoryUsage:        0,
				Properties: map[string]interface{}{
					"difficulty":       "hard",
					"spawn_protection": float64(0),
				},
				LastActivity: formatTimestamp(persistentLastActivity),
				CreatedAt:    formatTimestamptz(persistentServerCreatedAt),
				UpdatedAt:    formatTimestamptz(persistentServerUpdatedAt),
				PersistentServer: &models.PersistentServerInfo{
					ID:         &persistentIDString,
					Name:       &persistentName,
					Type:       &persistentType,
					MinMemory:  mapperPointer(0),
					MaxMemory:  mapperPointer(4096),
					MaxPlayers: mapperPointer(0),
					Tags:       []string{"survival", "private"},
					Properties: map[string]interface{}{
						"view-distance": float64(12),
						"hardcore":      false,
					},
					ServerhostID: &persistentDetailServerhostIDString,
					Workflows: &models.WorkflowsConfig{
						When: models.WorkflowWhen{
							Start: []string{"restore"},
							Stop:  []string{},
						},
						Manual: []string{"backup"},
					},
					Source: &models.SourceConfig{
						Type:  persistentSourceType,
						Image: &persistentImage,
					},
					Active:    mapperPointer(false),
					CreatedAt: mapperPointer(formatTimestamptz(persistentCreatedAt)),
					UpdatedAt: mapperPointer(formatTimestamptz(persistentUpdatedAt)),
				},
			},
		},
	}
}

func mapperTimestamptz(year int, month time.Month, day, hour, minute, second int) pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:  time.Date(year, month, day, hour, minute, second, 123456789, time.UTC),
		Valid: true,
	}
}

func mapperPointer[T any](value T) *T {
	return &value
}
