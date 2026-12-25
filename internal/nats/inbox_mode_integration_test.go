//go:build integration

package nats

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/networkscope"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
	natscontainer "github.com/testcontainers/testcontainers-go/modules/nats"
)

// changeAnnouncementSubject is where controllers wake each other's network
// state relays.
const changeAnnouncementSubject = "controller.network-state.changed"

type inboxModeJWTVerifier map[string]*auth.Claims

func (v inboxModeJWTVerifier) VerifyToken(_ context.Context, token string) (*auth.Claims, error) {
	claims, ok := v[token]
	if !ok {
		return nil, fmt.Errorf("unknown test token")
	}
	return claims, nil
}

func TestInboxModeAuthCalloutCutover(t *testing.T) {
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	issuerSeed, err := issuer.Seed()
	require.NoError(t, err)
	issuerPublic, err := issuer.PublicKey()
	require.NoError(t, err)
	authKey, err := nkeys.CreateUser()
	require.NoError(t, err)
	authPublic, err := authKey.PublicKey()
	require.NoError(t, err)
	config := fmt.Sprintf(`
listen: 0.0.0.0:4222
authorization {
  auth_callout { issuer: %s, auth_users: [%s], account: CLOUD }
}
accounts {
  CLOUD: { users: [{nkey: %s}] }
  SYS: {}
}
system_account: SYS
`, issuerPublic, authPublic, authPublic)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	container, err := natscontainer.Run(ctx,
		"nats@sha256:71092f77d707a4a81b12aca5096d6b2d2e07ad16aa57c84066940a17af74f61a",
		natscontainer.WithConfigFile(strings.NewReader(config)),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, container.Terminate(ctx))
	})
	url, err := container.ConnectionString(ctx)
	require.NoError(t, err)
	controller, err := natsgo.Connect(url, natsgo.Nkey(authPublic, authKey.Sign), natsgo.SyncQueueLen(1))
	require.NoError(t, err)
	manager := NewConnectionManager(controller)
	t.Cleanup(manager.Close)

	const password = "inbox-test-password"
	executeJWT, readJWT := signedAppJWT(t), signedAppJWT(t)
	claimsFor := func(action string) *auth.Claims {
		claims := &auth.Claims{ID: action + "-user", ExpiresAt: time.Now().Add(time.Hour).Unix()}
		for _, network := range []string{inboxNetworkA, inboxNetworkB} {
			claims.Organizations = append(claims.Organizations, auth.Organization{
				NetworkID:   network,
				Permissions: []auth.Permission{{Resource: "players", Action: action}},
			})
		}
		return claims
	}
	verifier := inboxModeJWTVerifier{executeJWT: claimsFor("execute"), readJWT: claimsFor("read")}
	authenticator := auth.NewNetworkCredentialAuthenticator(inboxPasswordQuerier{password}, nil, verifier)
	var service *AuthService
	installMode := func(mode InboxMode) {
		t.Helper()
		if service != nil {
			require.NoError(t, service.stopService())
		}
		// Replace the service with an immutable startup mode, as separate
		// controller deployments do. Never mutate the mode under active handlers.
		service = NewAuthService(manager, string(issuerSeed), authenticator, nil, networkscope.Factory{}, mode)
		require.NoError(t, service.replaceService(t.Context()))
		require.NoError(t, controller.FlushTimeout(time.Second))
	}
	installMode(InboxModeCompatibility)
	t.Cleanup(func() { require.NoError(t, service.stopService()) })

	type client struct {
		nc          *natsgo.Conn
		errors      chan error
		reconnected chan struct{}
	}
	connect := func(network, credential string) client {
		t.Helper()
		c := client{errors: make(chan error, 32), reconnected: make(chan struct{}, 1)}
		c.nc, err = natsgo.Connect(url,
			natsgo.UserInfo(network, credential),
			natsgo.CustomInboxPrefix(network+"._INBOX"),
			natsgo.ErrorHandler(func(_ *natsgo.Conn, _ *natsgo.Subscription, err error) { c.errors <- err }),
			natsgo.ReconnectHandler(func(_ *natsgo.Conn) { c.reconnected <- struct{}{} }),
			natsgo.ReconnectWait(10*time.Millisecond),
		)
		require.NoError(t, err)
		t.Cleanup(c.nc.Close)
		return c
	}
	expectPermissionError := func(t *testing.T, c client) {
		t.Helper()
		select {
		case err := <-c.errors:
			require.ErrorIs(t, err, natsgo.ErrPermissionViolation)
		case <-time.After(time.Second):
			t.Fatal("broker did not reject forbidden operation")
		}
	}
	for _, network := range []string{inboxNetworkA, inboxNetworkB} {
		_, err := controller.Subscribe(network+".player.*.kick", func(msg *natsgo.Msg) {
			_ = msg.Respond([]byte("accepted"))
		})
		require.NoError(t, err)
	}
	require.NoError(t, controller.FlushTimeout(time.Second))

	// JWT clients never get the global wildcard, even before cutover, but their
	// network-scoped requests still work.
	jwtBeforeCutover := connect(inboxNetworkA, executeJWT)
	globalSub, err := jwtBeforeCutover.nc.SubscribeSync("_INBOX.>")
	require.NoError(t, err)
	require.NoError(t, jwtBeforeCutover.nc.FlushTimeout(time.Second))
	expectPermissionError(t, jwtBeforeCutover)
	_ = globalSub.Unsubscribe()
	reply, err := jwtBeforeCutover.nc.Request(inboxNetworkA+".player.test.kick", nil, time.Second)
	require.NoError(t, err)
	require.Equal(t, "accepted", string(reply.Data))
	jwtBeforeCutover.nc.Close()

	// Password clients retain the old wildcard until cutover.
	passwordClient := connect(inboxNetworkA, password)
	legacySubscription, err := passwordClient.nc.SubscribeSync("_INBOX.>")
	require.NoError(t, err)
	require.NoError(t, passwordClient.nc.FlushTimeout(time.Second))
	reply, err = passwordClient.nc.Request(inboxNetworkA+".player.test.kick", nil, time.Second)
	require.NoError(t, err)
	require.Equal(t, "accepted", string(reply.Data))

	// Deployed password clients request on a global inbox. Exercise that exact
	// envelope; the wildcard subscription receives its reply.
	legacyReply := natsgo.NewInbox()
	require.NoError(t, passwordClient.nc.PublishRequest(inboxNetworkA+".player.test.kick", legacyReply, nil))
	msg, err := legacySubscription.NextMsg(time.Second)
	require.NoError(t, err)
	require.Equal(t, legacyReply, msg.Subject)
	require.Equal(t, "accepted", string(msg.Data))

	probeLegacy := func(payload string) {
		t.Helper()
		require.NoError(t, controller.Publish("_INBOX.other-network", []byte(payload)))
		require.NoError(t, controller.FlushTimeout(time.Second))
		msg, err := legacySubscription.NextMsg(time.Second)
		require.NoError(t, err)
		require.Equal(t, payload, string(msg.Data))
	}
	probeLegacy("before-cutover")
	installMode(InboxModeStrict)
	probeLegacy("existing-connections-still-have-old-grants")

	// Refreshing the existing connection calls auth again; its automatically
	// restored global subscription is now rejected by the real broker.
	require.NoError(t, passwordClient.nc.ForceReconnect())
	select {
	case <-passwordClient.reconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not reauthenticate after ForceReconnect")
	}
	expectPermissionError(t, passwordClient)
	_ = legacySubscription.Unsubscribe()
	reply, err = passwordClient.nc.Request(inboxNetworkA+".player.test.kick", nil, time.Second)
	require.NoError(t, err)
	require.Equal(t, "accepted", string(reply.Data))
	passwordClient.nc.Close()

	for _, network := range []string{inboxNetworkA, inboxNetworkB} {
		otherNetwork := inboxNetworkB
		if network == inboxNetworkB {
			otherNetwork = inboxNetworkA
		}
		for _, method := range []struct{ name, credential string }{
			{"password", password}, {"jwt-execute", executeJWT}, {"jwt-read", readJWT},
		} {
			t.Run(network+"/"+method.name, func(t *testing.T) {
				c := connect(network, method.credential)
				defer c.nc.Close()
				ownInbox := network + "._INBOX.probe"
				sub, err := c.nc.SubscribeSync(ownInbox)
				require.NoError(t, err)
				require.NoError(t, c.nc.FlushTimeout(time.Second))
				require.NoError(t, controller.Publish(ownInbox, []byte("own reply")))
				msg, err := sub.NextMsg(time.Second)
				require.NoError(t, err)
				require.Equal(t, "own reply", string(msg.Data))
				require.NoError(t, sub.Unsubscribe())
				if method.name != "jwt-read" {
					reply, err := c.nc.Request(network+".player.test.kick", nil, time.Second)
					require.NoError(t, err)
					require.Equal(t, "accepted", string(reply.Data))
				}

				for _, subject := range []string{
					"_INBOX.>", "_INBOX.exact", otherNetwork + "._INBOX.>", otherNetwork + "._INBOX.exact",
				} {
					sub, err := c.nc.SubscribeSync(subject)
					require.NoError(t, err)
					require.NoError(t, c.nc.FlushTimeout(time.Second))
					expectPermissionError(t, c)
					_ = sub.Unsubscribe()
				}
				for _, subject := range []string{"_INBOX.exact", otherNetwork + "._INBOX.exact"} {
					require.NoError(t, c.nc.Publish(subject, []byte("forbidden")))
					require.NoError(t, c.nc.FlushTimeout(time.Second))
					expectPermissionError(t, c)
				}
				for _, subject := range []string{network + ".state.v1.batch", network + ".state.v1.pulse"} {
					require.NoError(t, c.nc.Publish(subject, []byte("forged")))
					require.NoError(t, c.nc.FlushTimeout(time.Second))
					expectPermissionError(t, c)
				}
				// Only controllers announce network state changes to each other.
				require.NoError(t, c.nc.Publish(changeAnnouncementSubject, []byte("forged")))
				require.NoError(t, c.nc.FlushTimeout(time.Second))
				expectPermissionError(t, c)
				announcements, err := c.nc.SubscribeSync(changeAnnouncementSubject)
				require.NoError(t, err)
				require.NoError(t, c.nc.FlushTimeout(time.Second))
				expectPermissionError(t, c)
				_ = announcements.Unsubscribe()
				if method.name == "password" {
					stateSubject := network + ".state.v1.batch"
					sub, err := c.nc.SubscribeSync(stateSubject)
					require.NoError(t, err)
					require.NoError(t, c.nc.FlushTimeout(time.Second))
					require.NoError(t, controller.Publish(stateSubject, []byte("batch")))
					msg, err := sub.NextMsg(time.Second)
					require.NoError(t, err)
					require.Equal(t, "batch", string(msg.Data))
					require.NoError(t, sub.Unsubscribe())
				}
				if method.name == "jwt-read" {
					for _, subject := range []string{network + ".player.test.kick", ownInbox} {
						require.NoError(t, c.nc.Publish(subject, nil))
						require.NoError(t, c.nc.FlushTimeout(time.Second))
						expectPermissionError(t, c)
					}
				}
			})
		}
	}
}
