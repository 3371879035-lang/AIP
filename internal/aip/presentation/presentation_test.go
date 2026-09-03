package presentation_test

import (
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/work"
)

func TestProjectBuildsConciseBlockedViewFromAIPRecords(t *testing.T) {
	governor := work.NewGovernor()
	now := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err = governor.BlockRun(run, "raw internal reason", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}

	view, err := presentation.Project(run, outcome.Unverified, nil, []string{"evidence-1"})
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "blocked" || view.Verification != outcome.Unverified || !view.TechnicalDetailAvailable {
		t.Fatalf("view = %+v", view)
	}
	if view.Summary == "" || view.RequiredNext == "" || len(view.Summary)+len(view.RequiredNext) > 220 {
		t.Fatalf("view is not concise: %+v", view)
	}
	visible := strings.Join(append([]string{view.State, view.Summary, view.RequiredNext}, view.Limits...), " ")
	for _, forbidden := range []string{"Host", "Harness", "Candidate", "Checker", "method-work-failed", "raw internal reason"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("view leaked %q: %s", forbidden, visible)
		}
	}
}
