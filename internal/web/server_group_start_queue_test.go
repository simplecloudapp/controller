package web

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestIsSlotsScalingGroup(t *testing.T) {
	var groupID pgtype.UUID
	if err := groupID.Scan(testUUID1); err != nil {
		t.Fatalf("scan group uuid: %v", err)
	}

	var networkID pgtype.UUID
	if err := networkID.Scan(testUUID2); err != nil {
		t.Fatalf("scan network uuid: %v", err)
	}

	slotsScalingConfig, err := json.Marshal(models.ScalingConfig{ScalingMode: models.ScalingModeSlots})
	if err != nil {
		t.Fatalf("marshal slots scaling config: %v", err)
	}

	serversScalingConfig, err := json.Marshal(models.ScalingConfig{ScalingMode: models.ScalingModeServers})
	if err != nil {
		t.Fatalf("marshal servers scaling config: %v", err)
	}

	slotsGroup := db.ServerGroup{
		ID:            groupID,
		McNetworkID:   networkID,
		Name:          "slots-group",
		Active:        true,
		ScalingConfig: slotsScalingConfig,
		CreatedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		UpdatedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}

	var serversGroupID pgtype.UUID
	if err := serversGroupID.Scan("33333333-3333-3333-3333-333333333333"); err != nil {
		t.Fatalf("scan servers group uuid: %v", err)
	}

	serversGroup := db.ServerGroup{
		ID:            serversGroupID,
		McNetworkID:   networkID,
		Name:          "servers-group",
		Active:        true,
		ScalingConfig: serversScalingConfig,
		CreatedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		UpdatedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}

	if !isSlotsScalingGroup(&slotsGroup) {
		t.Fatal("expected slots group to be detected")
	}
	if isSlotsScalingGroup(&serversGroup) {
		t.Fatal("expected servers group to be allowed")
	}
	if isSlotsScalingGroup(nil) {
		t.Fatal("expected nil group to be treated as non-slots")
	}
}

func TestBuildServerGroupStartQueueResponse(t *testing.T) {
	var networkID pgtype.UUID
	if err := networkID.Scan(testUUID1); err != nil {
		t.Fatalf("scan network uuid: %v", err)
	}

	var proxyGroupID pgtype.UUID
	if err := proxyGroupID.Scan("22222222-2222-2222-2222-222222222222"); err != nil {
		t.Fatalf("scan proxy group uuid: %v", err)
	}

	var lobbyGroupID pgtype.UUID
	if err := lobbyGroupID.Scan("33333333-3333-3333-3333-333333333333"); err != nil {
		t.Fatalf("scan lobby group uuid: %v", err)
	}

	serverGroups := []db.ServerGroup{
		{ID: proxyGroupID, McNetworkID: networkID, Name: "proxy"},
		{ID: lobbyGroupID, McNetworkID: networkID, Name: "lobby"},
	}

	firstStartID := mustUUID(t, "44444444-4444-4444-4444-444444444444")
	secondStartID := mustUUID(t, "55555555-5555-5555-5555-555555555555")
	thirdStartID := mustUUID(t, "66666666-6666-6666-6666-666666666666")

	queuedStarts := []db.ManualServerStart{
		{
			ID:            firstStartID,
			McNetworkID:   networkID,
			ServerGroupID: proxyGroupID,
			CreatedAt:     pgtype.Timestamptz{Time: time.Date(2026, 4, 4, 10, 0, 0, 0, time.UTC), Valid: true},
			Status:        models.ManualServerStartStatusPending,
		},
		{
			ID:            secondStartID,
			McNetworkID:   networkID,
			ServerGroupID: proxyGroupID,
			CreatedAt:     pgtype.Timestamptz{Time: time.Date(2026, 4, 4, 10, 1, 0, 0, time.UTC), Valid: true},
			Status:        models.ManualServerStartStatusFailed,
			FailureReason: pgtype.Text{String: "no capacity: group is at maximum servers", Valid: true},
		},
		{
			ID:            thirdStartID,
			McNetworkID:   networkID,
			ServerGroupID: lobbyGroupID,
			CreatedAt:     pgtype.Timestamptz{Time: time.Date(2026, 4, 4, 10, 2, 0, 0, time.UTC), Valid: true},
			Status:        models.ManualServerStartStatusPending,
		},
	}

	response := buildServerGroupStartQueueResponse(serverGroups, queuedStarts)

	if response.QueuedStarts != 2 {
		t.Fatalf("response.QueuedStarts = %d, want 2", response.QueuedStarts)
	}
	if response.FailedStarts != 1 {
		t.Fatalf("response.FailedStarts = %d, want 1", response.FailedStarts)
	}
	if response.TotalStarts != 3 {
		t.Fatalf("response.TotalStarts = %d, want 3", response.TotalStarts)
	}
	if response.Count != 2 {
		t.Fatalf("response.Count = %d, want 2", response.Count)
	}
	if len(response.Items) != 2 {
		t.Fatalf("len(response.Items) = %d, want 2", len(response.Items))
	}

	if response.Items[0].ServerGroupID != proxyGroupID.String() {
		t.Fatalf("first item group = %s, want proxy group", response.Items[0].ServerGroupID)
	}
	if response.Items[0].QueuedStarts != 1 {
		t.Fatalf("proxy queued_starts = %d, want 1", response.Items[0].QueuedStarts)
	}
	if response.Items[0].FailedStarts != 1 {
		t.Fatalf("proxy failed_starts = %d, want 1", response.Items[0].FailedStarts)
	}
	if response.Items[0].TotalStarts != 2 {
		t.Fatalf("proxy total_starts = %d, want 2", response.Items[0].TotalStarts)
	}
	if len(response.Items[0].Starts) != 2 {
		t.Fatalf("len(proxy starts) = %d, want 2", len(response.Items[0].Starts))
	}
	if response.Items[0].Starts[1].FailureReason == nil || *response.Items[0].Starts[1].FailureReason != "no capacity: group is at maximum servers" {
		t.Fatalf("proxy failed start failure_reason = %v, want no capacity message", response.Items[0].Starts[1].FailureReason)
	}

	if response.Items[1].ServerGroupID != lobbyGroupID.String() {
		t.Fatalf("second item group = %s, want lobby group", response.Items[1].ServerGroupID)
	}
	if response.Items[1].QueuedStarts != 1 {
		t.Fatalf("lobby queued_starts = %d, want 1", response.Items[1].QueuedStarts)
	}
	if response.Items[1].FailedStarts != 0 {
		t.Fatalf("lobby failed_starts = %d, want 0", response.Items[1].FailedStarts)
	}
}

func TestCountQueuedStartsForGroup_IgnoresFailedStarts(t *testing.T) {
	groupID := mustUUID(t, testUUID1)
	otherGroupID := mustUUID(t, testUUID2)

	queuedStarts := []db.ManualServerStart{
		{ServerGroupID: groupID, Status: models.ManualServerStartStatusPending},
		{ServerGroupID: groupID, Status: models.ManualServerStartStatusFailed},
		{ServerGroupID: otherGroupID, Status: models.ManualServerStartStatusPending},
	}

	if got := countQueuedStartsForGroup(queuedStarts, groupID); got != 1 {
		t.Fatalf("countQueuedStartsForGroup() = %d, want 1", got)
	}
}

func mustUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()

	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatalf("scan uuid %q: %v", raw, err)
	}
	return id
}
