package reconciliation

import (
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"encoding/json"
)

func buildHostPreferences(serverHosts []db.Serverhost, deploymentConfigJSON []byte) []allocation.HostPreference {
	var config models.DeploymentConfig
	if err := json.Unmarshal(deploymentConfigJSON, &config); err != nil {
		return nil
	}

	switch config.Strategy {
	case "blacklist":
		return buildBlacklistHostPreferences(serverHosts, config)
	case "whitelist":
		return buildWhitelistHostPreferences(serverHosts, config)
	default:
		return nil
	}
}

func buildWhitelistHostPreferences(serverHosts []db.Serverhost, config models.DeploymentConfig) []allocation.HostPreference {
	whitelistedHosts := make(map[string]int, len(config.Hosts))
	for _, host := range config.Hosts {
		whitelistedHosts[host.Name] = host.Priority
	}

	preferences := make([]allocation.HostPreference, 0, len(serverHosts))
	for _, serverHost := range serverHosts {
		priority, exists := whitelistedHosts[serverHost.HostName]
		if !exists {
			continue
		}

		preferences = append(preferences, allocation.HostPreference{
			HostID:   serverHost.ID.String(),
			Priority: priority,
		})
	}

	return preferences
}

func buildBlacklistHostPreferences(serverHosts []db.Serverhost, config models.DeploymentConfig) []allocation.HostPreference {
	blacklistedHosts := make(map[string]bool, len(config.Hosts))
	for _, host := range config.Hosts {
		blacklistedHosts[host.Name] = true
	}

	preferences := make([]allocation.HostPreference, 0, len(serverHosts))
	for _, serverHost := range serverHosts {
		if blacklistedHosts[serverHost.HostName] {
			continue
		}

		preferences = append(preferences, allocation.HostPreference{
			HostID:   serverHost.ID.String(),
			Priority: 0,
		})
	}

	return preferences
}
