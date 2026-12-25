//go:build integration

package nats

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	natscontainer "github.com/testcontainers/testcontainers-go/modules/nats"
)

func TestNetworkScopedRequests(t *testing.T) {
	const (
		networkA = "d5e22b43-d695-4e21-9f0b-9bdb84b3ca69"
		networkB = "42ff61c8-c384-4be8-a256-091af5d8b135"
		// Pin NATS 2.11.8 so the permission regression is reproducible.
		image = "nats@sha256:71092f77d707a4a81b12aca5096d6b2d2e07ad16aa57c84066940a17af74f61a"
	)
	config := fmt.Sprintf(`
listen: 0.0.0.0:4222
http: 8222
authorization {
  users: [
    { user: "controller", password: "test" }
    { user: "network-a", password: "test", permissions: {
      publish: [%q, "_INBOX.>"]
      subscribe: [%q, "_INBOX.>"]
    } }
    { user: "network-b", password: "test", permissions: {
      publish: [%q, "_INBOX.>"]
      subscribe: [%q, "_INBOX.>"]
    } }
  ]
}
`, networkA+".>", networkA+".>", networkB+".>", networkB+".>")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	container, err := natscontainer.Run(ctx, image, natscontainer.WithConfigFile(strings.NewReader(config)))
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, container.Terminate(ctx))
	})
	url, err := container.ConnectionString(ctx)
	require.NoError(t, err)
	monitorURL, err := container.PortEndpoint(ctx, "8222/tcp", "http")
	require.NoError(t, err)
	connect := func(user string) *natsgo.Conn {
		connection, err := natsgo.Connect(url, natsgo.UserInfo(user, "test"), natsgo.Timeout(time.Second), natsgo.SyncQueueLen(1))
		require.NoError(t, err)
		t.Cleanup(connection.Close)
		return connection
	}
	controller := connect("controller")
	manager := NewConnectionManager(controller)
	t.Cleanup(manager.Close)
	// The client can forget a subscription that the broker still holds, so also
	// ask the broker how many subscriptions the controller connection has, once
	// it has processed the controller's pending UNSUBs.
	controllerID, err := controller.GetClientID()
	require.NoError(t, err)
	controllerConnzURL := fmt.Sprintf("%s/connz?cid=%d", monitorURL, controllerID)
	countControllerSubscriptionsOnBroker := func(t *testing.T) uint32 {
		t.Helper()
		require.NoError(t, controller.FlushTimeout(time.Second))
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, controllerConnzURL, nil)
		require.NoError(t, err)
		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		defer func() { _ = response.Body.Close() }()
		var connz struct {
			Connections []struct {
				Subscriptions uint32 `json:"subscriptions"`
			} `json:"connections"`
		}
		require.NoError(t, json.NewDecoder(response.Body).Decode(&connz))
		require.Len(t, connz.Connections, 1)
		return connz.Connections[0].Subscriptions
	}
	clientA, clientB := connect("network-a"), connect("network-b")
	for _, pair := range []struct {
		network string
		client  *natsgo.Conn
	}{{networkA, clientA}, {networkB, clientB}} {
		_, err := pair.client.Subscribe(pair.network+".echo", func(msg *natsgo.Msg) {
			// An unchanged responder simply publishes to the supplied reply subject.
			_ = msg.Respond(append([]byte(msg.Reply+"|"), msg.Data...))
		})
		require.NoError(t, err)
		require.NoError(t, pair.client.FlushTimeout(time.Second))
	}

	t.Run("old broad subscriber cannot intercept scoped replies", func(t *testing.T) {
		observer, err := clientA.SubscribeSync("_INBOX.>")
		require.NoError(t, err)
		defer observer.Unsubscribe()
		require.NoError(t, clientA.FlushTimeout(time.Second))

		// First prove the actual legacy permission allows interception without
		// knowing the random ID. The same observer remains active for the fix.
		legacy, err := controller.Request(networkB+".echo", []byte("legacy"), time.Second)
		require.NoError(t, err)
		intercepted, err := observer.NextMsg(time.Second)
		require.NoError(t, err)
		require.Equal(t, legacy.Data, intercepted.Data)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		reply, err := manager.RequestWithContext(ctx, networkB+".echo", []byte("scoped"))
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(string(reply.Data), networkB+"._INBOX."))
		require.True(t, strings.HasSuffix(string(reply.Data), "|scoped"))
		_, err = observer.NextMsg(100 * time.Millisecond)
		require.ErrorIs(t, err, natsgo.ErrTimeout)
	})

	t.Run("controller replies only inside the sender's network", func(t *testing.T) {
		responder := connect("controller")
		responderManager := NewConnectionManager(responder)
		t.Cleanup(responderManager.Close)
		_, err := responderManager.QueueSubscribe("*.ask", "reply-guard", func(msg *natsgo.Msg) {
			_ = msg.Respond([]byte("answer"))
		})
		require.NoError(t, err)
		require.NoError(t, responder.FlushTimeout(time.Second))

		victimSubject := networkB + ".server.victim.stopped"
		victim, err := clientB.SubscribeSync(victimSubject)
		require.NoError(t, err)
		defer victim.Unsubscribe()
		require.NoError(t, clientB.FlushTimeout(time.Second))

		requireForgedReplyDropped := func(t *testing.T) {
			t.Helper()
			// The broker checks the subject network A publishes to, not the reply
			// subject it attaches, so only the controller can refuse this reply.
			require.NoError(t, clientA.PublishRequest(networkA+".ask", victimSubject, nil))

			// The subscription handles messages in order, so these answered requests
			// also prove the forged message was processed before checking the victim.
			legacyReply, err := clientA.Request(networkA+".ask", nil, time.Second)
			require.NoError(t, err)
			require.Equal(t, "answer", string(legacyReply.Data))

			scopedInbox := networkA + "." + natsgo.NewInbox()
			scopedReplies, err := clientA.SubscribeSync(scopedInbox)
			require.NoError(t, err)
			defer scopedReplies.Unsubscribe()
			require.NoError(t, clientA.PublishRequest(networkA+".ask", scopedInbox, nil))
			scopedReply, err := scopedReplies.NextMsg(time.Second)
			require.NoError(t, err)
			require.Equal(t, "answer", string(scopedReply.Data))

			_, err = victim.NextMsg(100 * time.Millisecond)
			require.ErrorIs(t, err, natsgo.ErrTimeout, "the controller published into network B for network A")
		}

		requireForgedReplyDropped(t)

		// A reconnect resubscribes every stored handler, and the guard must survive it.
		responderManager.resubscribeAll()
		require.NoError(t, responder.FlushTimeout(time.Second))
		requireForgedReplyDropped(t)
	})

	t.Run("concurrent networks and requests use distinct replies", func(t *testing.T) {
		baseline := controller.NumSubscriptions()
		brokerBaseline := countControllerSubscriptionsOnBroker(t)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var wg sync.WaitGroup
		results := make(chan string, 40)
		errors := make(chan error, 40)
		for index := range 40 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				network := []string{networkA, networkB}[index%2]
				payload := fmt.Sprint(index)
				reply, err := manager.RequestWithContext(ctx, network+".echo", []byte(payload))
				if err != nil {
					errors <- err
					return
				}
				inbox, got, ok := strings.Cut(string(reply.Data), "|")
				if !ok || got != payload || !strings.HasPrefix(inbox, network+"._INBOX.") {
					errors <- fmt.Errorf("request %d received incorrect reply %q", index, reply.Data)
					return
				}
				results <- inbox
			}()
		}
		wg.Wait()
		close(errors)
		close(results)
		for err := range errors {
			require.NoError(t, err)
		}
		unique := make(map[string]bool)
		for inbox := range results {
			require.False(t, unique[inbox], "reused inbox %s", inbox)
			unique[inbox] = true
		}
		require.Len(t, unique, 40)
		require.Equal(t, baseline, controller.NumSubscriptions())
		require.Equal(t, brokerBaseline, countControllerSubscriptionsOnBroker(t))
		require.Empty(t, manager.subscriptions, "temporary reply subscriptions must not be tracked for reconnect")
	})

	t.Run("failures release subscriptions and preserve errors", func(t *testing.T) {
		silent, err := clientB.SubscribeSync(networkB + ".silent")
		require.NoError(t, err)
		defer silent.Unsubscribe()
		require.NoError(t, clientB.FlushTimeout(time.Second))
		baseline := controller.NumSubscriptions()
		brokerBaseline := countControllerSubscriptionsOnBroker(t)
		assertFailure := func(err, want error) {
			t.Helper()
			require.ErrorIs(t, err, want)
			require.Equal(t, baseline, controller.NumSubscriptions())
			require.Equal(t, brokerBaseline, countControllerSubscriptionsOnBroker(t), "the broker still holds the reply subscription")
		}
		_, err = manager.RequestWithContext(t.Context(), networkB+".absent", nil)
		assertFailure(err, natsgo.ErrNoResponders)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		defer cancel()
		_, err = manager.RequestWithContext(ctx, networkB+".silent", nil)
		assertFailure(err, context.DeadlineExceeded)
		_, err = silent.NextMsg(time.Second)
		require.NoError(t, err)

		ctx, cancelRequest := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := manager.RequestWithContext(ctx, networkB+".silent", nil)
			done <- err
		}()
		_, err = silent.NextMsg(time.Second)
		require.NoError(t, err)
		cancelRequest()
		assertFailure(<-done, context.Canceled)

		// Failed local publication must also clean up the already created inbox.
		_, err = manager.RequestWithContext(t.Context(), networkB+".echo", make([]byte, controller.MaxPayload()+1))
		assertFailure(err, natsgo.ErrMaxPayload)

		before := controller.Stats().OutMsgs
		_, err = manager.RequestWithContext(ctx, networkB+".silent", nil)
		assertFailure(err, context.Canceled)
		_, err = manager.RequestWithContext(t.Context(), "_INBOX.invalid", nil)
		assertFailure(err, natsgo.ErrBadSubject)
		require.Equal(t, before, controller.Stats().OutMsgs, "invalid requests must not publish")
	})

	for _, shutdown := range []string{"close", "drain"} {
		t.Run("pending request ends on "+shutdown, func(t *testing.T) {
			connection := connect("controller")
			manager := NewConnectionManager(connection)
			t.Cleanup(manager.Close)
			silent, err := clientB.SubscribeSync(networkB + ".shutdown." + shutdown)
			require.NoError(t, err)
			defer silent.Unsubscribe()
			require.NoError(t, clientB.FlushTimeout(time.Second))
			done := make(chan error, 1)
			go func() {
				_, err := manager.RequestWithContext(t.Context(), silent.Subject, nil)
				done <- err
			}()
			_, err = silent.NextMsg(time.Second)
			require.NoError(t, err)
			if shutdown == "close" {
				manager.Close()
			} else {
				require.NoError(t, manager.Drain())
			}
			select {
			case err := <-done:
				require.ErrorIs(t, err, natsgo.ErrConnectionClosed)
			case <-time.After(time.Second):
				t.Fatal("request remained blocked after shutdown")
			}
			require.Zero(t, connection.NumSubscriptions())
		})
	}
}
