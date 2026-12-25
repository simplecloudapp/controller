package nats

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/networkscope"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"
)

type fakeNATSJWTVerifier struct {
	claims *auth.Claims
	err    error
}

type fakeRuntimeServerQuerier struct {
	servers []db.Server
	calls   int
}

func (f *fakeRuntimeServerQuerier) GetServersForNetwork(context.Context, pgtype.UUID) ([]db.Server, error) {
	f.calls++
	return f.servers, nil
}

func (f *fakeNATSJWTVerifier) VerifyToken(_ context.Context, _ string) (*auth.Claims, error) {
	return f.claims, f.err
}

func TestAuthServiceAuthenticatesNetworkJWT(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	expiresAt := time.Now().Add(time.Hour).Unix()
	appJWT := signedAppJWT(t)
	authenticator := auth.NewNetworkCredentialAuthenticator(nil, nil, &fakeNATSJWTVerifier{
		claims: &auth.Claims{
			ID:        "user-1",
			ExpiresAt: expiresAt,
			Organizations: []auth.Organization{
				{
					NetworkID: networkID,
					Permissions: []auth.Permission{
						{Resource: string(auth.ResourcePlayers), Action: string(auth.ActionExecute)},
					},
				},
			},
		},
	})

	issuer, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatalf("create issuer: %v", err)
	}
	seed, err := issuer.Seed()
	if err != nil {
		t.Fatalf("issuer seed: %v", err)
	}

	service := NewAuthService(nil, string(seed), authenticator, nil, networkscope.Factory{}, InboxModeCompatibility)
	if err := service.setupAuthHandler(context.Background()); err != nil {
		t.Fatalf("setupAuthHandler() error = %v", err)
	}

	user, err := nkeys.CreateUser()
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	userPublicKey, err := user.PublicKey()
	if err != nil {
		t.Fatalf("user public key: %v", err)
	}

	req := jwt.NewAuthorizationRequestClaims(userPublicKey)
	req.UserNkey = userPublicKey
	req.ConnectOptions.Username = networkID
	req.ConnectOptions.Password = appJWT

	claims, err := service.authorizationHandler.handler(req)
	if err != nil {
		t.Fatalf("handler() error = %v", err)
	}
	if claims.Expires != expiresAt {
		t.Fatalf("claims.Expires = %d, want %d", claims.Expires, expiresAt)
	}
	wantPubAllow := jwt.StringList{
		networkID + ".player.*.connect",
		networkID + ".player.*.kick",
	}
	assertStringListEqual(t, claims.Pub.Allow, wantPubAllow)
	assertStringListEqual(t, claims.Sub.Allow, jwt.StringList{networkID + "._INBOX.>"})
}

func TestAuthServiceRejectsJWTWithoutExpiry(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	service := newTestAuthService(t, auth.NewNetworkCredentialAuthenticator(nil, nil, &fakeNATSJWTVerifier{
		claims: &auth.Claims{
			ID: "user-1",
			Organizations: []auth.Organization{
				{NetworkID: networkID},
			},
		},
	}))

	req := newTestAuthRequest(t, networkID, signedAppJWT(t))
	if _, err := service.authorizationHandler.handler(req); err == nil {
		t.Fatal("handler() error = nil, want invalid credentials")
	}
}

func TestAuthServiceCapsFarFutureJWTExpiry(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	farFutureExpiry := time.Now().Add(7 * 24 * time.Hour).Unix()
	service := newTestAuthService(t, auth.NewNetworkCredentialAuthenticator(nil, nil, &fakeNATSJWTVerifier{
		claims: &auth.Claims{
			ID:        "user-1",
			ExpiresAt: farFutureExpiry,
			Organizations: []auth.Organization{
				{NetworkID: networkID},
			},
		},
	}))

	before := time.Now().Add(maxJWTUserTTL).Unix()
	claims, err := service.authorizationHandler.handler(newTestAuthRequest(t, networkID, signedAppJWT(t)))
	after := time.Now().Add(maxJWTUserTTL).Unix()
	if err != nil {
		t.Fatalf("handler() error = %v", err)
	}
	if claims.Expires < before || claims.Expires > after+1 {
		t.Fatalf("claims.Expires = %d, want between %d and %d", claims.Expires, before, after+1)
	}
}

func TestBuildJWTNatsPermissionsDoesNotSnapshotInheritedServerPermissions(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	groupID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{
						Resource:   string(auth.ResourceServerGroups),
						ResourceID: groupID,
						Action:     string(auth.ActionExecute),
					},
				},
			},
		},
	})

	if len(permissions.Pub.Allow) != 0 {
		t.Fatalf("pub allow = %#v, want empty", permissions.Pub.Allow)
	}
	assertStringListEqual(t, permissions.Pub.Deny, jwt.StringList{">"})
	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{networkID + "._INBOX.>"})
}

func TestBuildJWTNatsPermissionsAllowsGloballyReadableEventSubjects(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourceAll), Action: string(auth.ActionRead)},
				},
			},
		},
	})

	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{
		networkID + "._INBOX.>",
		networkID + ".event.blueprint.>",
		networkID + ".event.group.>",
		networkID + ".event.persistent-server.>",
		networkID + ".event.player.>",
		networkID + ".event.server.>",
		networkID + ".server.*.logs",
	})
}

func TestBuildJWTNatsPermissionsDeniesResourceScopedEventSubjects(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	groupID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{
						Resource:   string(auth.ResourceServerGroups),
						ResourceID: groupID,
						Action:     string(auth.ActionRead),
					},
				},
			},
		},
	})

	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{networkID + "._INBOX.>"})
}

func TestBuildJWTNatsPermissionsScopesSetupProgressToWritableUser(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		ID: "user-1",
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourceServerhosts), Action: string(auth.ActionWrite)},
				},
			},
		},
	})

	setupSubject := networkID + ".setup.c6c289e49e9c05b2145860387b73bcb18df43fb09a1e4a4a9713c76c88bb541b.*.progress"
	assertStringListEqual(t, permissions.Pub.Allow, jwt.StringList{setupSubject})
	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{networkID + "._INBOX.>", setupSubject})
}

func TestBuildJWTNatsPermissionsDoesNotGrantSetupProgressForReadOnlyUser(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		ID: "user-1",
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourceServerhosts), Action: string(auth.ActionRead)},
				},
			},
		},
	})

	if len(permissions.Pub.Allow) != 0 {
		t.Fatalf("pub allow = %#v, want empty", permissions.Pub.Allow)
	}
	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{networkID + "._INBOX.>"})
}

func TestBuildJWTNatsPermissionsAllowsOnlyReadableRuntimeServerLogs(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	allowedGroupID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	allowedPersistentServerID := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	allowedGroupServerID := "11111111-1111-1111-1111-111111111111"
	allowedPersistentServerRuntimeID := "22222222-2222-2222-2222-222222222222"
	unauthorizedServerID := "33333333-3333-3333-3333-333333333333"
	claims := &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{
						Resource:   string(auth.ResourceServerGroups),
						ResourceID: allowedGroupID,
						Action:     string(auth.ActionRead),
					},
					{
						Resource:   string(auth.ResourcePersistentServers),
						ResourceID: allowedPersistentServerID,
						Action:     string(auth.ActionRead),
					},
				},
			},
		},
	}
	querier := &fakeRuntimeServerQuerier{servers: []db.Server{
		{ID: testUUID(t, unauthorizedServerID), ServerGroupID: testUUID(t, "cccccccc-cccc-cccc-cccc-cccccccccccc")},
		{ID: testUUID(t, allowedPersistentServerRuntimeID), PersistentServerID: testUUID(t, allowedPersistentServerID)},
		{ID: testUUID(t, allowedGroupServerID), ServerGroupID: testUUID(t, allowedGroupID)},
	}}

	serverIDs, err := resolveReadableRuntimeServerIDs(context.Background(), networkID, claims, querier)
	if err != nil {
		t.Fatalf("resolveReadableRuntimeServerIDs() error = %v", err)
	}
	assertStringListEqual(t, jwt.StringList(serverIDs), jwt.StringList{
		allowedGroupServerID,
		allowedPersistentServerRuntimeID,
	})

	permissions := buildJWTNatsPermissions(networkID, claims, serverIDs...)
	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{
		networkID + "._INBOX.>",
		networkID + ".server." + allowedGroupServerID + ".logs",
		networkID + ".server." + allowedPersistentServerRuntimeID + ".logs",
	})
	if stringListContains(permissions.Sub.Allow, networkID+".server."+unauthorizedServerID+".logs") {
		t.Fatalf("sub allow contains unauthorized server %s", unauthorizedServerID)
	}
}

func TestResolveReadableRuntimeServerIDsSkipsDatabaseForGlobalAccess(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	querier := &fakeRuntimeServerQuerier{}

	serverIDs, err := resolveReadableRuntimeServerIDs(context.Background(), networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourceServers), Action: string(auth.ActionRead)},
				},
			},
		},
	}, querier)
	if err != nil {
		t.Fatalf("resolveReadableRuntimeServerIDs() error = %v", err)
	}
	if len(serverIDs) != 0 {
		t.Fatalf("server IDs = %#v, want empty because wildcard is used", serverIDs)
	}
	if querier.calls != 0 {
		t.Fatalf("database calls = %d, want 0", querier.calls)
	}
}

func TestBuildJWTNatsPermissionsAllowsServerWildcard(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourceServers), Action: string(auth.ActionExecute)},
				},
			},
		},
	})

	assertStringListEqual(t, permissions.Pub.Allow, jwt.StringList{
		networkID + ".server.*.command",
		networkID + ".server.*.stop",
		networkID + ".serverhost.*.workflow.manual",
	})
}

func TestBuildJWTNatsPermissionsDeniesPlayerIngressSubjects(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourcePlayers), Action: string(auth.ActionExecute)},
				},
			},
		},
	})

	if len(permissions.Pub.Allow) == 0 {
		t.Fatal("pub allow is empty; test requires non-empty allow list for implicit NATS deny")
	}
	deniedSubjects := []string{
		networkID + ".player.login",
		networkID + ".player.disconnect",
		networkID + ".player.switch",
		networkID + ".player.settings",
	}
	for _, subject := range deniedSubjects {
		if stringListContains(permissions.Pub.Allow, subject) {
			t.Fatalf("pub allow contains %q, want denied", subject)
		}
	}
}

func TestBuildJWTNatsPermissionsDoesNotGrantPublishForReadOnlyPermission(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"

	permissions := buildJWTNatsPermissions(networkID, &auth.Claims{
		Organizations: []auth.Organization{
			{
				NetworkID: networkID,
				Permissions: []auth.Permission{
					{Resource: string(auth.ResourcePlayers), Action: string(auth.ActionRead)},
				},
			},
		},
	})

	if len(permissions.Pub.Allow) != 0 {
		t.Fatalf("pub allow = %#v, want empty", permissions.Pub.Allow)
	}
	assertStringListEqual(t, permissions.Pub.Deny, jwt.StringList{">"})
	assertStringListEqual(t, permissions.Sub.Allow, jwt.StringList{
		networkID + "._INBOX.>",
		networkID + ".event.player.>",
	})
}

func TestConfigureClaimsKeepsNetworkPasswordFullAccess(t *testing.T) {
	networkID := "123e4567-e89b-12d3-a456-426614174000"
	claims := jwt.NewUserClaims("UDSYUDAGFYRC77JEN4KJY4UQKGX3UXG7RAFXKJ5Z2K5MRBRXJMNATD7W")

	err := configureClaims(context.Background(), claims, networkID, &auth.NetworkCredentialAuthResult{
		Method: auth.NetworkCredentialMethodPassword,
	}, nil)
	if err != nil {
		t.Fatalf("configureClaims() error = %v", err)
	}

	wantAllow := jwt.StringList{networkID + ".>", inboxSubject}
	assertStringListEqual(t, claims.Pub.Allow, wantAllow)
	assertStringListEqual(t, claims.Sub.Allow, wantAllow)
}

func newTestAuthService(t *testing.T, authenticator *auth.NetworkCredentialAuthenticator) *AuthService {
	t.Helper()

	issuer, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatalf("create issuer: %v", err)
	}
	seed, err := issuer.Seed()
	if err != nil {
		t.Fatalf("issuer seed: %v", err)
	}

	service := NewAuthService(nil, string(seed), authenticator, nil, networkscope.Factory{}, InboxModeCompatibility)
	if err := service.setupAuthHandler(context.Background()); err != nil {
		t.Fatalf("setupAuthHandler() error = %v", err)
	}
	return service
}

func newTestAuthRequest(t *testing.T, networkID, appJWT string) *jwt.AuthorizationRequestClaims {
	t.Helper()

	user, err := nkeys.CreateUser()
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	userPublicKey, err := user.PublicKey()
	if err != nil {
		t.Fatalf("user public key: %v", err)
	}

	req := jwt.NewAuthorizationRequestClaims(userPublicKey)
	req.UserNkey = userPublicKey
	req.ConnectOptions.Username = networkID
	req.ConnectOptions.Password = appJWT
	return req
}

func stringListContains(values jwt.StringList, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func assertStringListEqual(t *testing.T, got, want jwt.StringList) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
}

func testUUID(t *testing.T, value string) pgtype.UUID {
	t.Helper()

	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		t.Fatalf("parse UUID %q: %v", value, err)
	}
	return id
}

func signedAppJWT(t *testing.T) string {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: privateKey}, nil)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}

	object, err := signer.Sign([]byte(`{"sub":"user-1"}`))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	token, err := object.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize token: %v", err)
	}
	return token
}
