// Package web provides the HTTP server and API handlers for the SimpleCloud Controller.
package web

// @title SimpleCloud Controller API
// @version 1.0
// @description Manage Minecraft networks, server groups, persistent servers, players, and plugins. Authenticate with Authorization: Bearer <JWT> or X-Network-Credential: <network password or JWT>. Bearer authentication takes precedence when both headers are supplied. Network-scoped operations also require X-Network-ID. JWT permissions and network membership restrict access; network passwords grant full access to their network, except that they cannot read the audit log. Registration requires an existing credential; password authentication also requires its existing network ID. The admin endpoint requires an admin JWT. Credential verification accepts credentials in the request body without authentication headers.

// @contact.name SimpleCloud support
// @contact.url https://discord.simplecloud.app

// @accept json
// @produce json
// @host https://controller.simplecloud.app
// @BasePath /
// @schemes https

// @securityDefinitions.bearerauth BearerAuth
// @description JWT sent in Authorization: Bearer <token>. Access depends on the token's network membership and permissions. The admin endpoint requires admin claims.

// @securityDefinitions.apikey NetworkCredential
// @in header
// @name X-Network-Credential
// @description Network password or signed JWT. Password authentication also requires X-Network-ID and grants full access to that network, except the audit log. JWT permissions still apply.

// @securityDefinitions.apikey NetworkJWT
// @in header
// @name X-Network-Credential
// @description Signed JWT with admin claims. Network passwords cannot authorize admin operations.
