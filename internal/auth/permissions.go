package auth

// Action represents a permission action
type Action string

const (
	// ActionRead grants permission to read a resource.
	ActionRead Action = "read"
	// ActionWrite grants permission to modify a resource.
	ActionWrite Action = "write"
	// ActionDelete grants permission to delete a resource.
	ActionDelete Action = "delete"
	// ActionExecute grants permission to execute an operation on a resource.
	ActionExecute Action = "execute"
	// ActionAll grants every action on a resource.
	ActionAll Action = "*"
)

// Resource represents a resource type
type Resource string

const (
	// ResourceServerGroups identifies server group resources.
	ResourceServerGroups Resource = "server_groups"
	// ResourcePersistentServers identifies persistent server resources.
	ResourcePersistentServers Resource = "persistent_servers"
	// ResourceServers identifies server instance resources.
	ResourceServers Resource = "servers"
	// ResourceServerhosts identifies server host resources.
	ResourceServerhosts Resource = "serverhosts"
	// ResourceBlueprints identifies blueprint resources.
	ResourceBlueprints Resource = "blueprints"
	// ResourcePlugins identifies plugin resources.
	ResourcePlugins Resource = "plugins"
	// ResourcePluginAssignments identifies plugin assignment resources.
	ResourcePluginAssignments Resource = "plugin_assignments"
	// ResourcePlayers identifies player resources.
	ResourcePlayers Resource = "players"
	// ResourceStats identifies aggregate statistics resources.
	ResourceStats Resource = "stats"
	// ResourceMetrics identifies runtime metrics resources.
	ResourceMetrics Resource = "metrics"
	// ResourceNetworks identifies network resources.
	ResourceNetworks Resource = "networks"
	// ResourceEnvironmentVariables identifies environment-variable resources.
	ResourceEnvironmentVariables Resource = "environment_variables"
	// ResourceSecrets identifies secret resources.
	ResourceSecrets Resource = "secrets"
	// ResourceAuditLog identifies a network's audit log. It is network-wide:
	// read access covers every event, whatever resource it concerns.
	ResourceAuditLog Resource = "audit_log"
	// ResourceAll identifies every resource type.
	ResourceAll Resource = "*"
)

// Permission represents a single permission grant
type Permission struct {
	Resource   string `json:"resource"`
	ResourceID string `json:"resourceId,omitempty"`
	Action     string `json:"action"`
}

// PermissionChecker handles permission validation
type PermissionChecker struct{}

// NewPermissionChecker creates a new permission checker
func NewPermissionChecker() *PermissionChecker {
	return &PermissionChecker{}
}

// HasPermission checks if the claims grant access to the resource/action
func (pc *PermissionChecker) HasPermission(
	claims *Claims,
	networkID string,
	resource Resource,
	action Action,
	resourceID string,
) bool {
	if claims == nil {
		return false
	}

	// Find the organization for this network
	var org *Organization
	for i := range claims.Organizations {
		if claims.Organizations[i].NetworkID == networkID {
			org = &claims.Organizations[i]
			break
		}
	}

	if org == nil {
		return false
	}

	// Check each permission
	for _, perm := range org.Permissions {
		if pc.permissionMatches(perm, resource, action, resourceID) {
			return true
		}
	}

	return false
}

// permissionMatches checks if a single permission grants the requested access
func (pc *PermissionChecker) permissionMatches(
	perm Permission,
	resource Resource,
	action Action,
	resourceID string,
) bool {
	// Check resource match (wildcard or exact)
	if perm.Resource != string(ResourceAll) && perm.Resource != string(resource) {
		return false
	}

	// Check action match (wildcard or exact)
	if perm.Action != string(ActionAll) && perm.Action != string(action) {
		return false
	}

	// Check resource ID match
	// If permission has a specific resourceID, it must match the requested one
	// If permission has no resourceID (empty), it applies to all instances
	if perm.ResourceID != "" && perm.ResourceID != resourceID {
		return false
	}

	return true
}

// HasServerPermission checks permission for server operations with inheritance from parent groups
// Servers inherit permissions from their parent server_group or persistent_server
func (pc *PermissionChecker) HasServerPermission(
	claims *Claims,
	networkID string,
	action Action,
	serverGroupID string,
	persistentServerID string,
) bool {
	// Direct server permission (wildcard for all servers)
	if pc.HasPermission(claims, networkID, ResourceServers, action, "") {
		return true
	}

	// Inherited from server group
	if serverGroupID != "" {
		// Check for specific group permission
		if pc.HasPermission(claims, networkID, ResourceServerGroups, action, serverGroupID) {
			return true
		}
		// Check for wildcard server_groups permission
		if pc.HasPermission(claims, networkID, ResourceServerGroups, action, "") {
			return true
		}
	}

	// Inherited from persistent server
	if persistentServerID != "" {
		// Check for specific persistent server permission
		if pc.HasPermission(claims, networkID, ResourcePersistentServers, action, persistentServerID) {
			return true
		}
		// Check for wildcard persistent_servers permission
		if pc.HasPermission(claims, networkID, ResourcePersistentServers, action, "") {
			return true
		}
	}

	return false
}

// HasAnyPermission checks if user has any of the given permissions
func (pc *PermissionChecker) HasAnyPermission(
	claims *Claims,
	networkID string,
	checks []PermissionCheck,
) bool {
	for _, check := range checks {
		if pc.HasPermission(claims, networkID, check.Resource, check.Action, check.ResourceID) {
			return true
		}
	}
	return false
}

// PermissionCheck represents a single permission check
type PermissionCheck struct {
	Resource   Resource
	Action     Action
	ResourceID string
}

// ResourceFilter describes the result of a list permission check.
// If AllowAll is true, no filtering is needed.
// Otherwise, AllowedIDs contains the specific resource IDs the user has access to.
type ResourceFilter struct {
	AllowAll   bool
	AllowedIDs []string
}

// GetResourceFilter checks whether the user can list resources of the given type.
// Returns a filter that either allows all (wildcard permission) or a set of specific IDs.
func (pc *PermissionChecker) GetResourceFilter(
	claims *Claims,
	networkID string,
	resource Resource,
	action Action,
) *ResourceFilter {
	if claims == nil {
		return nil
	}

	var org *Organization
	for i := range claims.Organizations {
		if claims.Organizations[i].NetworkID == networkID {
			org = &claims.Organizations[i]
			break
		}
	}
	if org == nil {
		return nil
	}

	var allowedIDs []string
	for _, perm := range org.Permissions {
		// Check resource match
		if perm.Resource != string(ResourceAll) && perm.Resource != string(resource) {
			continue
		}
		// Check action match
		if perm.Action != string(ActionAll) && perm.Action != string(action) {
			continue
		}
		// Wildcard permission (no resourceID) → allow all
		if perm.ResourceID == "" {
			return &ResourceFilter{AllowAll: true}
		}
		allowedIDs = append(allowedIDs, perm.ResourceID)
	}

	if len(allowedIDs) == 0 {
		return nil
	}
	return &ResourceFilter{AllowedIDs: allowedIDs}
}
