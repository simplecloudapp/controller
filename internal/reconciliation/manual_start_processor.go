package reconciliation

import (
	"context"
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// ManualStartFailure records why a manual start request could not be fulfilled.
type ManualStartFailure struct {
	ID     pgtype.UUID
	Reason string
}

// ManualStartResult contains accepted and rejected manual start requests.
type ManualStartResult struct {
	// Accepted holds one candidate per accepted request, with its ManualStartID set.
	Accepted []allocation.ServerStartCandidate
	Failures []ManualStartFailure
}

// ProcessManualStarts validates pending manual starts and builds allocation candidates. Requests
// that were not handled for longer than manualStartMaxUnhandled fail before allocation sees them.
func ProcessManualStarts(
	networkInfo *util.NetworkInfo,
	existingCandidates []allocation.ServerStartCandidate,
	now time.Time,
) ManualStartResult {
	var result ManualStartResult

	for _, group := range networkInfo.GetGroups() {
		pending := withoutFailedManualStarts(networkInfo.GetManualServerStartsForGroup(group.ID))
		manualStarts, overdue := splitOverdueManualStarts(pending, now)
		result.Failures = append(result.Failures, failAll(overdue, manualStartReasonUnhandled)...)
		if len(manualStarts) == 0 {
			continue
		}

		accepted, failures := processManualStartGroup(networkInfo, existingCandidates, group, manualStarts)
		result.Accepted = append(result.Accepted, accepted...)
		result.Failures = append(result.Failures, failures...)
	}

	return result
}

// withoutFailedManualStarts drops the requests that already failed. Their rows stay until
// cleanup so the start queue can show why they failed, but they must not start a server.
func withoutFailedManualStarts(manualStarts []db.ManualServerStart) []db.ManualServerStart {
	pending := make([]db.ManualServerStart, 0, len(manualStarts))
	for _, manualStart := range manualStarts {
		if manualStart.Status != models.ManualServerStartStatusFailed {
			pending = append(pending, manualStart)
		}
	}
	return pending
}

func processManualStartGroup(
	networkInfo *util.NetworkInfo,
	existingCandidates []allocation.ServerStartCandidate,
	group db.ServerGroup,
	manualStarts []db.ManualServerStart,
) ([]allocation.ServerStartCandidate, []ManualStartFailure) {
	if !group.Active {
		return nil, failAll(manualStarts, "server group is inactive")
	}

	var storedScalingConfig models.ScalingConfig
	if err := json.Unmarshal(group.ScalingConfig, &storedScalingConfig); err != nil {
		return nil, failAll(manualStarts, "invalid scaling config")
	}
	scalingConfig, err := planner.NewReconcileScalingConfig(storedScalingConfig)
	if err != nil {
		return nil, failAll(manualStarts, "invalid scaling config")
	}

	if scalingConfig.Mode == planner.ReconcileScalingModeSlots {
		return nil, failAll(manualStarts, "manual starts are not supported for slots groups")
	}

	hostPreferences := buildHostPreferences(networkInfo.GetHosts(), group.DeploymentConfig)
	reason, unplaceable := findUnplaceableReason(networkInfo.GetHosts(), hostPreferences, group.MaxMemory)
	if unplaceable {
		return nil, failAll(manualStarts, reason)
	}

	servers := networkInfo.GetServersWithMetricsByGroup(group.ID)
	counts := planner.CountServers(servers)
	remainingCapacity := scalingConfig.MaxServers - counts.Total - countAutoscalerCandidatesForGroup(existingCandidates, &group)

	if remainingCapacity <= 0 {
		return nil, failAll(manualStarts, "no capacity: group is at maximum servers")
	}

	fulfilled := min(remainingCapacity, len(manualStarts))
	accepted := make([]allocation.ServerStartCandidate, 0, fulfilled)

	for i := 0; i < fulfilled; i++ {
		candidate := allocation.ServerStartCandidate{
			Priority:        int(group.Priority),
			IsPersistent:    false,
			Group:           &group,
			MaxMemory:       group.MaxMemory,
			HostPreferences: hostPreferences,
			ManualStartID:   manualStarts[i].ID,
		}
		accepted = append(accepted, candidate)
	}

	var failures []ManualStartFailure
	if fulfilled < len(manualStarts) {
		failures = failAll(manualStarts[fulfilled:], "no capacity: group is at maximum servers")
	}

	return accepted, failures
}

// findUnplaceableReason returns why no server host of the network could ever take a server of
// the group as the hosts are configured, active or not. Such a manual start fails at once
// instead of waiting for room that can't come. A network without hosts may still get one, so its
// manual starts wait.
func findUnplaceableReason(hosts []db.Serverhost, hostPreferences []allocation.HostPreference, memory int32) (string, bool) {
	if len(hosts) == 0 {
		return "", false
	}
	if len(hostPreferences) == 0 {
		return "no server host is allowed for this group", true
	}

	allowedHostIDs := make(map[string]bool, len(hostPreferences))
	for _, pref := range hostPreferences {
		allowedHostIDs[pref.HostID] = true
	}
	for _, host := range hosts {
		if allowedHostIDs[host.ID.String()] && host.MaximumMemory >= memory {
			return "", false
		}
	}
	return "no allowed server host has enough memory for this group", true
}

func failAll(starts []db.ManualServerStart, reason string) []ManualStartFailure {
	failures := make([]ManualStartFailure, len(starts))
	for i, s := range starts {
		failures[i] = ManualStartFailure{ID: s.ID, Reason: reason}
	}
	return failures
}

func countAutoscalerCandidatesForGroup(candidates []allocation.ServerStartCandidate, group *db.ServerGroup) int {
	count := 0
	for _, c := range candidates {
		if c.Group != nil && c.Group.ID == group.ID {
			count++
		}
	}
	return count
}

// manualStartMaxWait is how long a manual start may wait for a server host with room. A manual
// start asks for a server now: it may wait for a start slot or for a serverhost that restarts,
// but must not start a server long after it was asked for. The reason texts below name it.
const manualStartMaxWait = 5 * time.Minute

// manualStartMaxUnhandled is the age after which a manual start fails before allocation sees it.
// Ticks run seconds apart, so a request that reaches it was not handled for a while, for example
// because its network's ticks kept failing early. Allocation must not start a server for it.
const manualStartMaxUnhandled = manualStartMaxWait + time.Minute

const (
	manualStartReasonNoRoom             = "gave up after 5 minutes: no server host had room"
	manualStartReasonNoActiveHost       = "gave up after 5 minutes: no allowed server host was active"
	manualStartReasonRegistrationFailed = "gave up after 5 minutes: server registration failed"
	manualStartReasonUnhandled          = "gave up after 6 minutes: the reconciler did not handle it"
)

// manualStartTick is what decideManualStartOutcomes needs to know about one tick.
type manualStartTick struct {
	accepted    []allocation.ServerStartCandidate
	allocations []allocation.ServerAllocation
	// registeredCount is how many allocations were registered. RegisterServers registers them in
	// order and stops at the first error, so those are the first registeredCount ones.
	registeredCount int
	activeHostIDs   map[string]bool
	queuedAt        map[pgtype.UUID]time.Time
	now             time.Time
}

// manualStartOutcomes holds the accepted manual starts of one tick that are settled. The others
// stay pending for the next tick.
type manualStartOutcomes struct {
	fulfilledIDs []pgtype.UUID
	failures     []ManualStartFailure
}

// decideManualStartOutcomes settles each accepted manual start: it is fulfilled when its server was
// registered. Otherwise it waits for a later tick until it is manualStartMaxWait old, and then
// fails with the reason this tick gave it no server.
func decideManualStartOutcomes(tick manualStartTick) manualStartOutcomes {
	allocationIndexByManualStartID := make(map[pgtype.UUID]int, len(tick.allocations))
	for i, serverAllocation := range tick.allocations {
		manualStartID := serverAllocation.Candidate.ManualStartID
		if manualStartID.Valid {
			allocationIndexByManualStartID[manualStartID] = i
		}
	}

	var outcomes manualStartOutcomes
	for _, candidate := range tick.accepted {
		manualStartID := candidate.ManualStartID
		index, allocated := allocationIndexByManualStartID[manualStartID]
		if allocated && index < tick.registeredCount {
			outcomes.fulfilledIDs = append(outcomes.fulfilledIDs, manualStartID)
			continue
		}
		waited := tick.now.Sub(tick.queuedAt[manualStartID])
		if waited < manualStartMaxWait {
			continue
		}
		noAllowedHostActive := !hasActivePreferredHost(candidate, tick.activeHostIDs)
		reason := manualStartFailureReason(allocated, noAllowedHostActive)
		outcomes.failures = append(outcomes.failures, ManualStartFailure{ID: manualStartID, Reason: reason})
	}
	return outcomes
}

func manualStartFailureReason(allocated bool, noAllowedHostActive bool) string {
	switch {
	case allocated:
		return manualStartReasonRegistrationFailed
	case noAllowedHostActive:
		return manualStartReasonNoActiveHost
	default:
		return manualStartReasonNoRoom
	}
}

// manualStartQueueTimes returns when each manual start was queued.
func manualStartQueueTimes(manualStarts []db.ManualServerStart) map[pgtype.UUID]time.Time {
	queuedAt := make(map[pgtype.UUID]time.Time, len(manualStarts))
	for _, manualStart := range manualStarts {
		queuedAt[manualStart.ID] = manualStart.CreatedAt.Time
	}
	return queuedAt
}

func hasActivePreferredHost(candidate allocation.ServerStartCandidate, activeHostIDs map[string]bool) bool {
	for _, pref := range candidate.HostPreferences {
		if activeHostIDs[pref.HostID] {
			return true
		}
	}
	return false
}

// activeHostIDs returns the hosts allocation counted as active in this tick.
func activeHostIDs(allocationResult *allocation.Result) map[string]bool {
	hostIDs := make(map[string]bool, len(allocationResult.Hosts))
	for _, host := range allocationResult.Hosts {
		hostIDs[host.HostID] = true
	}
	return hostIDs
}

// splitOverdueManualStarts separates the requests older than manualStartMaxUnhandled.
func splitOverdueManualStarts(manualStarts []db.ManualServerStart, now time.Time) ([]db.ManualServerStart, []db.ManualServerStart) {
	var current, overdue []db.ManualServerStart
	for _, manualStart := range manualStarts {
		age := now.Sub(manualStart.CreatedAt.Time)
		if age >= manualStartMaxUnhandled {
			overdue = append(overdue, manualStart)
		} else {
			current = append(current, manualStart)
		}
	}
	return current, overdue
}

// ResolveManualStarts deletes the fulfilled requests and persists the failures. It deletes first:
// a fulfilled request left behind would get a second server on a later tick, while a failure
// left unwritten only means the request is tried again.
func ResolveManualStarts(
	ctx context.Context,
	resolver manualStartResolver,
	failures []ManualStartFailure,
	fulfilledIDs []pgtype.UUID,
) error {
	if len(fulfilledIDs) > 0 {
		if err := resolver.DeleteManualServerStartsByIDs(ctx, fulfilledIDs); err != nil {
			return fmt.Errorf("delete fulfilled manual server starts: %w", err)
		}
	}

	return failManualStarts(ctx, resolver, failures)
}

func failManualStarts(ctx context.Context, resolver manualStartResolver, failures []ManualStartFailure) error {
	byReason := make(map[string][]pgtype.UUID)
	for _, f := range failures {
		byReason[f.Reason] = append(byReason[f.Reason], f.ID)
	}
	for reason, ids := range byReason {
		if err := resolver.FailManualServerStartsByIDs(ctx, db.FailManualServerStartsByIDsParams{
			Column1:       ids,
			FailureReason: pgtype.Text{String: reason, Valid: true},
		}); err != nil {
			return fmt.Errorf("fail manual server starts (%s): %w", reason, err)
		}
	}
	return nil
}
