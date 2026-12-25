package cache

import (
	"context"
	"testing"
	"time"
)

func TestNewStoreReturnsConfiguredValkeyConnectionFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	store, err := NewStore(ctx, Config{
		ValkeyURL:  "redis://127.0.0.1:1",
		DefaultTTL: time.Minute,
	})

	if err == nil {
		if store != nil {
			_ = store.Close()
		}
		t.Fatal("NewStore() error = nil, want configured Valkey connection failure")
	}
	if store != nil {
		t.Fatalf("NewStore() store = %T, want nil when configured Valkey is unavailable", store)
	}
}

func TestBuildValkeyClientOption_DirectAddress(t *testing.T) {
	t.Parallel()

	opt, err := buildValkeyClientOption(ValkeyClientConfig{
		URL: "127.0.0.1:6379",
	})
	if err != nil {
		t.Fatalf("buildValkeyClientOption() error = %v", err)
	}

	if got, want := len(opt.InitAddress), 1; got != want {
		t.Fatalf("InitAddress length = %d, want %d", got, want)
	}
	if got, want := opt.InitAddress[0], "127.0.0.1:6379"; got != want {
		t.Fatalf("InitAddress[0] = %q, want %q", got, want)
	}
	if opt.Sentinel.MasterSet != "" {
		t.Fatalf("Sentinel.MasterSet = %q, want empty", opt.Sentinel.MasterSet)
	}
}

func TestBuildValkeyClientOption_SentinelOverridesInitAddresses(t *testing.T) {
	t.Parallel()

	opt, err := buildValkeyClientOption(ValkeyClientConfig{
		URL:               "redis://user:pass@cache.internal:6379/1",
		SentinelMasterSet: "mymaster",
		SentinelAddresses: []string{"sentinel-1:26379", "sentinel-2:26379"},
	})
	if err != nil {
		t.Fatalf("buildValkeyClientOption() error = %v", err)
	}

	if got, want := opt.Sentinel.MasterSet, "mymaster"; got != want {
		t.Fatalf("Sentinel.MasterSet = %q, want %q", got, want)
	}
	if got, want := opt.Username, "user"; got != want {
		t.Fatalf("Username = %q, want %q", got, want)
	}
	if got, want := opt.Password, "pass"; got != want {
		t.Fatalf("Password = %q, want %q", got, want)
	}
	if got, want := opt.SelectDB, 1; got != want {
		t.Fatalf("SelectDB = %d, want %d", got, want)
	}

	wantAddrs := []string{"sentinel-1:26379", "sentinel-2:26379"}
	if got, want := len(opt.InitAddress), len(wantAddrs); got != want {
		t.Fatalf("InitAddress length = %d, want %d", got, want)
	}
	for i, want := range wantAddrs {
		if got := opt.InitAddress[i]; got != want {
			t.Fatalf("InitAddress[%d] = %q, want %q", i, got, want)
		}
	}
}

func TestBuildValkeyClientOption_RejectsIncompleteSentinelConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config ValkeyClientConfig
	}{
		{
			name: "addresses without master set",
			config: ValkeyClientConfig{
				SentinelAddresses: []string{"sentinel-1:26379"},
			},
		},
		{
			name: "sentinel password without master set or addresses",
			config: ValkeyClientConfig{
				SentinelPassword: "sentinel-secret",
			},
		},
		{
			name: "master set and sentinel password without addresses",
			config: ValkeyClientConfig{
				SentinelMasterSet: "mymaster",
				SentinelPassword:  "sentinel-secret",
			},
		},
		{
			name: "addresses and sentinel password without master set",
			config: ValkeyClientConfig{
				SentinelAddresses: []string{"sentinel-1:26379"},
				SentinelPassword:  "sentinel-secret",
			},
		},
		{
			name: "URL and master set without sentinel addresses",
			config: ValkeyClientConfig{
				URL:               "127.0.0.1:6379",
				SentinelMasterSet: "mymaster",
			},
		},
		{
			name: "URL and sentinel addresses without master set",
			config: ValkeyClientConfig{
				URL:               "127.0.0.1:6379",
				SentinelAddresses: []string{"sentinel-1:26379"},
			},
		},
		{
			name: "URL and sentinel password without master set or addresses",
			config: ValkeyClientConfig{
				URL:              "127.0.0.1:6379",
				SentinelPassword: "sentinel-secret",
			},
		},
		{
			name: "URL, master set, and sentinel password without addresses",
			config: ValkeyClientConfig{
				URL:               "127.0.0.1:6379",
				SentinelMasterSet: "mymaster",
				SentinelPassword:  "sentinel-secret",
			},
		},
		{
			name: "URL, addresses, and sentinel password without master set",
			config: ValkeyClientConfig{
				URL:               "127.0.0.1:6379",
				SentinelAddresses: []string{"sentinel-1:26379"},
				SentinelPassword:  "sentinel-secret",
			},
		},
		{
			name: "empty sentinel address",
			config: ValkeyClientConfig{
				SentinelMasterSet: "mymaster",
				SentinelAddresses: []string{"sentinel-1:26379", " "},
			},
		},
		{
			name: "blank master set with sentinel address",
			config: ValkeyClientConfig{
				SentinelMasterSet: " ",
				SentinelAddresses: []string{"sentinel-1:26379"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := buildValkeyClientOption(tt.config)
			if err == nil {
				t.Fatal("buildValkeyClientOption() error = nil, want incomplete Sentinel configuration error")
			}
		})
	}
}

func TestBuildValkeyClientOption_AcceptsStandaloneURLWithPassword(t *testing.T) {
	t.Parallel()

	opt, err := buildValkeyClientOption(ValkeyClientConfig{
		URL:      "127.0.0.1:6379",
		Password: "valkey-secret",
	})
	if err != nil {
		t.Fatalf("buildValkeyClientOption() error = %v", err)
	}

	if got, want := opt.InitAddress, []string{"127.0.0.1:6379"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("InitAddress = %v, want %v", got, want)
	}
	if got, want := opt.Password, "valkey-secret"; got != want {
		t.Fatalf("Password = %q, want %q", got, want)
	}
}
