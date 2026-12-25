# Roll out network-scoped NATS replies

Deploy the compatible controller first, update the serverhost **and Cloud API**,
restart old wrappers/plugins on the users' maintenance schedules, then enforce
network isolation. There are no database migrations or protobuf changes.

Application requesters use `<network-id>._INBOX.<random>`. Putting the network
first keeps these replies outside the legacy `_INBOX.>` wildcard. The controller
selects the network per request on its shared connection; existing serverhosts,
wrappers and plugins already publish responses to the supplied reply subject.
Their existing `<network-id>.>` password permissions cover the new destination.

## 1. Compatible controller release

The default preserves old clients:

```dotenv
NATS_INBOX_MODE=compatibility
```

All controller-originated application requests now use scoped inboxes. JWT
connections get their own network's `_INBOX.>` branch and never the global
`_INBOX.>`, in every mode; their event, log and action permissions are
unchanged. No first-party JWT client (dashboard, CLI) makes NATS requests, so
none needs the global wildcard. A custom JWT requester must set the network
inbox prefix. JWT connections authenticated by an older controller keep the
global grant until they reconnect, at most 24 hours later, when their NATS
grants expire. Only network-password connections retain legacy inbox access
during compatibility. Do not grant JWT users the full network wildcard to make
replies work.

Canary the controller release, verify requests to deployed client binaries, then
roll it out to every instance. All auth-serving instances must support the new
JWT inbox subscription before releasing JWT requesters that depend on it.
Keep the auth service available during Kubernetes rollout and preserve existing
queue groups and graceful shutdown. In-flight requests can be interrupted;
check operation state before retrying a timed-out mutation.

Protected replies at this point: controller-requested starts, stops, manual
workflows, player kick/transfer actions and presence comparisons. Old-client
keepalive, status, login/lifecycle, direct player actions and peer-key requests
still use global inboxes. The migration is not complete while those replies
remain on legacy subjects.

## 2. Client releases and process migration

Publish a new version of the serverhost containing the updated wrapper, and the
updated Cloud API Java platform artifacts and Go SDK. The connection options
select the network prefix; request subjects and payloads are unchanged.

Use the existing targeted host update mechanism in small cohorts. The usual
`sc restart --update --no-stop-servers` command preserves Minecraft processes.
That also preserves their old running wrappers and loaded Cloud API plugins.
Updating the host alone is not proof that its network is ready for enforcement.

The wrapper is cached by serverhost runtime version. Publish a new version;
overwriting an existing artifact/version can reuse an old cached wrapper even
on the next server launch. Docker and screen/tmux paths both need verification.

Update actual plugin artifacts, templates, pinned/custom integrations and launch
images. Arrange rolling restarts or maintenance windows for existing game and
proxy processes so they load the new wrappers and plugins. Do not assume plugin
hot reload is safe. Existing controller rolling-restart support requires `SLOTS`
scaling; use supported maintenance procedures for other groups, persistent
servers and single-proxy networks.

Inventory all live NATS connections for each authenticated network, including
detached wrappers, plugins, browsers and custom integrations. Verify the scoped
reply prefixes using broker subscription metadata and controlled test requests,
without collecting production reply payloads. Host version reports alone miss
independently running clients. Record an upgrade requirement for offline hosts
or dormant integrations that might return after enforcement.

No dashboard or CLI release is needed for the reviewed event/progress-only NATS
paths. Any custom client making NATS requests must select the network inbox
prefix. Core NATS log/event subscriptions and HTTP requests do not use these
reply inboxes.

## 3. Fleet-wide enforcement and rollback

After every network and supported integration is migrated, set:

```dotenv
NATS_INBOX_MODE=strict
```

This startup configuration is authoritative; clients cannot select compatibility
by reporting a version or connection name. A malformed mode fails startup. The
auth wide event includes `inbox_mode`. Strict mode applies to every network,
including new ones, so rehearse the cutover in staging first.

1. Verify every auth-serving controller replica has the new configuration and
   image. A Kubernetes ConfigMap update alone does not reload this startup state.
   Do not let an older replica keep issuing global grants during reconnect.
2. Refresh existing connections across every broker, in small batches, using a
   tested authenticated broker administration procedure. Identify them by
   server/connection ID and authenticated network, not an untrusted client name.
   Keep controller/auth connections available.
3. Confirm every pre-cutover connection has ended. Auth-callout grants remain on
   established connections; deploying controllers does not replace them.
   Password claims have no expiration, so waiting for JWT expiry is not a
   substitute for this step. Reconnecting the host misses detached peer clients.
4. Exercise real operations and use both JWT and password credentials to verify
   global/foreign inbox subscriptions and foreign reply publication fail.
   Confirm readonly JWTs still cannot publish and legitimate scoped replies work.
5. Watch keepalive/status, login/actions, workflows, logs/events and reconnect
   recovery. Roll back on increased timeouts, permission violations, missing
   status or player disconnects.

Strict mode removes `_INBOX.>` from password publish and subscribe grants (JWT
grants never contain it). It adds no `allow_responses` grants: a client could
publish a message with any reply subject to a peer it controls, and the peer's
response grant would then reach that subject in another network. JWT users remain
restricted to their existing permitted operations. Users within the same network
are not isolated from each other's network-scoped replies by this change.

Clients that return with an old binary after enforcement do not regain global
permissions; they must upgrade. Keep regression tests for both authentication
methods, old/new peers and reconnect behavior.

To recover, return to compatibility across all auth replicas, then reconnect
the affected clients to obtain the restored grants. This restores global
inbox access for network-password clients and reopens exposure for legacy
traffic. JWT clients do not get it back in any mode; a custom JWT requester
that still uses the global inbox works again only on a controller release from
before JWT grants lost it. Check state before retries; never blindly repeat a
mutating request after a timeout.

Keep the compatible controller release as the rollback baseline once scoped
clients are deployed. The pre-migration controller cannot grant JWT subscriptions
to scoped inboxes and resumes generating global controller reply subjects.

Before production execution, verify the actual broker version/topology,
system-account administrative access, deployed image digests and Kubernetes
availability/drain settings. The repository's broker example is not evidence of
the live configuration. A full broker restart is not the default cutover method.

## Release verification

Run `make test-fast` and the real NATS request/auth-policy integration tests with
the race detector. Also test against the exact production NATS version and old
deployed JVM/Go artifacts, including TCP/WebSocket reconnect and broker failover
where applicable. Validate host updates with running old processes and then their
individual restarts. Include two networks, both authentication methods, concurrent
requests, cancellation/timeouts, no responders, delayed workflow replies, drain,
policy changes on established connections and the rollback procedure.
