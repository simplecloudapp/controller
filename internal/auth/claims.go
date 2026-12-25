package auth

// Claims contains the identity and network memberships asserted by an access token.
type Claims struct {
	ID            string         `json:"id"`
	Email         string         `json:"email"`
	Name          string         `json:"name"`
	Role          string         `json:"role"`
	Organizations []Organization `json:"organizations"`
	ExpiresAt     int64          `json:"-"`
}

// Organization describes a user's role and permissions within a network organization.
type Organization struct {
	OrganizationID string       `json:"organizationId"`
	Role           string       `json:"role"`
	NetworkID      string       `json:"networkId"`
	Permissions    []Permission `json:"permissions,omitempty"`
}
