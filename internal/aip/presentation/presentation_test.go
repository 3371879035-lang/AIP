package presentation_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode"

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
	data, err := json.Marshal(view)
	if err != nil || !strings.Contains(string(data), `"stop_reason":"raw internal reason"`) {
		t.Fatalf("technical details lost the authoritative stop reason: %s %v", data, err)
	}
	withoutEvidence, err := presentation.Project(run, outcome.Unverified, nil, nil)
	if err != nil || !withoutEvidence.TechnicalDetailAvailable {
		t.Fatalf("persisted stop reason was not available without tool evidence: %+v %v", withoutEvidence, err)
	}
	visible := strings.Join(append([]string{view.State, view.Summary, view.RequiredNext}, view.Limits...), " ")
	for _, forbidden := range []string{"Host", "Harness", "Candidate", "Checker", "method-work-failed", "raw internal reason"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("view leaked %q: %s", forbidden, visible)
		}
	}
	for _, strength := range []outcome.VerificationStrength{outcome.Unverified, outcome.PartiallyVerified, outcome.Verified} {
		t.Run(string(strength), func(t *testing.T) {
			current := view
			current.Verification = strength
			current.Report = "Work performed before the pause."
			current.Candidate = "retained-candidate"
			current.Limits = []string{"existing assessment limit"}
			current.Conflicts = []string{"existing delivery conflict"}
			diagnosis := outcome.RepairDiagnosis{
				Explanation: "Clarification is needed.", NextStep: "Correct the goal.",
				FailureFingerprint: "same-failure", AttemptIDs: []string{"attempt-1"}, EvidenceIDs: []string{"evidence-1"},
				Metrics: outcome.PatchMetrics{SameFailureCount: 2},
			}
			for _, scope := range []outcome.RepairScope{outcome.RepairNoChange, outcome.RepairStructural, outcome.RepairNonCode, outcome.RepairSemantic, outcome.RepairUnknown} {
				diagnosis.Scope = scope
				paused, err := presentation.ProjectRepairDiagnosis(run, diagnosis, current)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(paused.Summary, diagnosis.Explanation) || paused.RequiredNext != diagnosis.NextStep {
					t.Fatalf("%s: presentation replaced the actual diagnosis with a category template: %+v", scope, paused)
				}
				paused.Summary, paused.RequiredNext = current.Summary, current.RequiredNext
				if !reflect.DeepEqual(paused, current) {
					t.Fatalf("%s: diagnosis replaced existing facts: %+v vs %+v", scope, paused, current)
				}
			}
			diagnosis.Scope = outcome.RepairLocal
			if _, err := presentation.ProjectRepairDiagnosis(run, diagnosis, current); err == nil {
				t.Fatal("local repair was presented as a pause")
			}
			diagnosis.Scope = outcome.RepairSemantic
			diagnosis.Explanation = ""
			if _, err := presentation.ProjectRepairDiagnosis(run, diagnosis, current); err == nil {
				t.Fatal("invalid diagnosis was projected")
			}
		})
	}
}

func TestPublicStatusExplainsVerificationWithoutChangingIt(t *testing.T) {
	g := work.NewGovernor()
	now := time.Unix(100, 0).UTC()
	contract, err := g.NewTaskContractRevision("run-1", 1, work.ContractDraft{Goal: "produce a report", ObservableResults: []string{"the report exists"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := g.CompleteRun(run, "acceptance-1", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for _, strength := range []outcome.VerificationStrength{outcome.Verified, outcome.PartiallyVerified, outcome.Unverified} {
		t.Run(string(strength), func(t *testing.T) {
			before := completed
			view, err := presentation.Project(completed, strength, nil, nil)
			if err != nil || view.State != "completed" || view.Verification != strength || !reflect.DeepEqual(before, completed) {
				t.Fatalf("presentation changed authoritative facts: %+v %v", view, err)
			}
			if !strings.ContainsFunc(view.Summary, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				t.Fatalf("public status did not match the Chinese interface: %s", view.Summary)
			}
			if strength != outcome.Verified && (view.RequiredNext == "" || strings.Contains(view.Summary, "验证通过")) {
				t.Fatalf("incomplete evidence promoted or omitted: %+v", view)
			}
		})
	}
}
