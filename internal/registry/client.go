// Package registry retrieves application release information from the SimpleCloud registry.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"controller-v2/internal/logger"

	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// RegistryURL is the registry service endpoint, and CacheDuration is the version cache lifetime.
const (
	RegistryURL          = "https://registry.simplecloud.app"
	CacheDuration        = 10 * time.Second
	registryFetchTimeout = 10 * time.Second
)

// ReleaseFile describes a downloadable artifact attached to a registry release.
type ReleaseFile struct {
	ID               string   `json:"id"`
	ReleaseID        string   `json:"release_id"`
	Platform         string   `json:"platform"`
	PlatformVersions []string `json:"platform_versions"`
	Arch             string   `json:"arch"`
	FileKey          string   `json:"file_key"`
	FileSize         int64    `json:"file_size"`
	Checksum         string   `json:"checksum"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

// Release describes an application release returned by the registry.
type Release struct {
	ID            string        `json:"id"`
	ApplicationID string        `json:"application_id"`
	Version       string        `json:"version"`
	ManualUpdate  bool          `json:"manual_update"`
	CreatedAt     string        `json:"created_at"`
	UpdatedAt     string        `json:"updated_at"`
	Files         []ReleaseFile `json:"files"`
}

type cachedVersion struct {
	version   string
	fetchedAt time.Time
}

// Client retrieves and caches application release versions.
type Client struct {
	httpClient *http.Client
	cache      map[string]cachedVersion
	mu         sync.RWMutex
	group      singleflight.Group
}

// NewClient creates a registry client with a bounded request timeout.
func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{
			Timeout: registryFetchTimeout,
		},
		cache: make(map[string]cachedVersion),
	}
}

// GetLatestVersion returns the latest known version for an application.
func (c *Client) GetLatestVersion(ctx context.Context, appSlug string) (string, error) {
	c.mu.RLock()
	cached, exists := c.cache[appSlug]
	c.mu.RUnlock()

	if exists && time.Since(cached.fetchedAt) < CacheDuration {
		return cached.version, nil
	}

	if err := ctx.Err(); err != nil {
		if exists {
			return cached.version, nil
		}
		return "", err
	}

	resultChannel := c.group.DoChan(appSlug, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.Background(), c.fetchTimeout())
		defer cancel()

		version, err := c.fetchLatestVersion(fetchCtx, appSlug)
		if err != nil {
			return nil, err
		}

		c.mu.Lock()
		c.cache[appSlug] = cachedVersion{
			version:   version,
			fetchedAt: time.Now(),
		}
		c.mu.Unlock()

		return version, nil
	})

	select {
	case <-ctx.Done():
		if exists {
			return cached.version, nil
		}
		return "", ctx.Err()
	case result := <-resultChannel:
		if result.Err != nil {
			if exists {
				return cached.version, nil
			}
			return "", result.Err
		}

		return result.Val.(string), nil
	}
}

func (c *Client) fetchTimeout() time.Duration {
	if c.httpClient.Timeout > 0 {
		return c.httpClient.Timeout
	}
	return registryFetchTimeout
}

func (c *Client) fetchLatestVersion(ctx context.Context, appSlug string) (string, error) {
	url := fmt.Sprintf("%s/v1/applications/%s/releases", RegistryURL, appSlug)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create registry request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to fetch releases: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.Warn(
				"Failed to close registry response body",
				zap.String("operation", "fetch_latest_version"),
				zap.String("application_slug", appSlug),
				zap.String("url", url),
				zap.Error(closeErr),
			)
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry returned status %d", resp.StatusCode)
	}

	var releases []Release
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return "", fmt.Errorf("failed to decode releases: %w", err)
	}

	if len(releases) == 0 {
		return "", nil
	}

	return releases[0].Version, nil
}

// CheckForUpdate reports whether currentVersion differs from the latest registry version.
func (c *Client) CheckForUpdate(
	ctx context.Context,
	appSlug, currentVersion string,
) (needsUpdate bool, latestVersion string, err error) {
	latestVersion, err = c.GetLatestVersion(ctx, appSlug)
	if err != nil {
		return false, "", err
	}

	if latestVersion == "" {
		return false, "", nil
	}

	needsUpdate = currentVersion != "" && latestVersion != currentVersion
	return needsUpdate, latestVersion, nil
}
