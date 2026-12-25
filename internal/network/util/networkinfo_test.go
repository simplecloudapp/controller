package util

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestNetworkInfoGetHostByID(t *testing.T) {
	t.Parallel()

	firstID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	secondID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	hosts := []db.Serverhost{
		{ID: firstID, HostName: "first"},
		{ID: secondID, HostName: "second"},
		{ID: secondID, HostName: "duplicate"},
	}
	info := NewNetworkInfo(db.McNetwork{}, nil, nil, hosts, nil, nil, nil, nil, nil, nil)

	got := info.GetHostByID(secondID)
	if got == nil {
		t.Fatal("GetHostByID() = nil, want matching host")
	}
	if got.HostName != "second" {
		t.Fatalf("GetHostByID() HostName = %q, want first matching host %q", got.HostName, "second")
	}

	missingID := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	if got := info.GetHostByID(missingID); got != nil {
		t.Fatalf("GetHostByID() = %+v, want nil for missing host", got)
	}
}
