// Package util provides network state constants and in-memory network views.
package util

import (
	"controller-v2/internal/db"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// ServerStateAvailable identifies a server that is ready to accept players.
	ServerStateAvailable = "AVAILABLE"

	// ServerStateStarting identifies a server whose process is starting.
	ServerStateStarting = "STARTING"

	// ServerStatePreparing identifies a server whose resources are being prepared.
	ServerStatePreparing = "PREPARING"

	// ServerStateQueued identifies a server waiting to start.
	ServerStateQueued = "QUEUED"

	// ServerStateIngame identifies a server running an active game.
	ServerStateIngame = "INGAME"

	// ServerStateStopping identifies a server whose process is stopping.
	ServerStateStopping = "STOPPING"

	// ServerStateCleanup identifies a server whose resources are being cleaned up.
	ServerStateCleanup = "CLEANUP"

	// ServerStateStopped identifies a server whose process has stopped.
	ServerStateStopped = "STOPPED"
)

// ValidServerStates contains every supported server state.
var ValidServerStates = map[string]bool{
	ServerStateQueued:    true,
	ServerStatePreparing: true,
	ServerStateStarting:  true,
	ServerStateAvailable: true,
	ServerStateIngame:    true,
	ServerStateStopping:  true,
	ServerStateCleanup:   true,
	ServerStateStopped:   true,
}

// IsValidServerState reports whether state is a supported server state.
func IsValidServerState(state string) bool {
	return ValidServerStates[state]
}

// NetworkInfo provides an in-memory view of a network and its related resources.
type NetworkInfo struct {
	mcNetwork            db.McNetwork
	allServers           []ServerWithMetrics
	allGroups            []db.ServerGroup
	allHosts             []db.Serverhost
	allBlueprints        []db.Blueprint
	allPersistentServers []db.PersistentServer
	allManualStarts      []db.ManualServerStart
	allPlugins           []db.Plugin
	allPluginAssignments []db.PluginAssignment
	allRollingRestarts   []db.RollingRestart
}

// ResolvedPlugin describes a plugin assignment combined with its plugin metadata.
type ResolvedPlugin struct {
	ID          pgtype.UUID
	Name        string
	SourceType  string
	SourceValue string
	Version     pgtype.Text
	Required    bool
}

// NewNetworkInfo creates a network view from the supplied resources.
func NewNetworkInfo(
	network db.McNetwork,
	allServers []ServerWithMetrics,
	allGroups []db.ServerGroup,
	allHosts []db.Serverhost,
	allBlueprints []db.Blueprint,
	allPersistentServers []db.PersistentServer,
	allManualStarts []db.ManualServerStart,
	allPlugins []db.Plugin,
	allPluginAssignments []db.PluginAssignment,
	allRollingRestarts []db.RollingRestart,
) *NetworkInfo {
	return &NetworkInfo{
		mcNetwork:            network,
		allServers:           allServers,
		allGroups:            allGroups,
		allHosts:             allHosts,
		allBlueprints:        allBlueprints,
		allPersistentServers: allPersistentServers,
		allManualStarts:      allManualStarts,
		allPlugins:           allPlugins,
		allPluginAssignments: allPluginAssignments,
		allRollingRestarts:   allRollingRestarts,
	}
}

// GetServersWithMetrics returns all servers and their latest metrics.
func (n *NetworkInfo) GetServersWithMetrics() []ServerWithMetrics {
	return n.allServers
}

// GetServers returns all servers without their metrics.
func (n *NetworkInfo) GetServers() []*db.Server {
	servers := make([]*db.Server, len(n.allServers))
	for i, serverWithMetrics := range n.allServers {
		servers[i] = serverWithMetrics.Server
	}
	return servers
}

// GetGroupCount returns the number of server groups in the network.
func (n *NetworkInfo) GetGroupCount() int {
	return len(n.allGroups)
}

// GetGroups returns all server groups in the network.
func (n *NetworkInfo) GetGroups() []db.ServerGroup {
	return n.allGroups
}

// GetHosts returns all server hosts in the network.
func (n *NetworkInfo) GetHosts() []db.Serverhost {
	return n.allHosts
}

// GetNetwork returns the network represented by this view.
func (n *NetworkInfo) GetNetwork() db.McNetwork {
	return n.mcNetwork
}

// GetBlueprints returns all blueprints available to the network.
func (n *NetworkInfo) GetBlueprints() []db.Blueprint {
	return n.allBlueprints
}

// GetPersistentServers returns all persistent servers in the network.
func (n *NetworkInfo) GetPersistentServers() []db.PersistentServer {
	return n.allPersistentServers
}

// GetManualServerStarts returns all pending manual server starts in the network.
func (n *NetworkInfo) GetManualServerStarts() []db.ManualServerStart {
	return n.allManualStarts
}

// GetManualServerStartsForGroup returns manual server starts for groupID.
func (n *NetworkInfo) GetManualServerStartsForGroup(groupID pgtype.UUID) []db.ManualServerStart {
	var starts []db.ManualServerStart
	for _, start := range n.allManualStarts {
		if start.ServerGroupID == groupID {
			starts = append(starts, start)
		}
	}
	return starts
}

// GetHostByID returns the host with id, or nil when no host matches.
func (n *NetworkInfo) GetHostByID(id pgtype.UUID) *db.Serverhost {
	for _, host := range n.allHosts {
		if host.ID == id {
			return &host
		}
	}
	return nil
}

// GetServersWithMetricsByGroup returns servers and metrics for groupID.
func (n *NetworkInfo) GetServersWithMetricsByGroup(groupID pgtype.UUID) []ServerWithMetrics {
	var servers []ServerWithMetrics
	for _, server := range n.allServers {
		if server.ServerGroupID.Valid && server.ServerGroupID == groupID {
			servers = append(servers, server)
		}
	}
	return servers
}

// GetServersWithMetricsByState returns servers and metrics whose state matches.
func (n *NetworkInfo) GetServersWithMetricsByState(state string) []ServerWithMetrics {
	var servers []ServerWithMetrics
	for _, server := range n.allServers {
		if server.State == state {
			servers = append(servers, server)
		}
	}
	return servers
}

// GetServersByState returns servers whose state matches.
func (n *NetworkInfo) GetServersByState(state string) []*db.Server {
	var servers []*db.Server
	for _, serverWithMetrics := range n.allServers {
		if serverWithMetrics.State == state {
			servers = append(servers, serverWithMetrics.Server)
		}
	}
	return servers
}

// GetPersistentServerByID returns the persistent server with id, or nil when none matches.
func (n *NetworkInfo) GetPersistentServerByID(id pgtype.UUID) *db.PersistentServer {
	for _, server := range n.allPersistentServers {
		if server.ID == id {
			return &server
		}
	}
	return nil
}

// GetGroupByID returns the group with id from groups, or nil when none matches.
func (n *NetworkInfo) GetGroupByID(groups []db.ServerGroup, id pgtype.UUID) *db.ServerGroup {
	for _, group := range groups {
		if group.ID == id {
			return &group
		}
	}
	return nil
}

// GetPlugins returns all plugins available to the network.
func (n *NetworkInfo) GetPlugins() []db.Plugin {
	return n.allPlugins
}

// GetPluginAssignments returns all plugin assignments in the network.
func (n *NetworkInfo) GetPluginAssignments() []db.PluginAssignment {
	return n.allPluginAssignments
}

// GetResolvedPluginsForServerGroup returns resolved plugin assignments for groupID.
func (n *NetworkInfo) GetResolvedPluginsForServerGroup(groupID pgtype.UUID) []ResolvedPlugin {
	return n.resolvePlugins(func(assignment db.PluginAssignment) bool {
		return assignment.ServerGroupID.Valid && assignment.ServerGroupID.Bytes == groupID.Bytes
	})
}

// GetResolvedPluginsForPersistentServer returns resolved plugin assignments for persistentServerID.
func (n *NetworkInfo) GetResolvedPluginsForPersistentServer(persistentServerID pgtype.UUID) []ResolvedPlugin {
	return n.resolvePlugins(func(assignment db.PluginAssignment) bool {
		return assignment.PersistentServerID.Valid && assignment.PersistentServerID.Bytes == persistentServerID.Bytes
	})
}

func (n *NetworkInfo) resolvePlugins(match func(db.PluginAssignment) bool) []ResolvedPlugin {
	result := make([]ResolvedPlugin, 0)
	for _, assignment := range n.allPluginAssignments {
		if !match(assignment) {
			continue
		}
		for _, plugin := range n.allPlugins {
			if plugin.ID.Bytes != assignment.PluginID.Bytes {
				continue
			}
			result = append(result, ResolvedPlugin{
				ID:          plugin.ID,
				Name:        plugin.Name,
				SourceType:  plugin.SourceType,
				SourceValue: plugin.SourceValue,
				Version:     assignment.Version,
				Required:    assignment.Required,
			})
			break
		}
	}
	return result
}

// GetRollingRestarts returns the active rolling restart operations in the network.
func (n *NetworkInfo) GetRollingRestarts() []db.RollingRestart {
	return n.allRollingRestarts
}
