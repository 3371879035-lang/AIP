package work

import (
	"strings"
	"testing"
	"time"
)

func TestRunSuccessorPreservesOrderedLinks(t *testing.T) {
	for _, field := range []struct {
		name string
		set  func(*RunRecord, []string)
	}{
		{"attempts", func(r *RunRecord, ids []string) { r.attemptIDs = ids }},
		{"checkpoints", func(r *RunRecord, ids []string) { r.checkpointIDs = ids }},
		{"deliveries", func(r *RunRecord, ids []string) { r.deliveryRecordIDs = ids }},
	} {
		for _, tc := range []struct {
			name string
			ids  []string
			ok   bool
		}{
			{"unchanged", []string{"first", "second"}, true},
			{"reordered", []string{"second", "first"}, false},
			{"replaced", []string{"first", "other"}, false},
			{"removed", []string{"first"}, false},
			{"appended", []string{"first", "second", "third"}, field.name == "deliveries"},
		} {
			t.Run(field.name+"/"+tc.name, func(t *testing.T) {
				g := NewGovernor()
				previous := RunRecord{owner: g.identity, id: "run", lineageID: "lineage",
					contractRevisionID: "contract", contractIdentity: "sha256:" + strings.Repeat("a", 64),
					authorityGrantID: "grant", attemptIDs: []string{"attempt-0001"}, candidateWorkspaceRoot: t.TempDir(),
					createdAt: time.Unix(100, 0), updatedAt: time.Unix(100, 0), version: 1, status: RunRunning}
				field.set(&previous, []string{"first", "second"})
				next, err := g.BlockRun(previous, "waiting", time.Unix(101, 0))
				if err != nil {
					t.Fatal(err)
				}
				field.set(&next, tc.ids)
				if err := ValidateRunSuccessor(previous, next); (err == nil) != tc.ok {
					t.Fatalf("successor accepted=%v, want %v: %v", err == nil, tc.ok, err)
				}
			})
		}
	}
}
