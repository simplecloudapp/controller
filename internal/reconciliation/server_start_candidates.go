package reconciliation

import "controller-v2/internal/allocation"

func serverStartCandidatePointers(candidates []allocation.ServerStartCandidate) []*allocation.ServerStartCandidate {
	if len(candidates) == 0 {
		return nil
	}

	pointers := make([]*allocation.ServerStartCandidate, 0, len(candidates))
	for i := range candidates {
		pointers = append(pointers, &candidates[i])
	}

	return pointers
}
