//go:build integration

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/testsupport"
	"github.com/jackc/pgx/v5/pgconn"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	conversionNetworkID      = "41000000-0000-0000-0000-000000000091"
	conversionOtherNetworkID = "41000000-0000-0000-0000-000000000092"
	conversionSourceID       = "61000000-0000-0000-0000-000000000091"
	conversionHostID         = "71000000-0000-0000-0000-000000000091"
	conversionOtherHostID    = "71000000-0000-0000-0000-000000000092"
	conversionPluginID       = "51000000-0000-0000-0000-000000000091"
	conversionCollectionID   = "81000000-0000-0000-0000-000000000091"
	conversionBlueprintID    = "91000000-0000-0000-0000-000000000091"
)

type conversionFixture struct {
	database          *testsupport.Database
	scoped            *HTTPNetworkScopedRequest
	groupToPersistent bool
}

func newConversionFixture(t *testing.T, groupToPersistent bool) conversionFixture {
	t.Helper()
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	f := conversionFixture{database: database, scoped: newPersistentServerAtomicityRequest(t, database, conversionNetworkID), groupToPersistent: groupToPersistent}
	f.scoped.authResult.IsFullAccess = true
	f.exec(t, `INSERT INTO mc_networks(id,name) VALUES ($1,'conversion'),($2,'other')`, conversionNetworkID, conversionOtherNetworkID)
	f.exec(t, `INSERT INTO serverhosts(id,mc_network_id,host_name,maximum_memory,serverhost_gateway_slug) VALUES ($1,$2,'host-a',8192,'host-a'),($3,$4,'other-host',8192,'other-host')`, conversionHostID, conversionNetworkID, conversionOtherHostID, conversionOtherNetworkID)
	f.exec(t, `INSERT INTO blueprints(id,mc_network_id,name,configurator,minecraft_version,server_url,server_software,software_version) VALUES ($1,$2,'blueprint','paper','1.21','https://example.test/server.jar','paper','latest')`, conversionBlueprintID, conversionNetworkID)
	f.exec(t, `INSERT INTO plugins(id,mc_network_id,name,source_type,source_value) VALUES ($1,$2,'plugin','url','https://example.test/plugin.jar')`, conversionPluginID, conversionNetworkID)
	f.exec(t, `INSERT INTO plugin_collections(id,mc_network_id,name) VALUES ($1,$2,'collection')`, conversionCollectionID, conversionNetworkID)
	f.exec(t, `INSERT INTO plugin_collection_plugins(mc_network_id,plugin_collection_id,plugin_id,version,required) VALUES ($1,$2,$3,'collection-version',false)`, conversionNetworkID, conversionCollectionID, conversionPluginID)
	extraColumns, extraValues := "deployment_strategy,deployment_config,scaling_config", `'blacklist','{"strategy":"blacklist","hosts":[]}','`+conversionScalingJSON+`'`
	if !groupToPersistent {
		extraColumns, extraValues = "serverhost_id", "'"+conversionHostID+"'"
	}
	f.exec(t, fmt.Sprintf(`INSERT INTO %s (id,mc_network_id,name,type,min_memory,max_memory,max_players,priority,tags,properties,workflows_config,source_type,image,active,%s)
 VALUES ($1,$2,'conversion-source','PROXY',512,2048,42,7,ARRAY['lobby','eu'],'{"nested":{"enabled":true},"number":9007199254740993}',
 '{"when":{"start":["prepare"],"stop":["save"]},"manual":["backup"]}','image','example/server:v1',false,%s)`, f.sourceTable(), extraColumns, extraValues), conversionSourceID, conversionNetworkID)
	f.exec(t, fmt.Sprintf(`INSERT INTO plugin_assignments(mc_network_id,plugin_id,%s,version,required) VALUES ($1,$2,$3,'pinned-version',true)`, f.sourceColumn()), conversionNetworkID, conversionPluginID, conversionSourceID)
	f.exec(t, fmt.Sprintf(`INSERT INTO plugin_collection_assignments(mc_network_id,plugin_collection_id,%s) VALUES ($1,$2,$3)`, f.sourceColumn()), conversionNetworkID, conversionCollectionID, conversionSourceID)
	return f
}

func (f conversionFixture) sourceTable() string {
	if f.groupToPersistent {
		return "server_groups"
	}
	return "persistent_servers"
}
func (f conversionFixture) targetTable() string {
	if f.groupToPersistent {
		return "persistent_servers"
	}
	return "server_groups"
}
func (f conversionFixture) sourceColumn() string {
	if f.groupToPersistent {
		return "server_group_id"
	}
	return "persistent_server_id"
}
func (f conversionFixture) targetColumn() string {
	if f.groupToPersistent {
		return "persistent_server_id"
	}
	return "server_group_id"
}
func (f conversionFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := f.database.DB().Exec(t.Context(), query, args...)
	require.NoError(t, err)
}
func (f conversionFixture) body() string {
	if f.groupToPersistent {
		return `{"serverhost_id":"` + conversionHostID + `"}`
	}
	return `{"deployment":{"hosts":[{"name":"host-a","priority":5}]},"scaling":` + conversionScalingJSON + `}`
}
func (f conversionFixture) convert(body string) *httptest.ResponseRecorder {
	path, handler := "/v0/server-groups/convert-to-persistent?server_group_id=", (*HTTPNetworkScopedRequest).handleConvertGroupToPersistent
	if !f.groupToPersistent {
		path, handler = "/v0/persistent-servers/convert-to-group?persistent_server_id=", (*HTTPNetworkScopedRequest).handleConvertPersistentToGroup
	}
	return exercisePersistentServerAtomicityHandler(f.scoped, http.MethodPost, path+conversionSourceID, body, handler)
}
func (f conversionFixture) commonSettings(t *testing.T, table, id string) string {
	t.Helper()
	var data []byte
	require.NoError(t, f.database.DB().QueryRow(t.Context(), fmt.Sprintf(`SELECT to_jsonb(c) FROM (SELECT name,type,min_memory,max_memory,max_players,priority,tags,properties,workflows_config,source_type,blueprint_id,image,active FROM %s WHERE id=$1) c`, table), id).Scan(&data))
	return string(data)
}
func (f conversionFixture) assignments(t *testing.T, table string) string {
	t.Helper()
	var data []byte
	require.NoError(t, f.database.DB().QueryRow(t.Context(), fmt.Sprintf(`SELECT jsonb_agg(to_jsonb(a)-'server_group_id'-'persistent_server_id'-'updated_at' ORDER BY id) FROM %s a`, table)).Scan(&data))
	return string(data)
}
func (f conversionFixture) subscribe(t *testing.T) *natsgo.Subscription {
	t.Helper()
	sub, err := webIntegrationEnvironment.NATS().SubscribeSync(conversionNetworkID + ".event.>")
	require.NoError(t, err)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	t.Cleanup(func() { require.NoError(t, sub.Unsubscribe()) })
	return sub
}

func TestServerConversionPreservesSettingsAndAssignments(t *testing.T) {
	for _, forward := range []bool{true, false} {
		for _, sourceType := range []string{"image", "blueprint"} {
			t.Run(fmt.Sprintf("forward=%t/%s", forward, sourceType), func(t *testing.T) {
				f := newConversionFixture(t, forward)
				if sourceType == "blueprint" {
					f.exec(t, fmt.Sprintf(`UPDATE %s SET source_type='blueprint',blueprint_id=$1,image=NULL`, f.sourceTable()), conversionBlueprintID)
				}
				before := f.commonSettings(t, f.sourceTable(), conversionSourceID)
				plugins, collections := f.assignments(t, "plugin_assignments"), f.assignments(t, "plugin_collection_assignments")
				sub := f.subscribe(t)
				response := f.convert(f.body())
				require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
				var body map[string]any
				require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
				targetID := body[f.targetColumn()].(string)
				assert.NotEqual(t, conversionSourceID, targetID)
				assert.JSONEq(t, before, f.commonSettings(t, f.targetTable(), targetID))
				assert.JSONEq(t, plugins, f.assignments(t, "plugin_assignments"))
				assert.JSONEq(t, collections, f.assignments(t, "plugin_collection_assignments"))
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.sourceTable(), 0)
				for _, table := range []string{"plugin_assignments", "plugin_collection_assignments"} {
					assertDatabaseCount(t, f.database.DB(), fmt.Sprintf("SELECT count(*) FROM %s WHERE %s=$1 AND %s IS NULL", table, f.targetColumn(), f.sourceColumn()), 1, targetID)
				}
				if forward {
					assert.Equal(t, conversionHostID, body["serverhost_id"])
				} else {
					deployment := body["deployment"].(map[string]any)
					assert.Equal(t, "whitelist", deployment["strategy"])
					assert.Equal(t, "host-a", deployment["hosts"].([]any)[0].(map[string]any)["name"])
					scaling, _ := json.Marshal(body["scaling"])
					assert.JSONEq(t, conversionScalingJSON, string(scaling))
				}
				first, err := sub.NextMsg(time.Second)
				require.NoError(t, err)
				second, err := sub.NextMsg(time.Second)
				require.NoError(t, err)
				sourceEvent, targetEvent := "group", "persistent-server"
				if !forward {
					sourceEvent, targetEvent = targetEvent, sourceEvent
				}
				assert.Equal(t, conversionNetworkID+".event."+sourceEvent+".deleted", first.Subject)
				assert.Equal(t, conversionNetworkID+".event."+targetEvent+".created", second.Subject)
				assert.Equal(t, http.StatusNotFound, f.convert(f.body()).Code)
				_, err = sub.NextMsg(50 * time.Millisecond)
				assert.ErrorIs(t, err, natsgo.ErrTimeout)
			})
		}
	}
}

func TestServerConversionEmptyHostsAllowAll(t *testing.T) {
	f := newConversionFixture(t, false)
	response := f.convert(`{"deployment":{"hosts":[]},"scaling":` + conversionScalingJSON + `}`)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var deployment []byte
	var strategy string
	require.NoError(t, f.database.DB().QueryRow(t.Context(), `SELECT deployment_strategy,deployment_config FROM server_groups`).Scan(&strategy, &deployment))
	assert.Equal(t, "blacklist", strategy)
	assert.JSONEq(t, `{"strategy":"blacklist","hosts":[]}`, string(deployment))
}

func TestServerConversionConflictsAndRollback(t *testing.T) {
	for _, forward := range []bool{true, false} {
		for _, scenario := range []string{"active", "QUEUED", "STARTING", "RUNNING", "STOPPING", "STOPPED", "CLEANUP", "name conflict", "delete failure", "assignment failure", "other network", "foreign host"} {
			t.Run(fmt.Sprintf("forward=%t/%s", forward, scenario), func(t *testing.T) {
				f := newConversionFixture(t, forward)
				status := http.StatusConflict
				body := f.body()
				switch scenario {
				case "active":
					f.exec(t, "UPDATE "+f.sourceTable()+" SET active=true")
				case "name conflict":
					if forward {
						f.exec(t, `INSERT INTO persistent_servers(mc_network_id,name,type,min_memory,max_memory,max_players,workflows_config,source_type,image,active) VALUES ($1,'CONVERSION-SOURCE','SERVER',512,1024,20,'{}','image','example/other',false)`, conversionNetworkID)
					} else {
						f.exec(t, `INSERT INTO server_groups(mc_network_id,name,type,min_memory,max_memory,max_players,deployment_strategy,deployment_config,scaling_config,workflows_config,source_type,image,active) VALUES ($1,'CONVERSION-SOURCE','SERVER',512,1024,20,'blacklist','{}','{}','{}','image','example/other',false)`, conversionNetworkID)
					}
				case "delete failure", "assignment failure":
					status = http.StatusInternalServerError
					f.exec(t, `CREATE FUNCTION fail_conversion() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'injected conversion failure'; END; $$ LANGUAGE plpgsql`)
					if scenario == "delete failure" {
						f.exec(t, fmt.Sprintf(`CREATE TRIGGER fail_conversion BEFORE DELETE ON %s FOR EACH ROW EXECUTE FUNCTION fail_conversion()`, f.sourceTable()))
					} else {
						f.exec(t, `CREATE TRIGGER fail_conversion BEFORE UPDATE ON plugin_collection_assignments FOR EACH ROW EXECUTE FUNCTION fail_conversion()`)
					}
				case "other network":
					status = http.StatusNotFound
					f.scoped = newPersistentServerAtomicityRequest(t, f.database, conversionOtherNetworkID)
					f.scoped.authResult.IsFullAccess = true
				case "foreign host":
					if forward {
						status = http.StatusNotFound
						body = `{"serverhost_id":"` + conversionOtherHostID + `"}`
					} else {
						status = http.StatusBadRequest
						body = `{"deployment":{"hosts":[{"name":"other-host"}]},"scaling":` + conversionScalingJSON + `}`
					}
				default:
					f.exec(t, fmt.Sprintf(`INSERT INTO servers(mc_network_id,%s,serverhost_id,numerical_id,min_memory,max_memory,max_players,state) VALUES ($1,$2,$3,1,512,1024,20,$4)`, f.sourceColumn()), conversionNetworkID, conversionSourceID, conversionHostID, scenario)
				}
				before := f.commonSettings(t, f.sourceTable(), conversionSourceID)
				plugins, collections := f.assignments(t, "plugin_assignments"), f.assignments(t, "plugin_collection_assignments")
				sub := f.subscribe(t)
				response := f.convert(body)
				assert.Equal(t, status, response.Code, response.Body.String())
				assert.JSONEq(t, before, f.commonSettings(t, f.sourceTable(), conversionSourceID))
				assert.JSONEq(t, plugins, f.assignments(t, "plugin_assignments"))
				assert.JSONEq(t, collections, f.assignments(t, "plugin_collection_assignments"))
				targetCount := 0
				if scenario == "name conflict" {
					targetCount = 1
				}
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.targetTable(), targetCount)
				_, err := sub.NextMsg(30 * time.Millisecond)
				assert.ErrorIs(t, err, natsgo.ErrTimeout)
			})
		}
	}
}

func TestServerConversionRejectsPendingGroupOperations(t *testing.T) {
	for _, operation := range []string{"pending start", "failed start", "rolling restart"} {
		t.Run(operation, func(t *testing.T) {
			f := newConversionFixture(t, true)
			table := "manual_server_starts"
			if operation == "rolling restart" {
				table = "rolling_restarts"
				f.exec(t, `INSERT INTO rolling_restarts(mc_network_id,server_group_id,started_at) VALUES ($1,$2,NOW())`, conversionNetworkID, conversionSourceID)
			} else {
				status := "pending"
				if operation == "failed start" {
					status = "failed"
				}
				f.exec(t, `INSERT INTO manual_server_starts(mc_network_id,server_group_id,status) VALUES ($1,$2,$3)`, conversionNetworkID, conversionSourceID, status)
			}
			response := f.convert(f.body())
			assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
			assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+table, 1)
			assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM persistent_servers", 0)
		})
	}
}

// A server registration holds a key-share lock on its parent until commit.
// Conversion must wait for it, then reject the newly committed instance.
func TestServerConversionRacingStartCommitsFirst(t *testing.T) {
	for _, forward := range []bool{true, false} {
		t.Run(fmt.Sprintf("forward=%t", forward), func(t *testing.T) {
			f := newConversionFixture(t, forward)
			tx, err := f.database.Pool().Begin(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
			_, err = tx.Exec(t.Context(), f.startSQL(), conversionNetworkID, conversionSourceID, conversionHostID)
			require.NoError(t, err)
			result := make(chan *httptest.ResponseRecorder, 1)
			go func() { result <- f.convert(f.body()) }()
			f.waitForLockWaiters(t, 1)
			require.NoError(t, tx.Commit(t.Context()))
			response := receiveConversionResult(t, result)
			assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
			assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.targetTable(), 0)
			assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM servers", 1)
		})
	}
}

// Pause conversion at deletion, after it has locked the source and moved the
// assignments. Both a stale start and a second conversion must wait for commit.
func TestServerConversionRacesAfterSourceLock(t *testing.T) {
	for _, forward := range []bool{true, false} {
		for _, competitor := range []string{"start", "conversion"} {
			t.Run(fmt.Sprintf("forward=%t/%s", forward, competitor), func(t *testing.T) {
				f := newConversionFixture(t, forward)
				gate, err := f.database.Pool().Begin(t.Context())
				require.NoError(t, err)
				t.Cleanup(func() { _ = gate.Rollback(context.Background()) })
				_, err = gate.Exec(t.Context(), `SELECT pg_advisory_xact_lock(91091)`)
				require.NoError(t, err)
				f.exec(t, `CREATE FUNCTION pause_conversion() RETURNS trigger AS $$ BEGIN PERFORM pg_advisory_xact_lock(91091); RETURN OLD; END; $$ LANGUAGE plpgsql`)
				f.exec(t, fmt.Sprintf(`CREATE TRIGGER pause_conversion BEFORE DELETE ON %s FOR EACH ROW EXECUTE FUNCTION pause_conversion()`, f.sourceTable()))
				sub := f.subscribe(t)
				winner := make(chan *httptest.ResponseRecorder, 1)
				go func() { winner <- f.convert(f.body()) }()
				f.waitForLockWaiters(t, 1)
				startResult := make(chan error, 1)
				loser := make(chan *httptest.ResponseRecorder, 1)
				if competitor == "start" {
					go func() {
						_, err := f.database.DB().Exec(t.Context(), f.startSQL(), conversionNetworkID, conversionSourceID, conversionHostID)
						startResult <- err
					}()
				} else {
					go func() { loser <- f.convert(f.body()) }()
				}
				f.waitForLockWaiters(t, 2)
				require.NoError(t, gate.Commit(t.Context()))
				response := receiveConversionResult(t, winner)
				require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
				if competitor == "start" {
					select {
					case err := <-startResult:
						var pgErr *pgconn.PgError
						require.ErrorAs(t, err, &pgErr)
						assert.Equal(t, "23503", pgErr.Code)
					case <-time.After(5 * time.Second):
						t.Fatal("racing start did not complete")
					}
				} else {
					assert.Equal(t, http.StatusNotFound, receiveConversionResult(t, loser).Code)
				}
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.sourceTable(), 0)
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.targetTable(), 1)
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM servers", 0)
				for range 2 {
					_, err := sub.NextMsg(time.Second)
					require.NoError(t, err)
				}
				_, err = sub.NextMsg(50 * time.Millisecond)
				assert.ErrorIs(t, err, natsgo.ErrTimeout)
			})
		}
	}
}

func (f conversionFixture) startSQL() string {
	return fmt.Sprintf(`INSERT INTO servers(mc_network_id,%s,serverhost_id,numerical_id,min_memory,max_memory,max_players,state) VALUES ($1,$2,$3,1,512,1024,20,'QUEUED')`, f.sourceColumn())
}

func (f conversionFixture) waitForLockWaiters(t *testing.T, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var count int
		err := f.database.DB().QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'`).Scan(&count)
		return err == nil && count >= want
	}, 5*time.Second, 10*time.Millisecond, "expected %d blocked operations", want)
}

func receiveConversionResult(t *testing.T, result <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case response := <-result:
		return response
	case <-time.After(5 * time.Second):
		t.Fatal("conversion did not complete")
		return nil
	}
}

func TestServerConversionRejectsScalingOverflowWithoutMutation(t *testing.T) {
	for _, field := range []string{"min_servers", "max_servers", "available_slots"} {
		for _, value := range []int64{math.MaxInt32 + 1, math.MinInt32 - 1} {
			t.Run(fmt.Sprintf("%s/%d", field, value), func(t *testing.T) {
				f := newConversionFixture(t, false)
				before := f.commonSettings(t, f.sourceTable(), conversionSourceID)
				plugins := f.assignments(t, "plugin_assignments")
				collections := f.assignments(t, "plugin_collection_assignments")
				sub := f.subscribe(t)
				response := f.convert(conversionScalingBoundaryBody(field, value))
				require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
				assert.Contains(t, response.Body.String(), "out of range for a 32-bit integer")
				assert.JSONEq(t, before, f.commonSettings(t, f.sourceTable(), conversionSourceID))
				assert.JSONEq(t, plugins, f.assignments(t, "plugin_assignments"))
				assert.JSONEq(t, collections, f.assignments(t, "plugin_collection_assignments"))
				assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM server_groups", 0)
				_, err := sub.NextMsg(30 * time.Millisecond)
				assert.ErrorIs(t, err, natsgo.ErrTimeout)
			})
		}
	}
}
