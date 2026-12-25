package web

import (
	"fmt"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// auditTestNetwork returns the test network named name.
func auditTestNetwork(t *testing.T, name string) db.McNetwork {
	t.Helper()
	return db.McNetwork{ID: mustScanUUID(t, auditTestNetworkID), Name: name}
}

func TestNetworkRegistrationAuditDraftsHoldNoPassword(t *testing.T) {
	network := auditTestNetwork(t, "hub-network")
	key := db.McNetworkPassword{
		ID:           mustScanUUID(t, "00000000-0000-0000-0000-0000000000b8"),
		McNetworkID:  network.ID,
		PasswordHash: "registration-sentinel-hash-5a0c",
		Name:         pgtype.Text{String: "default", Valid: true},
	}

	drafts := networkRegistrationAuditDrafts(network, key)

	require.Len(t, drafts, 2)
	require.Equal(t, audit.Action("networks.create"), drafts[0].Action)
	require.Equal(t, audit.Action("networks.create_api_key"), drafts[1].Action)
	requireNoneOf(t, fmt.Sprintf("%#v", drafts), key.PasswordHash)
}
