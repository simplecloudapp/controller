//go:build integration && smoke

package smoke

import (
	"context"
	"testing"

	"controller-v2/internal/testsupport"
)

func waitForLeader(
	t testing.TB,
	ctx context.Context,
	database testsupport.DBTX,
	candidates ...string,
) (string, int32) {
	t.Helper()
	allowed := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		allowed[candidate] = struct{}{}
	}
	var leaderID string
	var transitions int32
	err := await(ctx, "wait for exactly one persisted leader", func() (bool, error) {
		err := database.QueryRow(
			ctx,
			"SELECT leader_id, leader_transitions FROM leader_election WHERE id = 1",
		).Scan(&leaderID, &transitions)
		_, ok := allowed[leaderID]
		return ok, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return leaderID, transitions
}

func identifyLeaderProcesses(
	t testing.TB,
	leaderID string,
	first *controllerProcess,
	second *controllerProcess,
) (*controllerProcess, *controllerProcess) {
	t.Helper()
	switch leaderID {
	case first.id:
		return first, second
	case second.id:
		return second, first
	default:
		t.Fatalf("persisted leader = %q; want %q or %q", leaderID, first.id, second.id)
		return nil, nil
	}
}

func assertOnlyProcessAssigned(
	t testing.TB,
	ctx context.Context,
	leader *controllerProcess,
	follower *controllerProcess,
	networkID string,
) {
	t.Helper()
	if err := leader.waitForLogCount(
		ctx, 1, `"msg":"network_assignment"`, `"network_id":"`+networkID+`"`,
	); err != nil {
		t.Fatal(err)
	}
	if got := follower.logCount(
		`"msg":"network_assignment"`, `"network_id":"`+networkID+`"`,
	); got != 0 {
		t.Errorf("follower performed %d leader-only assignment(s); want 0", got)
	}
	if got := leader.logCount(
		`"msg":"network_assignment"`, `"network_id":"`+networkID+`"`,
	); got != 1 {
		t.Errorf("leader performed %d assignment(s); want exactly 1", got)
	}
}

func waitForFurtherLeaderWork(
	t testing.TB,
	ctx context.Context,
	process *controllerProcess,
	opportunities int,
) {
	t.Helper()
	initialTicks := process.logCount(`"msg":"leader_tick"`, `"outcome":"success"`)
	if err := process.waitForLogCount(
		ctx,
		initialTicks+opportunities,
		`"msg":"leader_tick"`,
		`"outcome":"success"`,
	); err != nil {
		t.Fatal(err)
	}
}

func waitForSpecificLeader(
	t testing.TB,
	ctx context.Context,
	database testsupport.DBTX,
	wantLeader string,
	wantTransitions int32,
) {
	t.Helper()
	var leaderID string
	var transitions int32
	err := await(ctx, "wait for follower leadership", func() (bool, error) {
		err := database.QueryRow(
			ctx,
			"SELECT leader_id, leader_transitions FROM leader_election WHERE id = 1",
		).Scan(&leaderID, &transitions)
		return leaderID == wantLeader && transitions == wantTransitions, err
	})
	if err != nil {
		t.Fatalf(
			"leader state = %s/%d; want %s/%d: %v",
			leaderID, transitions, wantLeader, wantTransitions, err,
		)
	}
}
