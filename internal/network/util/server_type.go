package util

const (
	// ServerTypeServer identifies a playable server.
	ServerTypeServer = "SERVER"

	// ServerTypeProxy identifies a network proxy.
	ServerTypeProxy = "PROXY"
)

// IsValidServerType reports whether serverType is a supported server type.
func IsValidServerType(serverType string) bool {
	switch serverType {
	case ServerTypeServer, ServerTypeProxy:
		return true
	default:
		return false
	}
}
