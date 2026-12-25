//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// registerAuditServerhost registers a serverhost with the network directly,
// without an audit event.
func registerAuditServerhost(t *testing.T, scoped *HTTPNetworkScopedRequest) db.Serverhost {
	t.Helper()
	serverhost, err := scoped.queries.RegisterServerhost(t.Context(), db.RegisterServerhostParams{HostName: "audit-host", MaximumMemory: 4096})
	require.NoError(t, err)
	return serverhost
}

func TestRegisterEncryptionKeyRecordsAuditEventOnlyWhenStored(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		serverhost := registerAuditServerhost(t, scoped)
		pemKey, _, _ := secretAuditKey(t)

		response := serveAuditIntegrationCall(t, scoped, registerKeyCall(t, serverhost.ID.String()))

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.Equal(t, "serverhosts.register_encryption_key", events[0].Action)
		require.Equal(t, "serverhosts", events[0].ResourceType)
		require.Equal(t, serverhost.ID.String(), events[0].ResourceID)
		require.Equal(t, pgtype.Text{String: "audit-host", Valid: true}, events[0].ResourceName)
		require.JSONEq(t, `{"public_key_pem": {"changed": true}}`, string(events[0].Changes))
		requireNoSecretsInEvents(t, events, pemSecrets(pemKey)...)

		// The key is registered now, so registering again stores nothing.
		for _, call := range []auditHandlerCall{registerKeyCall(t, serverhost.ID.String()), registerKeyCall(t, "")} {
			response = serveAuditIntegrationCall(t, scoped, call)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		}
		require.Len(t, listAllAuditEvents(t, scoped), 1, "a registration that stores nothing records nothing")
		return nil
	}))
}

func TestRegisterEncryptionKeyWithoutServerhostRecordsTheNetwork(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)

		response := serveAuditIntegrationCall(t, scoped, registerKeyCall(t, ""))

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.Equal(t, scoped.networkID, events[0].ResourceID)
		require.False(t, events[0].ResourceName.Valid)
		return nil
	}))
}

func TestRegisterEncryptionKeyRollsBackStoredKeyWhenAuditFails(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		occupyAuditEventID(t, scoped)

		response := serveAuditIntegrationCall(t, scoped, registerKeyCall(t, ""))

		require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
		_, err := scoped.queries.GetNetworkEncryptionKey(t.Context())
		require.ErrorIs(t, err, pgx.ErrNoRows, "the key must roll back with the failed audit insert")
		require.Len(t, listAllAuditEvents(t, scoped), 1, "only the occupying event exists")

		// The next serverhost can still claim the key.
		scoped.idGenerator = nil
		response = serveAuditIntegrationCall(t, scoped, registerKeyCall(t, ""))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var registered models.RegisterEncryptionKeyResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &registered))
		require.True(t, registered.Accepted)
		return nil
	}))
}

func serverhostCallFor(call auditHandlerCall, serverhostID pgtype.UUID) auditHandlerCall {
	call.path = strings.Replace(call.path, auditSecretsTestServerhostID, serverhostID.String(), 1)
	return call
}

func TestServerhostWritesRecordAuditEvents(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		scoped := newSecretsAuditRequest(t, database)
		stepTime := time.Now()
		step := func(call auditHandlerCall, wantStatus int) db.AuditEvent {
			t.Helper()
			stepTime = stepTime.Add(time.Second)
			scoped.clock = clock.NewFixed(stepTime)
			response := serveAuditIntegrationCall(t, scoped, call)
			require.Equal(t, wantStatus, response.Code, response.Body.String())
			events := listAllAuditEvents(t, scoped)
			requireNoSecretsInEvents(t, events, serverhostSecrets...)
			return events[0]
		}

		registered := step(registerServerhostCall, http.StatusCreated)
		require.Equal(t, "serverhosts.register", registered.Action)
		require.Equal(t, pgtype.Text{String: "host-a", Valid: true}, registered.ResourceName)
		require.JSONEq(t, `{
			"host_name": {"from": null, "to": "host-a"},
			"maximum_memory": {"from": null, "to": 8192},
			"serverhost_access_mode": {"from": null, "to": "MANAGED_GATEWAY"},
			"deactivated": {"from": null, "to": false}
		}`, string(registered.Changes))
		var serverhostID pgtype.UUID
		require.NoError(t, serverhostID.Scan(registered.ResourceID))

		updated := step(serverhostCallFor(updateServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, "serverhosts.update", updated.Action)
		require.Equal(t, registered.ResourceID, updated.ResourceID)
		require.JSONEq(t, `{
			"host_name": {"from": "host-a", "to": "host-b"},
			"serverhost_access_mode": {"from": "MANAGED_GATEWAY", "to": "CUSTOM_DIRECT"},
			"serverhost_custom_url": {"changed": true}
		}`, string(updated.Changes))

		unchanged := step(serverhostCallFor(updateServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, updated.ID, unchanged.ID, "an update that changes nothing records nothing")

		deactivated := step(serverhostCallFor(deactivateServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, "serverhosts.deactivate", deactivated.Action)
		require.JSONEq(t, `{"deactivated": {"from": false, "to": true}}`, string(deactivated.Changes))

		reactivated := step(serverhostCallFor(reactivateServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, "serverhosts.reactivate", reactivated.Action)
		require.JSONEq(t, `{"deactivated": {"from": true, "to": false}}`, string(reactivated.Changes))

		deactivated = step(serverhostCallFor(deactivateServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, "serverhosts.deactivate", deactivated.Action)

		deleted := step(serverhostCallFor(deleteServerhostCall, serverhostID), http.StatusOK)
		require.Equal(t, "serverhosts.delete", deleted.Action)
		require.Equal(t, pgtype.Text{String: "host-b", Valid: true}, deleted.ResourceName)
		require.JSONEq(t, `{
			"host_name": {"from": "host-b", "to": null},
			"maximum_memory": {"from": 8192, "to": null},
			"serverhost_access_mode": {"from": "CUSTOM_DIRECT", "to": null},
			"serverhost_custom_url": {"changed": true},
			"deactivated": {"from": true, "to": null}
		}`, string(deleted.Changes))
		require.Len(t, listAllAuditEvents(t, scoped), 6)
		return nil
	}))
}

func TestServerhostWritesRollBackWhenAuditFails(t *testing.T) {
	for _, test := range []struct {
		name string
		call auditHandlerCall
	}{
		{name: "register", call: registerServerhostCall},
		{name: "update", call: updateServerhostCall},
		{name: "deactivate", call: deactivateServerhostCall},
		{name: "delete", call: deleteServerhostCall},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				scoped := newSecretsAuditRequest(t, database)
				serverhost := registerAuditServerhost(t, scoped)
				before, err := scoped.queries.ListServerhosts(t.Context())
				require.NoError(t, err)
				occupyAuditEventID(t, scoped)

				response := serveAuditIntegrationCall(t, scoped, serverhostCallFor(test.call, serverhost.ID))

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := scoped.queries.ListServerhosts(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				require.Len(t, listAllAuditEvents(t, scoped), 1, "only the occupying event exists")
				return nil
			}))
		})
	}
}

// addNetworkPassword stores a password named name for scoped's network. Its
// hash is never checked.
func addNetworkPassword(t *testing.T, scoped *HTTPNetworkScopedRequest, name string) db.McNetworkPassword {
	t.Helper()
	password, err := scoped.queries.AddNetworkPassword(t.Context(), networkpassword.Hash("unchecked"), pgtype.Text{String: name, Valid: true})
	require.NoError(t, err)
	return password
}

func networkPasswordNames(t *testing.T, database testsupport.DBTX, networkID pgtype.UUID) []string {
	t.Helper()
	rows, err := database.Query(t.Context(),
		`SELECT name FROM mc_network_passwords WHERE mc_network_id = $1 ORDER BY name`, networkID)
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}

func TestServerhostDeleteDeletesOnlyThePasswordsNamedForIt(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		ctx := t.Context()
		scoped := newSecretsAuditRequest(t, database)
		deletedHost := registerAuditServerhost(t, scoped)
		keptHost, err := scoped.queries.RegisterServerhost(ctx, db.RegisterServerhostParams{HostName: "kept-host", MaximumMemory: 4096})
		require.NoError(t, err)
		deletedHostPasswordName := "serverhost-" + deletedHost.ID.String()
		keptHostPasswordName := "serverhost-" + keptHost.ID.String()
		uniqueSuffix := "-mh8x2k1c"
		hostPassword := addNetworkPassword(t, scoped, deletedHostPasswordName)
		uniqueHostPassword := addNetworkPassword(t, scoped, deletedHostPasswordName+uniqueSuffix)
		nameExtendingTheHostID := deletedHostPasswordName + "x"
		keptPasswordNames := []string{"default", nameExtendingTheHostID, keptHostPasswordName, keptHostPasswordName + uniqueSuffix}
		for _, name := range keptPasswordNames {
			addNetworkPassword(t, scoped, name)
		}
		otherNetworkID := mustPatchUUID("10000000-0000-0000-0000-000000000002")
		_, err = database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'other-network')`, otherNetworkID)
		require.NoError(t, err)
		_, err = database.Exec(ctx, `INSERT INTO mc_network_passwords (mc_network_id, password_hash, name)
			VALUES ($1, 'unchecked', $2)`, otherNetworkID, deletedHostPasswordName)
		require.NoError(t, err)
		// The caller authenticates with one of the passwords the delete removes.
		scoped.authResult.APIKeyID = hostPassword.ID.String()
		authCache := cache.NewAuthCache(cache.NewMemoryStore(time.Minute, 10), time.Minute)
		require.NoError(t, authCache.SetValidKeyID(ctx, scoped.networkID, "unchecked", hostPassword.ID.String()))
		scoped.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(db.New(database), authCache, nil)

		response := serveAuditIntegrationCall(t, scoped, serverhostCallFor(deleteServerhostCall, deletedHost.ID))

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		_, cached := authCache.ValidKeyID(ctx, scoped.networkID, "unchecked")
		require.False(t, cached, "the auth cache forgets the deleted password")
		require.ElementsMatch(t, keptPasswordNames, networkPasswordNames(t, database, mustPatchUUID(scoped.networkID)))
		require.Equal(t, []string{deletedHostPasswordName}, networkPasswordNames(t, database, otherNetworkID),
			"another network's password with the same name stays")

		events := listAllAuditEvents(t, scoped)
		var actions []string
		deletedKeyNames := map[string]string{}
		for _, event := range events {
			require.Equal(t, "api_key", event.ActorType)
			require.Equal(t, hostPassword.ID.String(), event.ActorID)
			require.Equal(t, pgtype.Text{String: deletedHostPasswordName, Valid: true}, event.ActorName,
				"the caller's own password is named although the delete removes it")
			actions = append(actions, event.Action)
			if event.Action == "networks.delete_api_key" {
				id, name := deletedAPIKey(t, event)
				deletedKeyNames[id] = name
			}
		}
		require.ElementsMatch(t, []string{"serverhosts.delete", "networks.delete_api_key", "networks.delete_api_key"}, actions)
		require.Equal(t, map[string]string{
			hostPassword.ID.String():       deletedHostPasswordName,
			uniqueHostPassword.ID.String(): uniqueHostPassword.Name.String,
		}, deletedKeyNames)
		return nil
	}))
}

// deletedAPIKey returns the ID and name of the API key a
// networks.delete_api_key event records.
func deletedAPIKey(t *testing.T, event db.AuditEvent) (string, string) {
	t.Helper()
	var changes struct {
		ID   struct{ From string } `json:"api_key_id"`
		Name struct{ From string } `json:"api_key_name"`
	}
	require.NoError(t, json.Unmarshal(event.Changes, &changes))
	return changes.ID.From, changes.Name.From
}
