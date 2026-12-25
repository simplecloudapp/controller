//go:build integration && smoke

package smoke

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	"github.com/nats-io/nkeys"
)

const (
	smokeSetupTimeout   = 3 * time.Minute
	smokeCleanupTimeout = 30 * time.Second
)

var suite *smokeSuite

type smokeSuite struct {
	environment   *testsupport.Environment
	binary        string
	workDir       string
	userSeedFile  string
	userPublicKey string
	issuerSeed    string
}

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), smokeSetupTimeout)
	smoke, err := startSmokeSuite(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	suite = smoke

	code := m.Run()
	if err := smoke.close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func startSmokeSuite(ctx context.Context) (*smokeSuite, error) {
	workDir, err := os.MkdirTemp("", "controller-release-smoke-*")
	if err != nil {
		return nil, fmt.Errorf("create smoke working directory: %w", err)
	}
	smoke := &smokeSuite{workDir: workDir}
	if err := smoke.buildController(ctx); err != nil {
		return nil, errors.Join(err, smoke.close())
	}
	if err := smoke.writeNKeySeeds(); err != nil {
		return nil, errors.Join(err, smoke.close())
	}
	smoke.environment, err = testsupport.StartWithConfig(ctx, testsupport.EnvironmentConfig{
		NATSUserPublicKey: smoke.userPublicKey,
	})
	if err != nil {
		return nil, errors.Join(err, smoke.close())
	}
	return smoke, nil
}

func (s *smokeSuite) buildController(ctx context.Context) error {
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	s.binary = filepath.Join(s.workDir, "controller")
	command := exec.CommandContext(ctx, "go", "build", "-race", "-o", s.binary, "./cmd")
	command.Dir = root
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("build production controller with race detector: %w\n%s", err, output)
	}
	return nil
}

func (s *smokeSuite) writeNKeySeeds() error {
	user, err := nkeys.CreateUser()
	if err != nil {
		return fmt.Errorf("create NATS user key: %w", err)
	}
	userSeed, err := user.Seed()
	if err != nil {
		return fmt.Errorf("read NATS user seed: %w", err)
	}
	s.userSeedFile = filepath.Join(s.workDir, "nats-user.seed")
	if err := os.WriteFile(s.userSeedFile, userSeed, 0o600); err != nil {
		return fmt.Errorf("write NATS user seed: %w", err)
	}
	userPublicKey, err := user.PublicKey()
	if err != nil {
		return fmt.Errorf("read NATS user public key: %w", err)
	}
	s.userPublicKey = userPublicKey

	issuer, err := nkeys.CreateAccount()
	if err != nil {
		return fmt.Errorf("create NATS issuer key: %w", err)
	}
	issuerSeed, err := issuer.Seed()
	if err != nil {
		return fmt.Errorf("read NATS issuer seed: %w", err)
	}
	s.issuerSeed = string(issuerSeed)
	return nil
}

func (s *smokeSuite) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), smokeCleanupTimeout)
	defer cancel()
	var errs []error
	if s.environment != nil {
		errs = append(errs, s.environment.Close(ctx))
	}
	if s.workDir != "" {
		errs = append(errs, os.RemoveAll(s.workDir))
	}
	return errors.Join(errs...)
}

func repositoryRoot() (string, error) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("locate release smoke source")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..")), nil
}
