// Package nats provides connection management and authentication for NATS messaging.
package nats

import (
	"errors"
	"fmt"

	"controller-v2/internal/wideevent"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
	"go.uber.org/zap"
)

// AuthorizationHandler handles NATS authorization callout requests.
type AuthorizationHandler struct {
	issuerKeyPair nkeys.KeyPair

	handler             AuthHandler
	saveCloudAPIVersion CloudAPIVersionSaver
}

// AuthHandler converts an authorization request into signed user claims.
type AuthHandler func(req *jwt.AuthorizationRequestClaims) (*jwt.UserClaims, error)

// CloudAPIVersionSaver saves the cloud-api version that a client's name contains.
type CloudAPIVersionSaver func(networkID, clientName string)

// NewAuthorizationHandler creates an authorization handler using the given issuer and callbacks.
func NewAuthorizationHandler(
	issuer nkeys.KeyPair,
	handler AuthHandler,
	saveCloudAPIVersion CloudAPIVersionSaver,
) *AuthorizationHandler {
	return &AuthorizationHandler{
		issuerKeyPair:       issuer,
		handler:             handler,
		saveCloudAPIVersion: saveCloudAPIVersion,
	}
}

// Handle processes a NATS authorization callout request.
func (a *AuthorizationHandler) Handle(r micro.Request) {
	event := wideevent.NewNATSEvent(r.Subject(), "nats-auth-service")
	event.MessageType = "AuthorizationRequestClaims"
	event.Operation = "nats_auth"
	defer wideevent.Emit(event)

	rc, err := jwt.DecodeAuthorizationRequestClaims(string(r.Data()))
	if err != nil {
		event.SetError("decode_auth_request", err.Error())
		_ = r.Error("500", err.Error(), nil)
		return
	}

	userNkey := rc.UserNkey
	serverID := rc.Server.ID
	event.ServerID = serverID
	if userNkey != "" {
		event.Add(zap.String("user_nkey", userNkey))
	}
	claims := jwt.NewUserClaims(rc.UserNkey)
	claims.Audience = "CLOUD"

	claims, err = a.handler(rc)
	if err != nil {
		respErr := a.Respond(r, userNkey, serverID, "", err)
		if respErr != nil {
			event.SetError("respond_error", respErr.Error())
			return
		}
		event.SetError("handler_error", err.Error())
		return
	}

	token, err := ValidateAndSign(claims, a.issuerKeyPair)
	if err != nil {
		respErr := a.Respond(r, userNkey, serverID, "", err)
		event.SetError("sign_claims", err.Error())
		if respErr != nil {
			event.Add(zap.String("respond_error", respErr.Error()))
		}
		return
	}

	if err := a.Respond(r, userNkey, serverID, token, nil); err != nil {
		event.SetError("respond_error", err.Error())
		return
	}

	event.SetSuccess()

	networkID := claims.Name
	// In the background, because logins are answered one after another and must
	// not wait for a slow database.
	go a.saveCloudAPIVersion(networkID, rc.ConnectOptions.Name)
}

// Respond sends an encoded authorization response to the requesting NATS server.
func (a *AuthorizationHandler) Respond(req micro.Request, userNKey, serverID, userJWT string, err error) error {
	rc := jwt.NewAuthorizationResponseClaims(userNKey)
	rc.Audience = serverID
	rc.Jwt = userJWT
	if err != nil {
		rc.Error = err.Error()
	}

	token, err := rc.Encode(a.issuerKeyPair)
	if err != nil {
		return fmt.Errorf("encode response jwt: %w", err)
	}

	if err := req.Respond([]byte(token)); err != nil {
		return fmt.Errorf("respond with token: %w", err)
	}

	return nil
}

// ValidateAndSign validates user claims and encodes them with the provided key pair.
func ValidateAndSign(claims *jwt.UserClaims, kp nkeys.KeyPair) (string, error) {
	vr := jwt.CreateValidationResults()
	claims.Validate(vr)
	if len(vr.Errors()) > 0 {
		return "", errors.Join(vr.Errors()...)
	}

	return claims.Encode(kp)
}
