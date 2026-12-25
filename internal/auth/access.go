// Package auth verifies identities and evaluates network permissions.
package auth

// HasAccessToNetwork checks if the user has an organization entry for the given network.
// Authorization is handled by the permission system (requirePermission), not by roles.
func HasAccessToNetwork(claims *Claims, networkID string) bool {
	for _, org := range claims.Organizations {
		if org.NetworkID == networkID {
			return true
		}
	}
	return false
}
