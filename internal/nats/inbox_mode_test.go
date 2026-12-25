package nats

import (
	"context"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/networkpassword"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nats-io/jwt/v2"
	"github.com/stretchr/testify/require"
)

const (
	inboxNetworkA = "11111111-1111-4111-8111-111111111111"
	inboxNetworkB = "22222222-2222-4222-8222-222222222222"
)

func TestParseInboxModeRequiresExplicitEnforcement(t *testing.T) {
	for value, want := range map[string]InboxMode{
		"":              InboxModeCompatibility,
		"compatibility": InboxModeCompatibility,
		"strict":        InboxModeStrict,
	} {
		mode, err := ParseInboxMode(value)
		require.NoError(t, err)
		require.Equal(t, want, mode)
	}
	for _, value := range []string{"strcit", "STRICT", "true"} {
		_, err := ParseInboxMode(value)
		require.Error(t, err)
	}
}

type inboxPasswordQuerier struct {
	password string
}

func (q inboxPasswordQuerier) GetActiveNetworkPasswords(context.Context, pgtype.UUID) ([]db.McNetworkPassword, error) {
	return []db.McNetworkPassword{{PasswordSha256: networkpassword.Hash(q.password)}}, nil
}

func TestAuthServiceInboxModePreservesCompatibilityAndScopesStrictClaims(t *testing.T) {
	password := "inbox-test-password"
	appJWT := signedAppJWT(t)
	verifier := &fakeNATSJWTVerifier{claims: &auth.Claims{
		ID: "read-only-user", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Organizations: []auth.Organization{
			{NetworkID: inboxNetworkA, Permissions: []auth.Permission{{Resource: "players", Action: "read"}}},
			{NetworkID: inboxNetworkB, Permissions: []auth.Permission{{Resource: "players", Action: "read"}}},
		},
	}}
	authenticator := auth.NewNetworkCredentialAuthenticator(inboxPasswordQuerier{password}, nil, verifier)
	service := newTestAuthService(t, authenticator)

	// The zero value must behave as compatibility for services built without a mode.
	for _, mode := range []InboxMode{"", InboxModeCompatibility, InboxModeStrict} {
		for _, method := range []string{"password", "jwt"} {
			t.Run(string(mode)+"/"+method, func(t *testing.T) {
				service.inboxMode = mode
				networkID := inboxNetworkA
				legacy := mode != InboxModeStrict
				credential := password
				if method == "jwt" {
					credential = appJWT
				}
				claims, err := service.authenticate(context.Background(), newTestAuthRequest(t, networkID, credential))
				require.NoError(t, err)
				require.Equal(t, "CLOUD", claims.Audience)
				require.Nil(t, claims.Resp, "dynamic response grants can bypass network publish isolation")
				if method == "password" {
					require.Contains(t, claims.Sub.Allow, networkID+".>")
					require.Contains(t, claims.Pub.Allow, networkID+".>")
					require.Equal(t, legacy, stringListContains(claims.Sub.Allow, inboxSubject))
					require.Equal(t, legacy, stringListContains(claims.Pub.Allow, inboxSubject))
				} else {
					require.NotContains(t, claims.Sub.Allow, inboxSubject, "JWT clients never get the global inbox")
					require.Contains(t, claims.Sub.Allow, networkID+"._INBOX.>")
					require.Contains(t, claims.Sub.Allow, networkID+".event.player.>")
					require.NotContains(t, claims.Sub.Allow, networkID+".>")
					require.Empty(t, claims.Pub.Allow)
					require.Equal(t, jwt.StringList{">"}, claims.Pub.Deny)
				}
			})
		}
	}
}

// A JWT holder of one network must not read or forge another network's replies,
// even with every permission and in compatibility mode.
func TestJWTGrantsStayInsideTheirNetworkInCompatibilityMode(t *testing.T) {
	verifier := &fakeNATSJWTVerifier{claims: &auth.Claims{
		ID: "owner", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Organizations: []auth.Organization{{
			NetworkID:   inboxNetworkA,
			Permissions: []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}},
		}},
	}}
	service := newTestAuthService(t, auth.NewNetworkCredentialAuthenticator(nil, nil, verifier))
	service.inboxMode = InboxModeCompatibility

	claims, err := service.authenticate(context.Background(), newTestAuthRequest(t, inboxNetworkA, signedAppJWT(t)))
	require.NoError(t, err)
	require.Contains(t, claims.Sub.Allow, inboxNetworkA+"._INBOX.>")
	for _, subjects := range []jwt.StringList{claims.Sub.Allow, claims.Pub.Allow} {
		for _, subject := range subjects {
			require.Truef(t, strings.HasPrefix(subject, inboxNetworkA+"."),
				"JWT grant %q reaches outside network %s", subject, inboxNetworkA)
		}
	}
}

func TestInboxModeDoesNotMutateCompatibilityPermissions(t *testing.T) {
	claims := jwt.NewUserClaims("test-user")
	configureFullAccessClaims(claims, inboxNetworkA)
	strictPermissions := InboxModeStrict.apply(claims.Permissions)
	require.Equal(t, jwt.StringList{inboxNetworkA + ".>"}, strictPermissions.Sub.Allow)
	require.Equal(t, jwt.StringList{inboxNetworkA + ".>"}, strictPermissions.Pub.Allow)
	require.Contains(t, claims.Sub.Allow, inboxSubject)
	require.Contains(t, claims.Pub.Allow, inboxSubject)
}
