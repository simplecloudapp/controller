package nats

import (
	"testing"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoginSavesTheCloudAPIVersion(t *testing.T) {
	const networkID = "123e4567-e89b-12d3-a456-426614174000"
	type client struct{ networkID, name string }
	savedClients := make(chan client, 1)
	saveCloudAPIVersion := func(networkID, clientName string) {
		savedClients <- client{networkID, clientName}
	}
	authenticate := func(req *jwt.AuthorizationRequestClaims) (*jwt.UserClaims, error) {
		claims := jwt.NewUserClaims(req.UserNkey)
		claims.Name = networkID
		return claims, nil
	}
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	login := newTestAuthRequest(t, networkID, "network-password")
	login.ConnectOptions.Name = "cloud-api/0.1.0-platform.67/lobby"

	NewAuthorizationHandler(issuer, authenticate, saveCloudAPIVersion).Handle(encodeLogin(t, login))

	assert.Equal(t, client{networkID, "cloud-api/0.1.0-platform.67/lobby"}, <-savedClients)
}

type loginRequest struct {
	micro.Request
	data []byte
}

func (r loginRequest) Data() []byte                              { return r.data }
func (r loginRequest) Subject() string                           { return "$SYS.REQ.USER.AUTH" }
func (r loginRequest) Respond([]byte, ...micro.RespondOpt) error { return nil }

func encodeLogin(t *testing.T, login *jwt.AuthorizationRequestClaims) loginRequest {
	t.Helper()
	broker, err := nkeys.CreateServer()
	require.NoError(t, err)
	data, err := login.Encode(broker)
	require.NoError(t, err)
	return loginRequest{data: []byte(data)}
}

func TestParseCloudAPIClientName(t *testing.T) {
	const serverID = "123e4567-e89b-12d3-a456-426614174000"

	client, isServer := parseCloudAPIClientName("cloud-api/0.1.0-platform.67-dev.17.1-37ddacd/" + serverID)

	assert.True(t, isServer)
	assert.Equal(t, "0.1.0-platform.67-dev.17.1-37ddacd", client.version)
	assert.Equal(t, serverID, client.serverID.String())
}

func TestParseCloudAPIClientNameIgnoresOtherClients(t *testing.T) {
	names := map[string]string{
		"no name":                 "",
		"another client":          "serverhost/1.0/123e4567-e89b-12d3-a456-426614174000",
		"cloud-api off a server":  "cloud-api/0.1.0-platform.67/",
		"no server ID part":       "cloud-api/0.1.0-platform.67",
		"server ID is not a UUID": "cloud-api/0.1.0-platform.67/lobby-1",
	}
	for description, name := range names {
		t.Run(description, func(t *testing.T) {
			_, isServer := parseCloudAPIClientName(name)

			assert.False(t, isServer)
		})
	}
}
