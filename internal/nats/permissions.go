package nats

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/networkstate"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nats-io/jwt/v2"
)

const (
	inboxSubject  = "_INBOX.>"
	maxJWTUserTTL = 24 * time.Hour
)

type eventSubscriptionPermission struct {
	resource      auth.Resource
	eventResource string
}

type runtimeServerQuerier interface {
	GetServersForNetwork(ctx context.Context, networkID pgtype.UUID) ([]db.Server, error)
}

var eventSubscriptionPermissions = []eventSubscriptionPermission{
	{resource: auth.ResourceBlueprints, eventResource: "blueprint"},
	{resource: auth.ResourceServerGroups, eventResource: "group"},
	{resource: auth.ResourcePersistentServers, eventResource: "persistent-server"},
	{resource: auth.ResourcePlayers, eventResource: "player"},
	{resource: auth.ResourceServers, eventResource: "server"},
}

func configureClaims(
	ctx context.Context,
	claims *jwt.UserClaims,
	networkID string,
	authResult *auth.NetworkCredentialAuthResult,
	serverQuerier runtimeServerQuerier,
) error {
	if authResult == nil || authResult.Method == auth.NetworkCredentialMethodPassword {
		configureFullAccessClaims(claims, networkID)
		return nil
	}

	if authResult.Method == auth.NetworkCredentialMethodJWT {
		maxExpiresAt := time.Now().Add(maxJWTUserTTL).Unix()
		if authResult.JWTExpiresAt < maxExpiresAt {
			claims.Expires = authResult.JWTExpiresAt
		} else {
			// NATS clients reconnect and re-run auth callout with the same upstream
			// JWT, so the cap is transparent to legitimate long-lived tokens while
			// bounding the blast radius of an over-long-lived one.
			claims.Expires = maxExpiresAt
		}
	}

	readableServerIDs, err := resolveReadableRuntimeServerIDs(
		ctx,
		networkID,
		authResult.Claims,
		serverQuerier,
	)
	if err != nil {
		return err
	}

	claims.Permissions = buildJWTNatsPermissions(networkID, authResult.Claims, readableServerIDs...)
	return nil
}

func configureFullAccessClaims(claims *jwt.UserClaims, networkID string) {
	claims.Permissions = jwt.Permissions{
		Pub: jwt.Permission{
			Allow: jwt.StringList{
				fmt.Sprintf("%s.>", networkID),
				inboxSubject,
			},
			// Only the controller publishes the network state's batches and
			// pulses; a false one would make clients hold a wrong copy. NATS
			// lets a deny win over the allow above.
			Deny: jwt.StringList{
				networkstate.BuildCopySubjectsWildcard(networkID),
			},
		},
		Sub: jwt.Permission{
			Allow: jwt.StringList{
				fmt.Sprintf("%s.>", networkID),
				inboxSubject,
			},
		},
	}
}

func buildJWTNatsPermissions(networkID string, claims *auth.Claims, readableServerIDs ...string) jwt.Permissions {
	pubAllow := map[string]struct{}{}
	// No first-party JWT client (dashboard, CLI) makes NATS requests, so none
	// needs the global _INBOX.>. Granting it would let any JWT holder read every
	// network's legacy replies; JWT requesters must use the network inbox prefix.
	subAllow := map[string]struct{}{
		networkID + "._INBOX.>": {},
	}

	checker := auth.NewPermissionChecker()
	if canAccessSetupProgress(networkID, claims, checker) {
		setupSubject := buildSetupProgressSubject(networkID, claims.ID)
		addSubjects(pubAllow, setupSubject)
		addSubjects(subAllow, setupSubject)
	}

	for _, permission := range eventSubscriptionPermissions {
		if checker.HasPermission(claims, networkID, permission.resource, auth.ActionRead, "") {
			addSubjects(
				subAllow,
				fmt.Sprintf("%s.event.%s.>", networkID, permission.eventResource),
			)
		}
	}

	if checker.HasPermission(claims, networkID, auth.ResourceServers, auth.ActionRead, "") {
		addSubjects(subAllow, fmt.Sprintf("%s.server.*.logs", networkID))
	} else {
		for _, serverID := range readableServerIDs {
			addSubjects(subAllow, fmt.Sprintf("%s.server.%s.logs", networkID, serverID))
		}
	}

	if checker.HasPermission(claims, networkID, auth.ResourcePlayers, auth.ActionExecute, "") {
		// Player lifecycle ingress subjects ({network}.player.login, disconnect,
		// switch, settings) are reserved for network-password infrastructure
		// connections. JWT principals only get execute-style player actions.
		addSubjects(pubAllow,
			fmt.Sprintf("%s.player.*.kick", networkID),
			fmt.Sprintf("%s.player.*.connect", networkID),
		)
	}

	serverSubjects := buildServerActionSubjects(networkID, claims, auth.ActionExecute)
	addSubjects(pubAllow, serverSubjects...)

	permissions := jwt.Permissions{
		Pub: jwt.Permission{
			Allow: sortedSubjects(pubAllow),
		},
		Sub: jwt.Permission{
			Allow: sortedSubjects(subAllow),
		},
	}
	if len(permissions.Pub.Allow) == 0 {
		permissions.Pub.Deny = jwt.StringList{">"}
	}

	return permissions
}

func canAccessSetupProgress(
	networkID string,
	claims *auth.Claims,
	checker *auth.PermissionChecker,
) bool {
	if claims == nil || checker == nil || strings.TrimSpace(claims.ID) == "" {
		return false
	}
	return checker.HasPermission(claims, networkID, auth.ResourceServerhosts, auth.ActionWrite, "")
}

func buildSetupProgressSubject(networkID, userID string) string {
	principalHash := sha256.Sum256([]byte(userID))
	return fmt.Sprintf(
		"%s.setup.%s.*.progress",
		networkID,
		hex.EncodeToString(principalHash[:]),
	)
}

func resolveReadableRuntimeServerIDs(
	ctx context.Context,
	networkID string,
	claims *auth.Claims,
	serverQuerier runtimeServerQuerier,
) ([]string, error) {
	checker := auth.NewPermissionChecker()
	if checker.HasPermission(claims, networkID, auth.ResourceServers, auth.ActionRead, "") {
		return nil, nil
	}

	if !hasScopedServerReadPermission(checker, claims, networkID) {
		return nil, nil
	}
	if serverQuerier == nil {
		return nil, fmt.Errorf("runtime server querier is required for scoped log permissions")
	}

	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("parse network ID: %w", err)
	}

	servers, err := serverQuerier.GetServersForNetwork(ctx, networkUUID)
	if err != nil {
		return nil, fmt.Errorf("list runtime servers for NATS permissions: %w", err)
	}

	serverIDs := make([]string, 0, len(servers))
	for _, server := range servers {
		serverID := server.ID.String()
		serverGroupID := ""
		if server.ServerGroupID.Valid {
			serverGroupID = server.ServerGroupID.String()
		}
		persistentServerID := ""
		if server.PersistentServerID.Valid {
			persistentServerID = server.PersistentServerID.String()
		}

		if checker.HasPermission(claims, networkID, auth.ResourceServers, auth.ActionRead, serverID) ||
			checker.HasServerPermission(claims, networkID, auth.ActionRead, serverGroupID, persistentServerID) {
			serverIDs = append(serverIDs, serverID)
		}
	}

	sort.Strings(serverIDs)
	return serverIDs, nil
}

func hasScopedServerReadPermission(
	checker *auth.PermissionChecker,
	claims *auth.Claims,
	networkID string,
) bool {
	for _, resource := range []auth.Resource{
		auth.ResourceServers,
		auth.ResourceServerGroups,
		auth.ResourcePersistentServers,
	} {
		if checker.GetResourceFilter(claims, networkID, resource, auth.ActionRead) != nil {
			return true
		}
	}
	return false
}

func buildServerActionSubjects(
	networkID string,
	claims *auth.Claims,
	action auth.Action,
) []string {
	checker := auth.NewPermissionChecker()
	if checker.HasPermission(claims, networkID, auth.ResourceServers, action, "") {
		return []string{
			fmt.Sprintf("%s.server.*.command", networkID),
			fmt.Sprintf("%s.server.*.stop", networkID),
			// Manual workflow NATS requests target serverhosts, not servers. Only
			// grant that direct subject for users who can execute every server.
			fmt.Sprintf("%s.serverhost.*.workflow.manual", networkID),
		}
	}

	// Direct server NATS subjects only carry the runtime server ID. Server group
	// and persistent server permissions depend on mutable DB membership, so
	// materializing them into a long-lived JWT would go stale until reconnect.
	// HTTP endpoints still enforce inherited permissions against the current DB.
	return nil
}

func addSubjects(subjects map[string]struct{}, values ...string) {
	for _, value := range values {
		subjects[value] = struct{}{}
	}
}

func sortedSubjects(subjects map[string]struct{}) jwt.StringList {
	values := make([]string, 0, len(subjects))
	for subject := range subjects {
		values = append(values, subject)
	}
	sort.Strings(values)
	return jwt.StringList(values)
}
