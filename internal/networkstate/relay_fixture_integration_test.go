//go:build integration

package networkstate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/logger"
	controllernats "controller-v2/internal/nats"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

var (
	integrationEnvironment *testsupport.Environment
	logOutput              = &synchronizedBuffer{}
)

func TestMain(m *testing.M) {
	logger.InitializeWithMultipleWriters("info", os.Stdout, logOutput)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	integrationEnvironment = environment

	code := m.Run()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	closeCancel()
	os.Exit(code)
}

const (
	relayControllerID     = "relay-test-controller"
	secondControllerID    = "relay-test-second-controller"
	sequentialWriteRounds = 150
	concurrentWriters     = 8
	concurrentWrites      = 60
)

func connectNATSManager(t *testing.T) (*controllernats.ConnectionManager, *natsgo.Conn) {
	t.Helper()
	connection, err := natsgo.Connect(integrationEnvironment.NATSURL())
	require.NoError(t, err)
	manager := controllernats.NewConnectionManager(connection)
	t.Cleanup(manager.Close)
	return manager, connection
}

type relayTest struct {
	pool      *pgxpool.Pool
	networkID pgtype.UUID
	metrics   cache.MetricsStore
	publisher *capturingPublisher
	relay     *networkstate.Relay
	loader    *networkstate.NetworkStateLoader
	copy      *referenceCopy
	// lastPulse is the last pulse applyMessages passed over.
	lastPulse *pb.StatePulse
}

func newRelayTest(t *testing.T) *relayTest {
	t.Helper()
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	config, err := pgxpool.ParseConfig(database.URL())
	require.NoError(t, err)
	config.MaxConns = 2 * concurrentWriters
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	var networkID pgtype.UUID
	_, err = pool.Exec(t.Context(), `INSERT INTO controllers (id) VALUES ($1)`, relayControllerID)
	require.NoError(t, err)
	err = pool.QueryRow(t.Context(),
		`INSERT INTO mc_networks (name, assigned_controller_id, state_copy_mode) VALUES ('relay', $1, 'sync') RETURNING id`,
		relayControllerID).Scan(&networkID)
	require.NoError(t, err)

	metrics := cache.MustNewMetricsStore(t.Context(), cache.Config{})
	t.Cleanup(func() { require.NoError(t, metrics.Close()) })
	fixture := &relayTest{
		pool:      pool,
		networkID: networkID,
		metrics:   metrics,
		publisher: &capturingPublisher{},
		loader:    networkstate.NewNetworkStateLoader(pool, metrics, time.Now),
		copy:      newReferenceCopy(),
	}
	fixture.relay = fixture.newRelay(pool, fixture.publisher)
	return fixture
}

func (r *relayTest) newRelay(database networkstate.PrimaryDatabase, publisher networkstate.SubjectPublisher) *networkstate.Relay {
	return networkstate.NewRelay(database, publisher, r.metrics, time.Now, relayControllerID)
}

// newSecondControllersRelay returns the relay of a second controller, which
// owns no network until a test assigns one to it.
func (r *relayTest) newSecondControllersRelay(t *testing.T) *networkstate.Relay {
	t.Helper()
	_, err := r.pool.Exec(t.Context(), `INSERT INTO controllers (id) VALUES ($1)`, secondControllerID)
	require.NoError(t, err)
	return networkstate.NewRelay(r.pool, r.publisher, r.metrics, time.Now, secondControllerID)
}

func (r *relayTest) assignNetwork(t *testing.T, controllerID pgtype.Text) {
	t.Helper()
	_, err := r.pool.Exec(t.Context(),
		`UPDATE mc_networks SET assigned_controller_id = $2 WHERE id = $1`, r.networkID, controllerID)
	require.NoError(t, err)
}

func (r *relayTest) insertServerhostWithKeepAlive(t *testing.T, lastKeepAlive time.Time) {
	t.Helper()
	_, err := r.pool.Exec(t.Context(),
		`INSERT INTO serverhosts (mc_network_id, host_name, maximum_memory, serverhost_gateway_slug, last_keep_alive)
		VALUES ($1, 'relay-host', 1024, 'relay-host', $2)`, r.networkID, lastKeepAlive)
	require.NoError(t, err)
}

func (r *relayTest) setCopyMode(t *testing.T, storedCopyMode string) {
	t.Helper()
	_, err := r.pool.Exec(t.Context(),
		`UPDATE mc_networks SET state_copy_mode = $2 WHERE id = $1`, r.networkID, storedCopyMode)
	require.NoError(t, err)
}

func (r *relayTest) loadChecksum(t *testing.T) (revision, checksum uint64) {
	t.Helper()
	state, err := r.loader.Load(t.Context(), r.networkID)
	require.NoError(t, err)
	return state.GetRevision(), loadReferenceCopy(state).computeChecksum()
}

func (r *relayTest) applyMessages(t *testing.T, messages []publishedMessage) {
	t.Helper()
	for _, message := range messages {
		if message.subject == networkstate.BuildPulseSubject(r.networkID) {
			r.lastPulse = &pb.StatePulse{}
			require.NoError(t, proto.Unmarshal(message.data, r.lastPulse))
			continue
		}
		require.Equal(t, networkstate.BuildBatchSubject(r.networkID), message.subject)
		var batch pb.StateBatch
		require.NoError(t, proto.Unmarshal(message.data, &batch))
		r.copy.apply(t, &batch)
	}
}

func (r *relayTest) requireCopyEqualsSnapshot(t *testing.T, when string) {
	t.Helper()
	state, err := r.loader.Load(t.Context(), r.networkID)
	require.NoError(t, err)
	require.Equal(t, state.GetRevision(), r.copy.revision, "%s: the copy is at another revision", when)
	require.Equal(t, state.GetHistoryId(), r.copy.historyID, when)
	require.Equal(t, encodeItemsByID(state.GetServers()), r.copy.servers, "%s: servers differ", when)
	require.Equal(t, encodeItemsByID(state.GetServerGroups()), r.copy.serverGroups, "%s: server groups differ", when)
	require.Equal(t, encodeItemsByID(state.GetPersistentServers()), r.copy.persistentServers, "%s: persistent servers differ", when)
}

func (r *relayTest) requirePulseChecksumEqualsCopy(t *testing.T, when string) {
	t.Helper()
	require.NotNil(t, r.lastPulse, "%s: no pulse went out", when)
	require.Equal(t, r.copy.revision, r.lastPulse.GetRevision(), "%s: the pulse states another revision", when)
	require.True(t, r.lastPulse.HasChecksum(), "%s: the pulse carries no checksum", when)
	require.Equal(t, r.copy.computeChecksum(), r.lastPulse.GetChecksum(), "%s: the copy's checksum differs from the pulse's", when)
}

// requireNoRelayedChangesLeft checks that the change log holds no entry at or
// below the stored relayed revision, which no round needs again.
func (r *relayTest) requireNoRelayedChangesLeft(t *testing.T, when string) {
	t.Helper()
	stored := readStoredRelayedRevision(t, r)
	var relayedEntries int
	err := r.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM network_state_changes WHERE mc_network_id = $1 AND revision <= $2`,
		r.networkID, int64(stored)).Scan(&relayedEntries)
	require.NoError(t, err)
	require.Zero(t, relayedEntries, "%s: the change log keeps relayed entries", when)
}

// referenceCopy applies batches the way a client must: only a batch that
// starts at or below its revision and ends above it, item by item.
type referenceCopy struct {
	historyID         uint64
	revision          uint64
	servers           map[string]string
	serverGroups      map[string]string
	persistentServers map[string]string
	// contentHashes is keyed by the kind's map name and the id, because ids
	// of different kinds may be equal.
	contentHashes map[string]uint64
}

func newReferenceCopy() *referenceCopy {
	return &referenceCopy{
		servers:           map[string]string{},
		serverGroups:      map[string]string{},
		persistentServers: map[string]string{},
		contentHashes:     map[string]uint64{},
	}
}

func loadReferenceCopy(state *pb.NetworkState) *referenceCopy {
	loaded := newReferenceCopy()
	loaded.historyID = state.GetHistoryId()
	loaded.revision = state.GetRevision()
	replaceItems(loaded.servers, loaded.contentHashes, "servers", state.GetServers(), nil)
	replaceItems(loaded.serverGroups, loaded.contentHashes, "server_groups", state.GetServerGroups(), nil)
	replaceItems(loaded.persistentServers, loaded.contentHashes, "persistent_servers", state.GetPersistentServers(), nil)
	return loaded
}

func (c *referenceCopy) computeChecksum() uint64 {
	var checksum uint64
	for _, contentHash := range c.contentHashes {
		checksum ^= contentHash
	}
	return checksum
}

func (c *referenceCopy) apply(t *testing.T, batch *pb.StateBatch) {
	t.Helper()
	if c.revision > 0 {
		require.Equal(t, c.historyID, batch.GetHistoryId())
	}
	require.LessOrEqual(t, batch.GetBaseRevision(), c.revision, "a batch skipped revisions")
	require.Greater(t, batch.GetRevision(), c.revision, "a batch went out twice")
	require.NotEqual(t, batch.GetBaseRevision(), batch.GetRevision(), "the relay found a gap in the change log")
	c.applyItems(batch)
}

func (c *referenceCopy) applyItems(batch *pb.StateBatch) {
	c.historyID = batch.GetHistoryId()
	c.revision = batch.GetRevision()
	replaceItems(c.servers, c.contentHashes, "servers", batch.GetServers(), batch.GetDeletedServerIds())
	replaceItems(c.serverGroups, c.contentHashes, "server_groups", batch.GetServerGroups(), batch.GetDeletedServerGroupIds())
	replaceItems(c.persistentServers, c.contentHashes, "persistent_servers", batch.GetPersistentServers(), batch.GetDeletedPersistentServerIds())
}

type hashedItem interface {
	proto.Message
	GetId() []byte
	GetContentHash() uint64
}

func replaceItems[T hashedItem](items map[string]string, contentHashes map[string]uint64, kind string, changed []T, deletedIDs [][]byte) {
	for _, item := range changed {
		items[string(item.GetId())] = encodeItem(item)
		contentHashes[kind+"/"+string(item.GetId())] = item.GetContentHash()
	}
	for _, deletedID := range deletedIDs {
		delete(items, string(deletedID))
		delete(contentHashes, kind+"/"+string(deletedID))
	}
}

func encodeItemsByID[T hashedItem](items []T) map[string]string {
	byID := make(map[string]string, len(items))
	for _, item := range items {
		byID[string(item.GetId())] = encodeItem(item)
	}
	return byID
}

func encodeItem(item proto.Message) string {
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(item)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

type synchronizedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

type publishedMessage struct {
	subject string
	data    []byte
}

type capturingPublisher struct {
	mu       sync.Mutex
	messages []publishedMessage
}

func (p *capturingPublisher) Publish(subject string, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages = append(p.messages, publishedMessage{subject: subject, data: data})
	return nil
}

func (p *capturingPublisher) takeAll() []publishedMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	messages := p.messages
	p.messages = nil
	return messages
}

// takeThrough takes the messages up to and including the first one on
// subject, if one was published, and leaves the later ones.
func (p *capturingPublisher) takeThrough(subject string) ([]publishedMessage, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for index, message := range p.messages {
		if message.subject == subject {
			taken := p.messages[: index+1 : index+1]
			p.messages = p.messages[index+1:]
			return taken, true
		}
	}
	return nil, false
}

func (p *capturingPublisher) decodeLastPulse(t *testing.T, networkID pgtype.UUID) *pb.StatePulse {
	t.Helper()
	var pulse *pb.StatePulse
	for _, message := range p.takeAll() {
		if message.subject == networkstate.BuildPulseSubject(networkID) {
			pulse = &pb.StatePulse{}
			require.NoError(t, proto.Unmarshal(message.data, pulse))
		}
	}
	require.NotNil(t, pulse, "no pulse went out")
	return pulse
}

// randomWriter writes to its own blueprints, groups and persistent servers,
// so that writers running at once never pick another writer's rows.
type randomWriter struct {
	pool      *pgxpool.Pool
	networkID pgtype.UUID
	prefix    string

	blueprints        []pgtype.UUID
	groups            []pgtype.UUID
	nextNumericalID   int32
	groupServers      []pgtype.UUID
	persistentServers []pgtype.UUID
	created           int
}

func newRandomWriter(pool *pgxpool.Pool, networkID pgtype.UUID, index int) *randomWriter {
	return &randomWriter{pool: pool, networkID: networkID, prefix: fmt.Sprintf("w%d", index)}
}

func (w *randomWriter) writeOnce(ctx context.Context, random *rand.Rand) error {
	switch choice := random.IntN(10); {
	case choice == 0 || len(w.groups) == 0:
		_, err := w.createGroupWithServer(ctx)
		return err
	case choice == 1:
		return w.exec(ctx, `INSERT INTO servers (mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, properties)
			VALUES ($1, $2, $3, 512, 1024, 20, $4)`,
			w.networkID, w.groups[random.IntN(len(w.groups))], w.takeNextNumericalID(), randomProperties(random))
	case choice == 2:
		return w.createPersistentServer(ctx, random)
	case choice == 3 && len(w.groupServers) > 0:
		return w.exec(ctx, `UPDATE servers SET state = $2, ip = $3, port = $4, updated_at = clock_timestamp() WHERE id = $1`,
			w.groupServers[random.IntN(len(w.groupServers))], randomState(random), fmt.Sprintf("10.0.0.%d", random.IntN(250)), 30000+random.IntN(1000))
	case choice == 4 && len(w.groupServers) > 0:
		return w.exec(ctx, `UPDATE servers SET properties = $2 WHERE id = $1`,
			w.groupServers[random.IntN(len(w.groupServers))], randomProperties(random))
	case choice == 5:
		return w.exec(ctx, `UPDATE server_groups SET properties = $2, tags = $3 WHERE id = $1`,
			w.groups[random.IntN(len(w.groups))], randomProperties(random), []string{fmt.Sprintf("t%d", random.IntN(5))})
	case choice == 6 && len(w.groupServers) > 0:
		return w.deleteGroupServer(ctx, random.IntN(len(w.groupServers)))
	case choice == 7 && len(w.persistentServers) > 0:
		return w.deletePersistentServer(ctx, random.IntN(len(w.persistentServers)))
	case choice == 8 && len(w.groupServers) > 0:
		return w.writeServerAndGroupAfterLockingServer(ctx,
			w.groupServers[random.IntN(len(w.groupServers))], w.groups[random.IntN(len(w.groups))])
	default:
		return w.deleteLastGroup(ctx)
	}
}

func (w *randomWriter) createGroupWithServer(ctx context.Context) (pgtype.UUID, error) {
	w.created++
	var blueprint, group, server pgtype.UUID
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO blueprints
			(mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version, runtime_config, workflow_steps)
			VALUES ($1, $2, 'PAPER', '1.21', 'https://example.invalid/paper.jar', 'PAPER', '1', '{"java":21}', ARRAY['download'])
			RETURNING id`, w.networkID, fmt.Sprintf("%s-blueprint-%d", w.prefix, w.created)).Scan(&blueprint); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO server_groups
			(mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, blueprint_id)
			VALUES ($1, $2, 'SERVER', 512, 1024, 20, 'RECREATE', 'blueprint', $3)
			RETURNING id`, w.networkID, fmt.Sprintf("%s-group-%d", w.prefix, w.created), blueprint).Scan(&group); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO servers
			(mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state)
			VALUES ($1, $2, $3, 512, 1024, 20, 'AVAILABLE')
			RETURNING id`, w.networkID, group, w.takeNextNumericalID()).Scan(&server)
	})
	if err != nil {
		return pgtype.UUID{}, err
	}
	w.blueprints = append(w.blueprints, blueprint)
	w.groups = append(w.groups, group)
	w.groupServers = append(w.groupServers, server)
	return server, nil
}

func (w *randomWriter) createPersistentServer(ctx context.Context, random *rand.Rand) error {
	w.created++
	var persistentServer pgtype.UUID
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO persistent_servers
			(mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image, properties)
			VALUES ($1, $2, 'SERVER', 1024, 2048, 50, 'image', 'survival:latest', $3)
			RETURNING id`, w.networkID, fmt.Sprintf("%s-persistent-%d", w.prefix, w.created), randomProperties(random)).Scan(&persistentServer); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO servers
			(mc_network_id, persistent_server_id, numerical_id, min_memory, max_memory, max_players)
			VALUES ($1, $2, 1, 1024, 2048, 50)`, w.networkID, persistentServer)
		return err
	})
	if err != nil {
		return err
	}
	w.persistentServers = append(w.persistentServers, persistentServer)
	return nil
}

func (w *randomWriter) deleteGroupServer(ctx context.Context, index int) error {
	if err := w.exec(ctx, `DELETE FROM servers WHERE id = $1`, w.groupServers[index]); err != nil {
		return err
	}
	w.groupServers = append(w.groupServers[:index], w.groupServers[index+1:]...)
	return nil
}

func (w *randomWriter) deletePersistentServer(ctx context.Context, index int) error {
	persistentServer := w.persistentServers[index]
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM servers WHERE persistent_server_id = $1`, persistentServer); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM persistent_servers WHERE id = $1`, persistentServer)
		return err
	})
	if err != nil {
		return err
	}
	w.persistentServers = append(w.persistentServers[:index], w.persistentServers[index+1:]...)
	return nil
}

func (w *randomWriter) writeServerAndGroupAfterLockingServer(ctx context.Context, server, group pgtype.UUID) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM servers WHERE id = $1 FOR UPDATE`, server); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE server_groups SET max_players = max_players + 1 WHERE id = $1`, group); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE servers SET max_players = max_players + 1 WHERE id = $1`, server)
		return err
	})
}

// deleteLastGroup deletes the newest group, its servers and its blueprint in
// one transaction.
func (w *randomWriter) deleteLastGroup(ctx context.Context) error {
	group := w.groups[len(w.groups)-1]
	blueprint := w.blueprints[len(w.blueprints)-1]
	var deletedServers []pgtype.UUID
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM servers WHERE server_group_id = $1 RETURNING id`, group)
		if err != nil {
			return err
		}
		deletedServers, err = pgx.CollectRows(rows, pgx.RowTo[pgtype.UUID])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM server_groups WHERE id = $1`, group); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM blueprints WHERE id = $1`, blueprint)
		return err
	})
	if err != nil {
		return err
	}
	w.groups = w.groups[:len(w.groups)-1]
	w.blueprints = w.blueprints[:len(w.blueprints)-1]
	w.groupServers = removeIDs(w.groupServers, deletedServers)
	return nil
}

func (w *randomWriter) takeNextNumericalID() int32 {
	w.nextNumericalID++
	return w.nextNumericalID
}

func (w *randomWriter) exec(ctx context.Context, sql string, arguments ...any) error {
	_, err := w.pool.Exec(ctx, sql, arguments...)
	return err
}

func removeIDs(ids, removed []pgtype.UUID) []pgtype.UUID {
	removedSet := make(map[[16]byte]bool, len(removed))
	for _, id := range removed {
		removedSet[id.Bytes] = true
	}
	kept := ids[:0]
	for _, id := range ids {
		if !removedSet[id.Bytes] {
			kept = append(kept, id)
		}
	}
	return kept
}

func randomState(random *rand.Rand) string {
	states := []string{"QUEUED", "PREPARING", "STARTING", "AVAILABLE", "INGAME", "STOPPING"}
	return states[random.IntN(len(states))]
}

func randomProperties(random *rand.Rand) []byte {
	values := []string{`{}`, `{"motd":"hi"}`, `{"nested":{"a":[1,2,{"b":null}]}}`, `{"large":12345678901234567890}`, `{"html":"<b>&</b>"}`}
	return []byte(values[random.IntN(len(values))])
}

// failoverPublisher gives the database another install id right after it
// published as many batches as failOverAfterBatch, so the history id changes
// between that round's publish and its store, as a failover would.
type failoverPublisher struct {
	capturingPublisher
	pool               *pgxpool.Pool
	networkID          pgtype.UUID
	failOverAfterBatch int
	publishedBatches   int
	failoverErrs       chan error
}

func (p *failoverPublisher) Publish(subject string, data []byte) error {
	if err := p.capturingPublisher.Publish(subject, data); err != nil {
		return err
	}
	if subject != networkstate.BuildBatchSubject(p.networkID) {
		return nil
	}
	p.publishedBatches++
	if p.publishedBatches != p.failOverAfterBatch {
		return nil
	}
	_, err := p.pool.Exec(context.Background(), `UPDATE network_state_install SET install_id = gen_random_uuid()`)
	p.failoverErrs <- err
	return nil
}

func readStoredRelayedRevision(t *testing.T, fixture *relayTest) uint64 {
	t.Helper()
	var stored int64
	err := fixture.pool.QueryRow(t.Context(),
		`SELECT COALESCE((SELECT relayed_revision FROM network_state_relayed_revisions WHERE mc_network_id = $1), 0)`,
		fixture.networkID).Scan(&stored)
	require.NoError(t, err)
	return uint64(stored)
}

func decodeBatches(t *testing.T, networkID pgtype.UUID, messages []publishedMessage) []*pb.StateBatch {
	t.Helper()
	var batches []*pb.StateBatch
	for _, message := range messages {
		if message.subject != networkstate.BuildBatchSubject(networkID) {
			continue
		}
		batch := &pb.StateBatch{}
		require.NoError(t, proto.Unmarshal(message.data, batch))
		batches = append(batches, batch)
	}
	return batches
}

type failingPublisher struct {
	oversized bool
	attempts  int
}

func (p *failingPublisher) Publish(string, []byte) error {
	p.attempts++
	if p.oversized && p.attempts == 1 {
		return natsgo.ErrMaxPayload
	}
	return errors.New("nats unreachable")
}

// formerOwnerPublisher stands in for a former owner that, while this relay
// publishes its batch, relays a newer write and stores that write's revision.
type formerOwnerPublisher struct {
	capturingPublisher
	pool      *pgxpool.Pool
	networkID pgtype.UUID
	storeErrs chan error
}

func (p *formerOwnerPublisher) Publish(subject string, data []byte) error {
	if err := p.capturingPublisher.Publish(subject, data); err != nil {
		return err
	}
	if subject != networkstate.BuildBatchSubject(p.networkID) {
		return nil
	}
	p.storeErrs <- p.relayANewerWrite()
	return nil
}

func (p *formerOwnerPublisher) relayANewerWrite() error {
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, `UPDATE servers SET properties = '{"former_owner":true}' WHERE mc_network_id = $1`, p.networkID); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO network_state_relayed_revisions (mc_network_id, relayed_revision)
		SELECT mc_network_id, revision FROM network_state_revisions WHERE mc_network_id = $1
		ON CONFLICT (mc_network_id) DO UPDATE SET relayed_revision = EXCLUDED.relayed_revision`, p.networkID)
	return err
}

// writeDuringReadDatabase changes every server of a network from a second
// connection right before a transaction's first query of the servers table,
// after the transaction read its revision.
type writeDuringReadDatabase struct {
	*pgxpool.Pool
	networkID pgtype.UUID
	wrote     atomic.Bool
}

func (d *writeDuringReadDatabase) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	tx, err := d.Pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &writeDuringReadTx{Tx: tx, database: d}, nil
}

type writeDuringReadTx struct {
	pgx.Tx
	database *writeDuringReadDatabase
}

func (tx *writeDuringReadTx) Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error) {
	readsServers := strings.Contains(sql, "FROM servers")
	if readsServers && tx.database.wrote.CompareAndSwap(false, true) {
		_, err := tx.database.Exec(ctx, `UPDATE servers SET state = 'INGAME' WHERE mc_network_id = $1`, tx.database.networkID)
		if err != nil {
			return nil, err
		}
	}
	return tx.Tx.Query(ctx, sql, arguments...)
}

// rowReadCountingDatabase counts the reads of server, server group and
// persistent server rows in its transactions.
type rowReadCountingDatabase struct {
	*pgxpool.Pool
	rowReads atomic.Int32
}

func (d *rowReadCountingDatabase) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	tx, err := d.Pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &rowReadCountingTx{Tx: tx, database: d}, nil
}

type rowReadCountingTx struct {
	pgx.Tx
	database *rowReadCountingDatabase
}

func (tx *rowReadCountingTx) Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error) {
	for _, table := range []string{"FROM servers", "FROM server_groups", "FROM persistent_servers"} {
		if strings.Contains(sql, table) {
			tx.database.rowReads.Add(1)
		}
	}
	return tx.Tx.Query(ctx, sql, arguments...)
}

// writeWithoutTrigger runs sql with the replica role, which skips ordinary
// triggers, as a restore or a hand-made fix can.
func writeWithoutTrigger(t *testing.T, fixture *relayTest, sql string, arguments ...any) {
	t.Helper()
	err := pgx.BeginFunc(t.Context(), fixture.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), sql, arguments...)
		return err
	})
	require.NoError(t, err)
}

func countLogged(level, message, networkID string) int {
	count := 0
	for line := range strings.Lines(logOutput.String()) {
		if strings.Contains(line, `"level":"`+level+`"`) &&
			strings.Contains(line, message) &&
			strings.Contains(line, networkID) {
			count++
		}
	}
	return count
}

var unownedNetworkID = pgtype.UUID{Bytes: [16]byte{15: 0xee}, Valid: true}

// waitForPublished returns the data of the next message on subject, dropping
// the messages before it.
func waitForPublished(t *testing.T, publisher *capturingPublisher, subject string) []byte {
	t.Helper()
	messages := waitForPublishedThrough(t, publisher, subject)
	return messages[len(messages)-1].data
}

// waitForPublishedThrough takes the messages up to and including the next one
// on subject, and leaves the later ones.
func waitForPublishedThrough(t *testing.T, publisher *capturingPublisher, subject string) []publishedMessage {
	t.Helper()
	var taken []publishedMessage
	require.Eventually(t, func() bool {
		var found bool
		taken, found = publisher.takeThrough(subject)
		return found
	}, 5*time.Second, 5*time.Millisecond, "nothing was published on %s", subject)
	return taken
}
