package outcome_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func TestApplicationValidatesSealedTreesBeforePlanningOrResuming(t *testing.T) {
	for _, stage := range []string{"initial", "planned", "empty-plan"} {
		for _, target := range []string{"candidate", "baseline"} {
			t.Run(stage+"/"+target, func(t *testing.T) {
				current := succeededApplyChain(t, "run-validation", t.TempDir(), func(source string) {
					writeApplyFile(t, source, "untouched", "original")
					writeApplyFile(t, source, "result", "before")
				}, func(candidate string) {
					if stage != "empty-plan" {
						writeApplyFile(t, candidate, "result", "after")
					}
				})
				governor, delivery, grant := applyInputs(t, current)
				if stage != "initial" {
					changes, err := work.CandidateChanges(current.run, current.attempt, current.candidate)
					if err != nil {
						t.Fatal(err)
					}
					delivery, err = governor.PlanApplication(delivery, changes)
					if err != nil {
						t.Fatal(err)
					}
				}
				journal := &memoryDeliveryJournal{}
				stateRoot := t.TempDir()
				manager, err := outcome.NewApplyManager(stateRoot, journal)
				if err != nil {
					t.Fatal(err)
				}
				root := current.candidate.WorkspacePath()
				if target == "baseline" {
					root = current.candidate.BaselinePath()
				}
				writeApplyFile(t, root, "untouched", "modified")
				_, err = manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
				if err == nil || journal.calls != 0 {
					t.Fatalf("invalid tree reached application journal: err=%v calls=%d", err, journal.calls)
				}
				assertApplyFile(t, current.candidate.SourcePath(), "untouched", "original")
				assertApplyFile(t, current.candidate.SourcePath(), "result", "before")
				entries, err := os.ReadDir(filepath.Join(stateRoot, "delivery-backups"))
				if err != nil || len(entries) != 0 {
					t.Fatalf("invalid tree started backup: %v %v", entries, err)
				}
				writeApplyFile(t, root, "untouched", "original")
				result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
				if err != nil || result.Status() != outcome.Delivered {
					t.Fatalf("restoring original bytes could not resume same delivery: %v %v", result.Status(), err)
				}
				if result.ID() != delivery.ID() {
					t.Fatal("resume replaced the delivery identity")
				}
				want := "after"
				if stage == "empty-plan" {
					want = "before"
				}
				assertApplyFile(t, current.candidate.SourcePath(), "result", want)
				assertApplyFile(t, current.candidate.SourcePath(), "untouched", "original")
			})
		}
	}
}
