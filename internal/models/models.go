package models

// RegisterNetworkRequest represents the request for network registration.
// @Description Request for network registration
type RegisterNetworkRequest struct {
	Name        string `json:"name,omitempty" example:"acme-network"`
	DisplayName string `json:"display_name,omitempty" example:"Acme Network"`
}

// RegisterNetworkResponse represents the response for network registration.
// The deprecated network_secret field carries the same value as network_password.
// @Description Response for network registration
type RegisterNetworkResponse struct {
	NetworkID   string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkName string `json:"network_name" example:"example-network"`
	Password    string `json:"network_password" example:"secretpassword"`

	// Deprecated: use network_password.
	Secret string `json:"network_secret" example:"secretpassword"`
}

// NewRegisterNetworkResponse fills both the current and the deprecated field
// spellings from a single set of values.
func NewRegisterNetworkResponse(networkID, networkName, password string) RegisterNetworkResponse {
	return RegisterNetworkResponse{
		NetworkID:   networkID,
		NetworkName: networkName,
		Password:    password,
		Secret:      password,
	}
}

// UpdateNetworkRequest represents the request for updating a network.
// @Description Request for updating a network
type UpdateNetworkRequest struct {
	Name string `json:"name" example:"acme-network"`
	// Omitted or blank keeps the stored display name, so it cannot be cleared.
	DisplayName string `json:"display_name,omitempty" example:"Acme Network"`
}

// UpdateNetworkResponse represents the response for updating a network.
// @Description Response for updating a network
type UpdateNetworkResponse struct {
	NetworkID   string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkName string `json:"network_name" example:"acme-network"`
	Message     string `json:"message" example:"Network updated successfully"`
}

// VerifyNetworkRequest represents the request for network verification
// @Description Request for network verification
type VerifyNetworkRequest struct {
	NetworkID       string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkPassword string `json:"network_password" example:"secretpassword"`

	// Deprecated: use network_password.
	NetworkSecret string `json:"network_secret" example:"secretpassword"`
}

// Credential returns the network password to verify, preferring the current
// field spelling over the deprecated one.
func (r VerifyNetworkRequest) Credential() string {
	if r.NetworkPassword != "" {
		return r.NetworkPassword
	}
	return r.NetworkSecret
}

// VerifyNetworkResponse represents the response for network verification
// @Description Response for network verification
type VerifyNetworkResponse struct {
	Valid   bool   `json:"valid" example:"true"`
	Message string `json:"message" example:"Network verified successfully"`
}

// RegisterServerhostRequest represents the request for serverhost registration
// @Description Request for serverhost registration
type RegisterServerhostRequest struct {
	HostName      string `json:"host_name" example:"ServerHost-1"`
	MaximumMemory int32  `json:"maximum_memory" example:"8192"`
}

// RegisterServerhostResponse represents the response for serverhost registration
// @Description Response for serverhost registration
type RegisterServerhostResponse struct {
	ServerhostID  string `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID     string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName      string `json:"host_name" example:"ServerHost-1"`
	MaximumMemory int32  `json:"maximum_memory" example:"8192"`
	LastKeepAlive string `json:"last_keep_alive" example:"2023-01-01T12:00:00Z"`
	Message       string `json:"message" example:"Serverhost registered successfully"`
}

// VerifyServerhostRequest represents the request for serverhost verification
// @Description Request for serverhost verification
type VerifyServerhostRequest struct {
	ServerhostID string `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
}

// VerifyServerhostResponse represents the response for serverhost verification
// @Description Response for serverhost verification
type VerifyServerhostResponse struct {
	Valid         bool   `json:"valid" example:"true"`
	Message       string `json:"message" example:"Serverhost verified successfully"`
	ServerhostID  string `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID     string `json:"network_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName      string `json:"host_name,omitempty" example:"ServerHost-1"`
	MaximumMemory int32  `json:"maximum_memory,omitempty" example:"8192"`
	LastKeepAlive string `json:"last_keep_alive,omitempty" example:"2023-01-01T12:00:00Z"`
}

// DeactivateServerhostRequest represents the request to deactivate/reactivate a serverhost
// @Description Request to deactivate or reactivate a serverhost
type DeactivateServerhostRequest struct {
	Deactivated bool `json:"deactivated" example:"true"`
}

// DeactivateServerhostResponse represents the response for serverhost deactivation
// @Description Response for serverhost deactivation operation
type DeactivateServerhostResponse struct {
	ServerhostID  string  `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName      string  `json:"host_name" example:"ServerHost-1"`
	Deactivated   bool    `json:"deactivated" example:"true"`
	DeactivatedAt *string `json:"deactivated_at,omitempty" example:"2023-01-01T12:00:00Z"`
	Message       string  `json:"message" example:"Serverhost deactivated successfully"`
}

// RestartServerhostsRequest represents the request to restart serverhosts
// @Description Request to restart one or more serverhosts without stopping their servers
type RestartServerhostsRequest struct {
	ServerhostIDs []string `json:"serverhost_ids" example:"123e4567-e89b-12d3-a456-426614174000"`
}

// RestartServerhostsResponse represents the response for restarting serverhosts
// @Description Response with one result per requested serverhost, in request order
type RestartServerhostsResponse struct {
	Results []ServerhostRestartResult `json:"results"`
}

// ServerhostRestartResult represents whether one serverhost received a restart request
// @Description Whether a serverhost acknowledged the restart request. An acknowledgment means it received the request, not that it restarts: a serverhost ignores the request while an update or restart is running or during a cooldown after one started.
type ServerhostRestartResult struct {
	ServerhostID string `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName     string `json:"host_name" example:"ServerHost-1"`
	Acknowledged bool   `json:"acknowledged" example:"true"`
	Error        string `json:"error,omitempty" example:"serverhost is not connected or does not support restarts"`
}

// ListServerhostsResponse represents the response for listing serverhosts
// @Description Response for listing serverhosts
type ListServerhostsResponse struct {
	Serverhosts []ServerhostSummary `json:"serverhosts"`
	Count       int                 `json:"count" example:"5"`
}

// ServerhostSummary represents a serverhost in list/get responses
// @Description Summary of a serverhost
type ServerhostSummary struct {
	ServerhostID                     string  `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID                        string  `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName                         string  `json:"host_name" example:"ServerHost-1"`
	MaximumMemory                    int32   `json:"maximum_memory" example:"8192"`
	Version                          *string `json:"version,omitempty" example:"1.0.0"`
	TargetedVersion                  *string `json:"targeted_version,omitempty" example:"1.2.3"`
	AutoUpdateTargetedVersion        bool    `json:"auto_update_targeted_version" example:"true"`
	InstalledJavaVersions            []int32 `json:"installed_java_versions" example:"8,17,21"`
	TotalMemoryBytes                 *int64  `json:"total_memory_bytes,omitempty" example:"34359738368"`
	TotalDiskSpaceBytes              *int64  `json:"total_disk_space_bytes,omitempty" example:"1000204886016"`
	AvailableDiskSpaceBytes          *int64  `json:"available_disk_space_bytes,omitempty" example:"750153664512"`
	OperatingSystem                  *string `json:"operating_system,omitempty" example:"Linux"`
	OperatingSystemVersion           *string `json:"operating_system_version,omitempty" example:"6.8.0-40-generic"`
	Architecture                     *string `json:"architecture,omitempty" example:"amd64"`
	LastKeepAlive                    string  `json:"last_keep_alive" example:"2023-01-01T12:00:00Z"`
	Deactivated                      bool    `json:"deactivated" example:"false"`
	DeactivatedAt                    *string `json:"deactivated_at,omitempty" example:"2023-01-01T12:00:00Z"`
	StartedAt                        *string `json:"started_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostGatewaySlug            string  `json:"serverhost_gateway_slug" example:"9f1f7f2c9a224bb29f9e0f7e5b2a070a"`
	ServerhostGatewayLastConnectedAt *string `json:"serverhost_gateway_last_connected_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostAccessMode             string  `json:"serverhost_access_mode" example:"MANAGED_GATEWAY"`
	ServerhostCustomURL              *string `json:"serverhost_custom_url,omitempty" example:"https://files.example.com"`
	CreatedAt                        string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt                        string  `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// GetServerhostResponse represents the response for getting a single serverhost
// @Description Response for getting a serverhost
type GetServerhostResponse struct {
	ServerhostID                     string  `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID                        string  `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName                         string  `json:"host_name" example:"ServerHost-1"`
	MaximumMemory                    int32   `json:"maximum_memory" example:"8192"`
	TargetedVersion                  *string `json:"targeted_version,omitempty" example:"1.2.3"`
	AutoUpdateTargetedVersion        bool    `json:"auto_update_targeted_version" example:"true"`
	InstalledJavaVersions            []int32 `json:"installed_java_versions" example:"8,17,21"`
	TotalMemoryBytes                 *int64  `json:"total_memory_bytes,omitempty" example:"34359738368"`
	TotalDiskSpaceBytes              *int64  `json:"total_disk_space_bytes,omitempty" example:"1000204886016"`
	AvailableDiskSpaceBytes          *int64  `json:"available_disk_space_bytes,omitempty" example:"750153664512"`
	OperatingSystem                  *string `json:"operating_system,omitempty" example:"Linux"`
	OperatingSystemVersion           *string `json:"operating_system_version,omitempty" example:"6.8.0-40-generic"`
	Architecture                     *string `json:"architecture,omitempty" example:"amd64"`
	LastKeepAlive                    string  `json:"last_keep_alive" example:"2023-01-01T12:00:00Z"`
	Deactivated                      bool    `json:"deactivated" example:"false"`
	DeactivatedAt                    *string `json:"deactivated_at,omitempty" example:"2023-01-01T12:00:00Z"`
	StartedAt                        *string `json:"started_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostGatewaySlug            string  `json:"serverhost_gateway_slug" example:"9f1f7f2c9a224bb29f9e0f7e5b2a070a"`
	ServerhostGatewayLastConnectedAt *string `json:"serverhost_gateway_last_connected_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostAccessMode             string  `json:"serverhost_access_mode" example:"MANAGED_GATEWAY"`
	ServerhostCustomURL              *string `json:"serverhost_custom_url,omitempty" example:"https://files.example.com"`
	CreatedAt                        string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt                        string  `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// UpdateServerhostRequest represents the request to update a serverhost
// @Description Request to update a serverhost
type UpdateServerhostRequest struct {
	HostName             string  `json:"host_name" example:"ServerHost-1"`
	MaximumMemory        int32   `json:"maximum_memory" example:"8192"`
	ServerhostAccessMode string  `json:"serverhost_access_mode" example:"MANAGED_GATEWAY"`
	ServerhostCustomURL  *string `json:"serverhost_custom_url,omitempty" example:"https://files.example.com"`
}

// UpdateServerhostResponse represents the response for updating a serverhost
// @Description Response for updating a serverhost
type UpdateServerhostResponse struct {
	ServerhostID                     string  `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID                        string  `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName                         string  `json:"host_name" example:"ServerHost-1"`
	MaximumMemory                    int32   `json:"maximum_memory" example:"8192"`
	TargetedVersion                  *string `json:"targeted_version,omitempty" example:"1.2.3"`
	AutoUpdateTargetedVersion        bool    `json:"auto_update_targeted_version" example:"true"`
	InstalledJavaVersions            []int32 `json:"installed_java_versions" example:"8,17,21"`
	TotalMemoryBytes                 *int64  `json:"total_memory_bytes,omitempty" example:"34359738368"`
	TotalDiskSpaceBytes              *int64  `json:"total_disk_space_bytes,omitempty" example:"1000204886016"`
	AvailableDiskSpaceBytes          *int64  `json:"available_disk_space_bytes,omitempty" example:"750153664512"`
	OperatingSystem                  *string `json:"operating_system,omitempty" example:"Linux"`
	OperatingSystemVersion           *string `json:"operating_system_version,omitempty" example:"6.8.0-40-generic"`
	Architecture                     *string `json:"architecture,omitempty" example:"amd64"`
	LastKeepAlive                    string  `json:"last_keep_alive" example:"2023-01-01T12:00:00Z"`
	Deactivated                      bool    `json:"deactivated" example:"false"`
	DeactivatedAt                    *string `json:"deactivated_at,omitempty" example:"2023-01-01T12:00:00Z"`
	StartedAt                        *string `json:"started_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostGatewaySlug            string  `json:"serverhost_gateway_slug" example:"9f1f7f2c9a224bb29f9e0f7e5b2a070a"`
	ServerhostGatewayLastConnectedAt *string `json:"serverhost_gateway_last_connected_at,omitempty" example:"2023-01-01T12:00:00Z"`
	ServerhostAccessMode             string  `json:"serverhost_access_mode" example:"MANAGED_GATEWAY"`
	ServerhostCustomURL              *string `json:"serverhost_custom_url,omitempty" example:"https://files.example.com"`
	CreatedAt                        string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt                        string  `json:"updated_at" example:"2023-01-01T12:00:00Z"`
	Message                          string  `json:"message" example:"Serverhost updated successfully"`
}

// DeleteServerhostResponse represents the response for deleting a serverhost
// @Description Response for deleting a serverhost
type DeleteServerhostResponse struct {
	ServerhostID string `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	HostName     string `json:"host_name" example:"ServerHost-1"`
	Message      string `json:"message" example:"Serverhost deleted successfully"`
}

// ResolveServerhostGatewayRequest identifies a serverhost gateway by ID or slug.
type ResolveServerhostGatewayRequest struct {
	ServerhostID string `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Slug         string `json:"slug,omitempty" example:"9f1f7f2c9a224bb29f9e0f7e5b2a070a"`
}

// ResolveServerhostGatewayResponse describes a resolved serverhost gateway.
type ResolveServerhostGatewayResponse struct {
	NetworkID    string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerhostID string `json:"serverhost_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Slug         string `json:"slug" example:"9f1f7f2c9a224bb29f9e0f7e5b2a070a"`
	HostName     string `json:"host_name" example:"ServerHost-1"`
}

// ErrorResponse represents a generic error response
// @Description Generic error response
type ErrorResponse struct {
	Error string `json:"error"`
}

// CreateNetworkPasswordRequest represents the request for creating a network password
// @Description Request for creating a network password
type CreateNetworkPasswordRequest struct {
	Name string `json:"name" example:"api-key-1"`
}

// CreateNetworkPasswordResponse represents the response for creating a network password.
// The deprecated secret_id/secret fields carry the same values as password_id/password
// so clients written against the pre-rename API keep working.
// @Description Response for creating a network password
type CreateNetworkPasswordResponse struct {
	PasswordID string `json:"password_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name       string `json:"name" example:"api-key-1"`
	Password   string `json:"password" example:"secretpassword"`

	// Deprecated: use password_id.
	SecretID string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	// Deprecated: use password.
	Secret string `json:"secret" example:"secretpassword"`
}

// NewCreateNetworkPasswordResponse fills both the current and the deprecated
// field spellings from a single set of values.
func NewCreateNetworkPasswordResponse(passwordID, name, password string) CreateNetworkPasswordResponse {
	return CreateNetworkPasswordResponse{
		PasswordID: passwordID,
		Name:       name,
		Password:   password,
		SecretID:   passwordID,
		Secret:     password,
	}
}

// NetworkPasswordSummary represents a password in list responses (no password value)
// @Description Summary of a network password
type NetworkPasswordSummary struct {
	PasswordID string `json:"password_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name       string `json:"name" example:"api-key-1"`
	CreatedAt  string `json:"created_at" example:"2023-01-01T12:00:00Z"`

	// Deprecated: use password_id.
	SecretID string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
}

// NewNetworkPasswordSummary fills both the current and the deprecated field
// spellings from a single set of values.
func NewNetworkPasswordSummary(passwordID, name, createdAt string) NetworkPasswordSummary {
	return NetworkPasswordSummary{
		PasswordID: passwordID,
		Name:       name,
		CreatedAt:  createdAt,
		SecretID:   passwordID,
	}
}

// ListNetworkPasswordsResponse represents the response for listing network passwords.
// The deprecated secrets field carries the same slice as passwords.
// @Description Response for listing network passwords
type ListNetworkPasswordsResponse struct {
	Passwords []NetworkPasswordSummary `json:"passwords"`
	Count     int                      `json:"count" example:"5"`

	// Deprecated: use passwords.
	Secrets []NetworkPasswordSummary `json:"secrets"`
}

// NewListNetworkPasswordsResponse fills both the current and the deprecated
// field spellings from a single slice.
func NewListNetworkPasswordsResponse(passwords []NetworkPasswordSummary) ListNetworkPasswordsResponse {
	return ListNetworkPasswordsResponse{
		Passwords: passwords,
		Count:     len(passwords),
		Secrets:   passwords,
	}
}

// DeleteNetworkPasswordResponse represents the response for deleting a network password.
// The deprecated secret_id field carries the same value as password_id.
// @Description Response for deleting a network password
type DeleteNetworkPasswordResponse struct {
	PasswordID string `json:"password_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Message    string `json:"message" example:"Password deleted successfully"`

	// Deprecated: use password_id.
	SecretID string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
}

// NewDeleteNetworkPasswordResponse fills both the current and the deprecated
// field spellings from a single set of values.
func NewDeleteNetworkPasswordResponse(passwordID, message string) DeleteNetworkPasswordResponse {
	return DeleteNetworkPasswordResponse{
		PasswordID: passwordID,
		Message:    message,
		SecretID:   passwordID,
	}
}

// DeleteNetworkResponse represents the response for deleting a network
// @Description Response for deleting a network and all its resources
type DeleteNetworkResponse struct {
	NetworkID string `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Message   string `json:"message" example:"Network deleted successfully"`
}

// NetworkSummary represents a network in list responses
// @Description Summary of a network
type NetworkSummary struct {
	ID                   string  `json:"id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name                 string  `json:"name" example:"example-network"`
	AssignedControllerID *string `json:"assigned_controller_id,omitempty" example:"controller-1"`
	CreatedAt            string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt            string  `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListNetworksResponse represents the response for listing all networks
// @Description Response for listing all networks
type ListNetworksResponse struct {
	Networks []NetworkSummary `json:"networks"`
	Count    int              `json:"count" example:"5"`
}

// WriteEncryptedSecretRequest represents a client-encrypted network secret.
// The fingerprint identifies the public key used to produce the envelope.
// @Description Request for creating or updating a client-encrypted network secret
type WriteEncryptedSecretRequest struct {
	Key            string `json:"key" binding:"required" example:"DATABASE_PASSWORD"`
	EncryptedValue string `json:"encrypted_value" binding:"required" example:"AYd2K1zr..."`
	KeyFingerprint string `json:"key_fingerprint" binding:"required" example:"3f5a..."`
}

// CreateEncryptedSecretResponse represents the response for creating a client-encrypted network secret.
// @Description Response for creating a client-encrypted network secret
type CreateEncryptedSecretResponse struct {
	SecretID string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key      string `json:"key" example:"DATABASE_PASSWORD"`
	Message  string `json:"message" example:"Secret created successfully"`
}

// UpdateEncryptedSecretResponse represents the response for updating a client-encrypted network secret.
// @Description Response for updating a client-encrypted network secret
type UpdateEncryptedSecretResponse struct {
	SecretID string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key      string `json:"key" example:"DATABASE_PASSWORD"`
	Message  string `json:"message" example:"Secret updated successfully"`
}

// SecretSummary represents a stored network secret in list responses (never contains any value)
// @Description Summary of a stored network secret
type SecretSummary struct {
	SecretID  string `json:"secret_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key       string `json:"key" example:"DATABASE_PASSWORD"`
	CreatedAt string `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt string `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListSecretsResponse represents the response for listing stored network secrets
// @Description Response for listing stored network secrets
type ListSecretsResponse struct {
	Secrets []SecretSummary `json:"secrets"`
	Count   int             `json:"count" example:"3"`
}

// DeleteSecretResponse represents the response for deleting a stored network secret
// @Description Response for deleting a stored network secret
type DeleteSecretResponse struct {
	Key     string `json:"key" example:"DATABASE_PASSWORD"`
	Message string `json:"message" example:"Secret deleted successfully"`
}

// EncryptedSecret represents a stored network secret with its encrypted value.
// Only serverhosts holding the shared private key can decrypt the value.
// @Description Stored network secret with its encrypted value
type EncryptedSecret struct {
	Key            string `json:"key" example:"DATABASE_PASSWORD"`
	EncryptedValue string `json:"encrypted_value" example:"AYd2K1zr..."`
}

// ListEncryptedSecretsResponse represents the response for listing encrypted network secrets
// @Description Response for listing encrypted network secrets
type ListEncryptedSecretsResponse struct {
	Secrets        []EncryptedSecret `json:"secrets"`
	KeyFingerprint string            `json:"key_fingerprint" example:"3f5a..."`
	Count          int               `json:"count" example:"3"`
}

// WriteEnvironmentVariableRequest represents a readable network environment variable.
// A pointer distinguishes an omitted value from a valid empty value.
// @Description Request for creating or updating an environment variable
type WriteEnvironmentVariableRequest struct {
	Key   string  `json:"key" binding:"required" example:"JAVA_TOOL_OPTIONS"`
	Value *string `json:"value" binding:"required" example:"-Xmx2G"`
}

// CreateEnvironmentVariableResponse represents a created environment variable.
// @Description Response for creating an environment variable
type CreateEnvironmentVariableResponse struct {
	EnvironmentVariableID string `json:"environment_variable_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key                   string `json:"key" example:"JAVA_TOOL_OPTIONS"`
	Value                 string `json:"value" example:"-Xmx2G"`
	Message               string `json:"message" example:"Environment variable created successfully"`
}

// UpdateEnvironmentVariableResponse represents an updated environment variable.
// @Description Response for updating an environment variable
type UpdateEnvironmentVariableResponse struct {
	EnvironmentVariableID string `json:"environment_variable_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key                   string `json:"key" example:"JAVA_TOOL_OPTIONS"`
	Value                 string `json:"value" example:"-Xmx2G"`
	Message               string `json:"message" example:"Environment variable updated successfully"`
}

// EnvironmentVariable represents a readable network environment variable.
// @Description Network environment variable decrypted by the controller
type EnvironmentVariable struct {
	EnvironmentVariableID string `json:"environment_variable_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Key                   string `json:"key" example:"JAVA_TOOL_OPTIONS"`
	Value                 string `json:"value" example:"-Xmx2G"`
	CreatedAt             string `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt             string `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListEnvironmentVariablesResponse represents readable environment variables.
// @Description Response for listing environment variables
type ListEnvironmentVariablesResponse struct {
	EnvironmentVariables []EnvironmentVariable `json:"environment_variables"`
	Count                int                   `json:"count" example:"3"`
}

// DeleteEnvironmentVariableResponse represents a deleted environment variable.
// @Description Response for deleting an environment variable
type DeleteEnvironmentVariableResponse struct {
	Key     string `json:"key" example:"JAVA_TOOL_OPTIONS"`
	Message string `json:"message" example:"Environment variable deleted successfully"`
}

// RegisterEncryptionKeyRequest represents the request for registering the network shared public key
// @Description Request for registering the network shared public key
type RegisterEncryptionKeyRequest struct {
	PublicKeyPem string `json:"public_key_pem" example:"-----BEGIN PUBLIC KEY-----..."`
	ServerhostID string `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
}

// RegisterEncryptionKeyResponse represents the response for registering the network shared public key.
// If another serverhost already registered a key, accepted is false and the canonical key is returned.
// @Description Response for registering the network shared public key
type RegisterEncryptionKeyResponse struct {
	Accepted       bool   `json:"accepted" example:"true"`
	PublicKeyPem   string `json:"public_key_pem" example:"-----BEGIN PUBLIC KEY-----..."`
	KeyFingerprint string `json:"key_fingerprint" example:"3f5a..."`
	Message        string `json:"message" example:"Encryption key registered successfully"`
}

// DeleteEncryptionKeyResponse represents the response for deleting the network shared public key
// @Description Response for deleting the network shared public key
type DeleteEncryptionKeyResponse struct {
	KeyFingerprint string `json:"key_fingerprint" example:"3f5a..."`
	Message        string `json:"message" example:"Encryption key deleted successfully"`
}

// EncryptionKeyResponse represents the network shared public key
// @Description Network shared public key
type EncryptionKeyResponse struct {
	PublicKeyPem            string  `json:"public_key_pem" example:"-----BEGIN PUBLIC KEY-----..."`
	KeyFingerprint          string  `json:"key_fingerprint" example:"3f5a..."`
	GeneratedByServerhostID *string `json:"generated_by_serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	CreatedAt               string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
}
