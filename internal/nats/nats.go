package nats

import (
	"context"
	"controller-v2/internal/auth"
	"controller-v2/internal/logger"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
	"go.uber.org/zap"
)

// AuthService authenticates network clients through the NATS auth callout service.
type AuthService struct {
	natsManager          *ConnectionManager
	issuerPKey           string
	networkAuthenticator *auth.NetworkCredentialAuthenticator
	serverQuerier        runtimeServerQuerier
	networkScopeFactory  networkscope.Factory
	inboxMode            InboxMode
	service              micro.Service
	addService           func(micro.Config) (micro.Service, error)
	mu                   sync.Mutex
	authorizationHandler *AuthorizationHandler
	kp                   nkeys.KeyPair
}

// NewAuthService creates a NATS auth callout service.
func NewAuthService(
	natsManager *ConnectionManager,
	issuerPKey string,
	networkAuthenticator *auth.NetworkCredentialAuthenticator,
	serverQuerier runtimeServerQuerier,
	networkScopeFactory networkscope.Factory,
	inboxMode InboxMode,
) *AuthService {
	return &AuthService{
		natsManager:          natsManager,
		issuerPKey:           issuerPKey,
		networkAuthenticator: networkAuthenticator,
		serverQuerier:        serverQuerier,
		networkScopeFactory:  networkScopeFactory,
		inboxMode:            inboxMode,
	}
}

func (s *AuthService) setupAuthHandler(ctx context.Context) error {
	ctx = normalizeContext(ctx)

	if err := s.setupIssuerKeyPair(); err != nil {
		return err
	}

	if s.authorizationHandler != nil {
		return nil
	}
	if s.networkAuthenticator == nil {
		return errors.New("network credential authenticator is required")
	}

	authenticate := func(req *jwt.AuthorizationRequestClaims) (*jwt.UserClaims, error) {
		return s.authenticate(ctx, req)
	}
	saveCloudAPIVersion := func(networkID, clientName string) {
		s.saveCloudAPIVersion(ctx, networkID, clientName)
	}
	s.authorizationHandler = NewAuthorizationHandler(s.kp, authenticate, saveCloudAPIVersion)
	return nil
}

func (s *AuthService) setupIssuerKeyPair() error {
	if s.kp != nil {
		return nil
	}

	kp, err := nkeys.FromSeed([]byte(s.issuerPKey))
	if err != nil {
		return fmt.Errorf("failed to create key pair from seed: %w", err)
	}
	s.kp = kp
	return nil
}

func (s *AuthService) authenticate(
	ctx context.Context,
	req *jwt.AuthorizationRequestClaims,
) (*jwt.UserClaims, error) {
	networkID := strings.TrimSpace(req.ConnectOptions.Username)
	credential := req.ConnectOptions.Password

	event := wideevent.NewNATSEvent("$SYS.REQ.USER.AUTH", "nats-auth-service")
	event.MessageType = "NatsAuthRequest"
	event.Operation = "auth_request"
	event.AuthMethod = "nats"
	event.Add(
		zap.String("network_id", networkID),
	)
	defer wideevent.Emit(event)

	claims := jwt.NewUserClaims(req.UserNkey)
	claims.Audience = "CLOUD"

	// The broker counts limits by this ID, so another spelling of it would get
	// limits of its own.
	parsedID, err := uuid.Parse(networkID)
	if err != nil || parsedID.String() != networkID {
		event.SetClientError("network ID is not a UUID in its normal spelling")
		return nil, errors.New("invalid credentials")
	}

	authCtx := wideevent.WithEvent(ctx, event)
	authResult, err := s.networkAuthenticator.AuthenticateNetworkCredential(authCtx, networkID, credential)
	if err != nil {
		if errors.Is(err, auth.ErrNetworkCredentialValidation) {
			event.SetError("validate_credentials_failed", err.Error())
			return nil, errors.New("internal error")
		}
		event.SetClientError("invalid credentials")
		return nil, errors.New("invalid credentials")
	}

	event.AuthMethod = string(authResult.Method)
	if authResult.UserID != "" {
		event.Add(zap.String("user_id", authResult.UserID))
	}
	if authResult.Method == auth.NetworkCredentialMethodJWT && authResult.JWTExpiresAt <= 0 {
		event.SetClientError("invalid credentials")
		return nil, errors.New("invalid credentials")
	}

	claims.Name = networkID
	if err := configureClaims(authCtx, claims, networkID, authResult, s.serverQuerier); err != nil {
		event.SetError("configure_permissions_failed", err.Error())
		return nil, errors.New("internal error")
	}
	claims.Permissions = s.inboxMode.apply(claims.Permissions)
	event.Add(zap.String("inbox_mode", string(s.inboxMode)))

	event.SetSuccess()
	return claims, nil
}

func (s *AuthService) stopService() error {
	if s.service == nil {
		return nil
	}

	if err := s.service.Stop(); err != nil {
		return fmt.Errorf("stop NATS auth service: %w", err)
	}
	s.service = nil
	return nil
}

func (s *AuthService) replaceService(ctx context.Context) error {
	if err := s.stopService(); err != nil {
		logger.ErrorWithError("Failed to stop previous NATS auth service", err)
		return err
	}
	if err := s.setupAuthHandler(ctx); err != nil {
		logger.ErrorWithError("Failed to setup auth handler", err)
		return err
	}

	config := micro.Config{
		Name:        "auth",
		Version:     "0.0.1",
		Description: "Authentication Service",
		Endpoint: &micro.EndpointConfig{
			Subject: "$SYS.REQ.USER.AUTH",
			Handler: s.authorizationHandler,
		},
	}
	var (
		svc micro.Service
		err error
	)
	if s.addService != nil {
		svc, err = s.addService(config)
	} else {
		// micro.AddService subscribes on the raw connection, so the reply guard does
		// not cover this service. Client permissions do not allow publishing to its
		// $SYS.REQ.USER.AUTH and $SRV subjects, so no client can choose its replies.
		svc, err = micro.AddService(s.natsManager.nc, config)
	}
	if err != nil {
		err = fmt.Errorf("register NATS auth service: %w", err)
		logger.ErrorWithError("Failed to register auth service", err)
		return err
	}

	s.service = svc
	logger.Info("NATS auth service registered")
	return nil
}

func (s *AuthService) registerService(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.natsManager.IsConnected() {
		logger.Warn("Cannot register auth service: NATS connection not connected")
		return
	}

	_ = s.replaceService(ctx)
}

// Start runs the auth callout service until the context is canceled.
func (s *AuthService) Start(ctx context.Context) {
	ctx = normalizeContext(ctx)

	if err := s.setupAuthHandler(ctx); err != nil {
		logger.FatalWithError("Failed to setup auth handler", err)
		return
	}

	s.registerService(ctx)

	s.natsManager.RegisterReconnectCallback(func() {
		select {
		case <-ctx.Done():
			return
		default:
		}
		logger.Info("NATS reconnected, re-registering auth service")
		s.registerService(ctx)
	})

	logger.Info("NATS auth service started")

	<-ctx.Done()
	s.mu.Lock()
	if err := s.stopService(); err != nil {
		logger.ErrorWithError("Failed to stop NATS auth service", err)
	}
	s.mu.Unlock()
	logger.Info("NATS auth service stopped")
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		panic("nil context")
	}
	return ctx
}
