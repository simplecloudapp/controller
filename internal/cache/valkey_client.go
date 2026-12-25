package cache

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ValkeyClientConfig configures a shared Valkey client.
type ValkeyClientConfig struct {
	URL               string
	Password          string
	SentinelMasterSet string
	SentinelAddresses []string
	SentinelPassword  string
}

// NewValkeyClient creates a Valkey client that supports either the current direct-address
// mode or Sentinel mode when a master set is configured.
func NewValkeyClient(ctx context.Context, config ValkeyClientConfig) (valkey.Client, error) {
	opt, err := buildValkeyClientOption(config)
	if err != nil {
		return nil, err
	}

	client, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("create valkey client: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := client.Do(pingCtx, client.B().Ping().Build()).Error(); err != nil {
		client.Close()
		return nil, fmt.Errorf("ping valkey: %w", err)
	}

	return client, nil
}

func buildValkeyClientOption(config ValkeyClientConfig) (valkey.ClientOption, error) {
	var opt valkey.ClientOption
	if err := validateValkeyClientConfig(config); err != nil {
		return opt, err
	}

	switch {
	case config.URL == "" && len(config.SentinelAddresses) == 0:
		return opt, fmt.Errorf("valkey URL is empty")
	case strings.Contains(config.URL, "://"):
		parsed, err := valkey.ParseURL(config.URL)
		if err != nil {
			return opt, fmt.Errorf("parse valkey URL: %w", err)
		}
		opt = parsed
	case config.URL != "":
		opt.InitAddress = []string{config.URL}
	}

	if len(config.SentinelAddresses) > 0 {
		opt.InitAddress = append([]string(nil), config.SentinelAddresses...)
	}

	if config.Password != "" {
		opt.Password = config.Password
	}

	if config.SentinelMasterSet != "" {
		opt.Sentinel.MasterSet = config.SentinelMasterSet
	}

	if config.SentinelPassword != "" {
		opt.Sentinel.Password = config.SentinelPassword
	}

	return opt, nil
}

func validateValkeyClientConfig(config ValkeyClientConfig) error {
	hasSentinelConfig := config.SentinelMasterSet != "" ||
		len(config.SentinelAddresses) > 0 ||
		config.SentinelPassword != ""
	if !hasSentinelConfig {
		return nil
	}
	if strings.TrimSpace(config.SentinelMasterSet) == "" {
		return fmt.Errorf("sentinel master set is required when Sentinel is configured")
	}
	if len(config.SentinelAddresses) == 0 {
		return fmt.Errorf("sentinel requires at least one address")
	}
	for _, address := range config.SentinelAddresses {
		if strings.TrimSpace(address) == "" {
			return fmt.Errorf("sentinel addresses must not be empty")
		}
	}

	return nil
}
