//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"controller-v2/internal/models"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// TestSecretCreateRacingAKeyDeleteStoresNothing reproduces a secret create
// that validated its fingerprint against the network key just before a key
// delete on another connection commits. The create must wait for the delete
// and then refuse, or it would store a secret no serverhost can decrypt.
func TestSecretCreateRacingAKeyDeleteStoresNothing(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	scoped := newSecretsAuditRequest(t, pool)
	registerSecretAuditKey(t, scoped)
	envelope, _ := sentinelSecretEnvelope(t, "secret-sentinel-racing-create-4f1d")

	// Connection A: the key delete, holding the key row until it commits.
	keyDelete, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = keyDelete.Rollback(ctx) })
	_, err = keyDelete.Exec(ctx, `DELETE FROM network_encryption_keys WHERE mc_network_id = $1`, scoped.networkID)
	require.NoError(t, err)

	// Connection B: the create, which still sees the committed key.
	created := make(chan *httptest.ResponseRecorder, 1)
	go func() { created <- serveAuditIntegrationCall(t, scoped, secretWriteCall(t, http.MethodPost, envelope)) }()
	waitForLockWaiter(t, pool)
	require.NoError(t, keyDelete.Commit(ctx))

	select {
	case response := <-created:
		require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	case <-time.After(10 * time.Second):
		t.Fatal("the secret create did not finish after the key delete committed")
	}
	require.Empty(t, storedSecrets(t, scoped), "no secret may outlive the key it was encrypted with")
	require.Empty(t, listAllAuditEvents(t, scoped))
}

// TestSecretUpdateForAReplacedKeyStoresNothing reproduces a secret update that
// validated its fingerprint, then waited while the secret and key were deleted
// and the secret was stored again under a new key. Its write would replace a
// secret serverhosts can decrypt with one they cannot.
func TestSecretUpdateForAReplacedKeyStoresNothing(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		pemKey, _, fingerprint := secretAuditKey(t)
		_, err := scoped.queries.ClaimNetworkEncryptionKey(t.Context(), pemKey, "replacement-fingerprint", pgtype.UUID{})
		require.NoError(t, err)
		_, err = scoped.queries.CreateNetworkSecret(t.Context(), auditTestSecretKey, "replacement-ciphertext")
		require.NoError(t, err)

		_, err = scoped.executeSecretUpdate(t.Context(), auditTestSecretKey, "deleted-key-ciphertext", fingerprint)
		require.ErrorIs(t, err, errSecretEncryptionKeyChanged)
		require.Equal(t, map[string]string{auditTestSecretKey: "replacement-ciphertext"}, storedSecrets(t, scoped))
		require.Empty(t, listAllAuditEvents(t, scoped))
		return nil
	}))
}

func TestDeleteEncryptionKeyOnlyOnceTheNetworkStoresNoSecrets(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		registerSecretAuditKey(t, scoped)
		_, _, fingerprint := secretAuditKey(t)
		_, err := scoped.queries.CreateNetworkSecret(t.Context(), auditTestSecretKey, "stored-ciphertext")
		require.NoError(t, err)

		response := serveAuditIntegrationCall(t, scoped, deleteEncryptionKeyCall)
		require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
		_, err = scoped.queries.GetNetworkEncryptionKey(t.Context())
		require.NoError(t, err, "a refused delete keeps the key")
		require.Empty(t, listAllAuditEvents(t, scoped))

		_, err = scoped.queries.DeleteNetworkSecretByKey(t.Context(), auditTestSecretKey)
		require.NoError(t, err)
		response = serveAuditIntegrationCall(t, scoped, deleteEncryptionKeyCall)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		_, err = scoped.queries.GetNetworkEncryptionKey(t.Context())
		require.ErrorIs(t, err, pgx.ErrNoRows, "the key is gone")
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.Equal(t, "secrets.delete_encryption_key", events[0].Action)
		require.Equal(t, scoped.networkID, events[0].ResourceID)
		require.JSONEq(t, `{"key_fingerprint": {"from": "`+fingerprint+`", "to": null}, "public_key_pem": {"changed": true}}`, string(events[0].Changes))

		response = serveAuditIntegrationCall(t, scoped, deleteEncryptionKeyCall)
		require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
		require.Len(t, listAllAuditEvents(t, scoped), 1, "a delete that removes nothing records nothing")

		pemKey, _, _ := secretAuditKey(t)
		response = serveAuditIntegrationCall(t, scoped, registerKeyCall(t, ""))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), `"accepted":true`, "a deleted key can be registered again")
		requireNoSecretsInEvents(t, listAllAuditEvents(t, scoped), pemSecrets(pemKey)...)
		return nil
	}))
}

// TestKeyDeleteRacingASecretCreateKeepsTheKey reproduces a key delete that
// starts while a secret create on another connection holds the key and has
// stored its secret but not committed. The delete must wait and then see the
// secret, or the secret would outlive its key.
func TestKeyDeleteRacingASecretCreateKeepsTheKey(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	scoped := newSecretsAuditRequest(t, pool)
	registerSecretAuditKey(t, scoped)

	// Connection A: the secret create, as executeSecretCreate runs it.
	secretCreate, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = secretCreate.Rollback(ctx) })
	createQueries := scoped.queries.WithExecutor(secretCreate)
	_, err = createQueries.GetNetworkEncryptionKeyForShare(ctx)
	require.NoError(t, err)
	_, err = createQueries.CreateNetworkSecret(ctx, auditTestSecretKey, "stored-ciphertext")
	require.NoError(t, err)

	// Connection B: the key delete, which has to wait for the create.
	deleted := make(chan *httptest.ResponseRecorder, 1)
	go func() { deleted <- serveAuditIntegrationCall(t, scoped, deleteEncryptionKeyCall) }()
	waitForLockWaiter(t, pool)
	require.NoError(t, secretCreate.Commit(ctx))

	select {
	case response := <-deleted:
		require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	case <-time.After(10 * time.Second):
		t.Fatal("the key delete did not finish after the secret create committed")
	}
	_, err = scoped.queries.GetNetworkEncryptionKey(ctx)
	require.NoError(t, err, "the key must outlive the secret encrypted with it")
}

// afterFirstRead runs then once the first statement through it has been read.
type afterFirstRead struct {
	testsupport.DBTX
	once sync.Once
	then func()
}

func (d *afterFirstRead) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return afterFirstReadRow{Row: d.DBTX.QueryRow(ctx, query, args...), db: d}
}

func (d *afterFirstRead) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	rows, err := d.DBTX.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return afterFirstReadRows{Rows: rows, db: d}, nil
}

type afterFirstReadRow struct {
	pgx.Row
	db *afterFirstRead
}

func (r afterFirstReadRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	r.db.once.Do(r.db.then)
	return err
}

type afterFirstReadRows struct {
	pgx.Rows
	db *afterFirstRead
}

func (r afterFirstReadRows) Close() {
	r.Rows.Close()
	r.db.once.Do(r.db.then)
}

// TestEncryptedSecretListingRacingAKeyReplacementStaysConsistent replaces the
// network key and its secret right after the listing's first statement. A
// listing that read the fingerprint and the secrets separately would label the
// new key's ciphertext with the old key's fingerprint, and serverhosts would
// decrypt it with the wrong key.
func TestEncryptedSecretListingRacingAKeyReplacementStaysConsistent(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	scoped := newSecretsAuditRequest(t, pool)
	registerSecretAuditKey(t, scoped)
	pemKey, _, fingerprint := secretAuditKey(t)
	_, err = scoped.queries.CreateNetworkSecret(ctx, auditTestSecretKey, "original-ciphertext")
	require.NoError(t, err)

	replace := scoped.queries
	scoped.queries = scoped.queries.WithExecutor(&afterFirstRead{DBTX: pool, then: func() {
		_, err := replace.DeleteNetworkSecretByKey(ctx, auditTestSecretKey)
		require.NoError(t, err)
		_, err = replace.DeleteNetworkEncryptionKey(ctx)
		require.NoError(t, err)
		_, err = replace.ClaimNetworkEncryptionKey(ctx, pemKey, "replacement-fingerprint", pgtype.UUID{})
		require.NoError(t, err)
		_, err = replace.CreateNetworkSecret(ctx, auditTestSecretKey, "replacement-ciphertext")
		require.NoError(t, err)
	}})

	response := serveAuditIntegrationCall(t, scoped, auditHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleListEncryptedSecrets,
		method:  http.MethodGet, path: "/v0/secrets/encrypted",
	})

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var listing models.ListEncryptedSecretsResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &listing))
	require.Equal(t, models.ListEncryptedSecretsResponse{
		Secrets:        []models.EncryptedSecret{{Key: auditTestSecretKey, EncryptedValue: "original-ciphertext"}},
		KeyFingerprint: fingerprint,
		Count:          1,
	}, listing)
	require.Equal(t, map[string]string{auditTestSecretKey: "replacement-ciphertext"}, storedSecrets(t, scoped), "the replacement committed")
}
