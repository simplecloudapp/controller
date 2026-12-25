package nats

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"controller-v2/internal/auth"
	"controller-v2/internal/logger"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
)

type synchronizedTestBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedTestBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedTestBuffer) Reset() {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.buffer.Reset()
}

func (b *synchronizedTestBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

var natsTestLogs synchronizedTestBuffer

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("debug", &natsTestLogs)
	os.Exit(m.Run())
}

type failingMicroService struct {
	micro.Service
	stopErr   error
	stopCalls int
}

func (s *failingMicroService) Stop() error {
	s.stopCalls++
	return s.stopErr
}

func TestAuthServiceStartLogsShutdownFailure(t *testing.T) {
	stopErr := errors.New("drain failed")
	service := newLifecycleTestAuthService(t)
	fakeService := &failingMicroService{stopErr: stopErr}
	service.service = fakeService
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	natsTestLogs.Reset()

	service.Start(ctx)

	if fakeService.stopCalls != 1 {
		t.Fatalf("Stop() calls = %d, want 1", fakeService.stopCalls)
	}
	logs := natsTestLogs.String()
	if !strings.Contains(logs, stopErr.Error()) {
		t.Fatalf("logs do not include Stop() error: %s", logs)
	}
}

func TestReplaceServiceAbortsUntilPreviousServiceStops(t *testing.T) {
	stopErr := errors.New("drain failed")
	previousService := &failingMicroService{stopErr: stopErr}
	replacementService := &failingMicroService{}
	service := newLifecycleTestAuthService(t)
	service.service = previousService
	addCalls := 0
	service.addService = func(config micro.Config) (micro.Service, error) {
		addCalls++
		if config.Endpoint.Handler != service.authorizationHandler {
			t.Fatal("replacement registered with an unexpected auth handler")
		}
		return replacementService, nil
	}

	for attempt := 1; attempt <= 2; attempt++ {
		err := service.replaceService(context.Background())

		if !errors.Is(err, stopErr) {
			t.Fatalf("replaceService() attempt %d error = %v, want Stop() error", attempt, err)
		}
		if service.service != previousService {
			t.Fatalf("replaceService() attempt %d discarded the previous service", attempt)
		}
		if addCalls != 0 {
			t.Fatalf("AddService calls after attempt %d = %d, want 0", attempt, addCalls)
		}
	}

	previousService.stopErr = nil
	if err := service.replaceService(context.Background()); err != nil {
		t.Fatalf("replaceService() after recovery error = %v", err)
	}
	if previousService.stopCalls != 3 {
		t.Fatalf("previous service Stop() calls = %d, want 3", previousService.stopCalls)
	}
	if addCalls != 1 {
		t.Fatalf("AddService calls = %d, want 1", addCalls)
	}
	if service.service != replacementService {
		t.Fatal("replaceService() did not retain the replacement service")
	}
}

func TestReplaceServiceCanRetryAfterAddServiceFailure(t *testing.T) {
	addErr := errors.New("registration failed")
	previousService := &failingMicroService{}
	replacementService := &failingMicroService{}
	service := newLifecycleTestAuthService(t)
	service.service = previousService
	addCalls := 0
	service.addService = func(micro.Config) (micro.Service, error) {
		addCalls++
		if addCalls == 1 {
			return nil, addErr
		}
		return replacementService, nil
	}

	err := service.replaceService(context.Background())

	if !errors.Is(err, addErr) {
		t.Fatalf("replaceService() error = %v, want AddService error", err)
	}
	if service.service != nil {
		t.Fatal("replaceService() retained a stopped service after AddService failed")
	}

	if err := service.replaceService(context.Background()); err != nil {
		t.Fatalf("replaceService() retry error = %v", err)
	}
	if previousService.stopCalls != 1 {
		t.Fatalf("previous service Stop() calls = %d, want 1", previousService.stopCalls)
	}
	if addCalls != 2 {
		t.Fatalf("AddService calls = %d, want 2", addCalls)
	}
	if service.service != replacementService {
		t.Fatal("replaceService() retry did not retain the replacement service")
	}
}

func TestSetupAuthHandlerRequiresAnAuthenticatorForANewHandler(t *testing.T) {
	issuer, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatalf("create issuer: %v", err)
	}
	service := &AuthService{kp: issuer}

	err = service.setupAuthHandler(context.Background())

	if err == nil || err.Error() != "network credential authenticator is required" {
		t.Fatalf("setupAuthHandler() error = %v, want missing authenticator error", err)
	}
	if service.authorizationHandler != nil {
		t.Fatal("setupAuthHandler() created handler without authenticator")
	}
}

func newLifecycleTestAuthService(t *testing.T) *AuthService {
	t.Helper()

	service := newTestAuthService(
		t,
		auth.NewNetworkCredentialAuthenticator(nil, nil, &fakeNATSJWTVerifier{}),
	)
	service.natsManager = &ConnectionManager{nc: &natsgo.Conn{}}
	return service
}
