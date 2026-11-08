package outcome

import "testing"

func TestDeliverySuccessorPreservesOrderedLimits(t *testing.T) {
	for _, tc := range []struct {
		name         string
		before, next []string
		ok           bool
	}{
		{"unchanged", []string{"one", "two"}, []string{"one", "two"}, true},
		{"reordered", []string{"one", "two"}, []string{"two", "one"}, false},
		{"replaced", []string{"one", "two"}, []string{"one", "other"}, false},
		{"removed", []string{"one", "two"}, []string{"one"}, false},
		{"appended", []string{"one"}, []string{"one", "two"}, false},
		{"nil to empty", nil, []string{}, true},
		{"empty to nil", []string{}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGovernor()
			previous := DeliveryRecord{owner: g.owner, id: "delivery", runID: "run", runLineageID: "lineage",
				attemptID: "attempt", acceptanceID: "acceptance", candidateID: "candidate",
				candidatePath: t.TempDir(), candidateHash: "hash", destinationPath: t.TempDir(),
				strength: Verified, remainingLimits: tc.before, applicationPlanned: true,
				status: DeliveryCandidate, version: 1}
			next := previous
			next.version, next.status, next.predecessorTag = 2, Delivered, previous.authenticationTag()
			next.remainingLimits = tc.next
			if err := ValidateDeliverySuccessor(previous, next); (err == nil) != tc.ok {
				t.Fatalf("successor accepted=%v, want %v: %v", err == nil, tc.ok, err)
			}
		})
	}
}
