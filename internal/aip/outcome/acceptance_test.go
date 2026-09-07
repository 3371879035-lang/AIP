package outcome_test

import (
	"fmt"
	"testing"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func TestAcceptanceRejectsEvidenceFromAnotherRunLineage(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	foreign := newSucceededChain(t, "run-1")
	record, err := governor.RecordHarnessFinding("evidence-1", foreign.contract, foreign.run, foreign.attempt, outcome.Finding{
		ID: "finding-1", Condition: "condition", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{record}); err == nil {
		t.Fatal("Acceptance consumed Evidence from another Run lineage")
	}
}

func TestAcceptanceCoversConfirmedContract(t *testing.T) {
	const result = "the report exists"
	const constraint = "the original records are unchanged"
	const nonGoal = "do not publish the report"
	pass := func(id, condition string) outcome.Finding {
		return outcome.Finding{ID: id, Condition: condition, Status: outcome.FindingPass, Required: true}
	}
	cases := []struct {
		name      string
		findings  []outcome.Finding
		want      outcome.VerificationStrength
		blocked   bool
		wantError bool
	}{
		{name: "worker assertion only", want: outcome.Unverified},
		{name: "unrelated passing check", findings: []outcome.Finding{pass("compile", "process exits successfully")}, want: outcome.Unverified},
		{name: "omitted boundaries", findings: []outcome.Finding{pass("result", result)}, want: outcome.PartiallyVerified},
		{name: "omitted result", findings: []outcome.Finding{pass("boundary", constraint), pass("non-goal", nonGoal)}, want: outcome.PartiallyVerified},
		{name: "all covered", findings: []outcome.Finding{pass("result", result), pass("boundary", constraint), pass("non-goal", nonGoal)}, want: outcome.Verified},
		{name: "reporter cannot make failure optional", findings: []outcome.Finding{
			pass("result", result), pass("non-goal", nonGoal),
			{ID: "boundary", Condition: constraint, Status: outcome.FindingFail, Required: false},
		}, want: outcome.Unverified, blocked: true},
		{name: "conflicting checks do not cancel failure", findings: []outcome.Finding{
			pass("result", result), pass("boundary", constraint), pass("non-goal", nonGoal),
			{ID: "contradiction", Condition: result, Status: outcome.FindingFail},
		}, want: outcome.Unverified, blocked: true},
		{name: "unavailable cannot be hidden by pass", findings: []outcome.Finding{
			pass("result", result), pass("boundary", constraint), pass("non-goal", nonGoal),
			{ID: "incomplete", Condition: result, Status: outcome.FindingUnavailable},
		}, want: outcome.PartiallyVerified},
		{name: "duplicate finding identity", findings: []outcome.Finding{pass("same", result), pass("same", constraint)}, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current := newSucceededChainWithDraft(t, "run-1", work.ContractDraft{
				Goal: "produce a private report", ObservableResults: []string{result},
				Constraints: []string{constraint}, NonGoals: []string{nonGoal},
			})
			owner := outcome.NewGovernor()
			worker, err := owner.RecordExecutionFact("worker", current.contract, current.run, current.attempt, execution.NewWorkerMessageFact("done"))
			if err != nil {
				t.Fatal(err)
			}
			evidence := []outcome.EvidenceRecord{worker}
			for i, finding := range tc.findings {
				record, err := owner.RecordHarnessFinding(fmt.Sprintf("finding-%d", i), current.contract, current.run, current.attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			acceptance, err := owner.Evaluate("acceptance", current.contract, current.run, current.attempt, evidence)
			if tc.wantError {
				if err == nil {
					t.Fatal("duplicate finding identity accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if acceptance.Strength() != tc.want || acceptance.BlocksCompletion() != tc.blocked {
				t.Fatalf("strength=%s blocked=%v unmet=%v; want %s blocked=%v", acceptance.Strength(), acceptance.BlocksCompletion(), acceptance.UnmetConditions(), tc.want, tc.blocked)
			}
		})
	}
}

func TestAcceptanceRequiresHarnessEvidence(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	if _, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, nil); err == nil {
		t.Fatal("Acceptance accepted an empty Evidence set")
	}
}

func TestAcceptanceAdditionalSafeguardsAreOrderIndependent(t *testing.T) {
	for _, status := range []outcome.FindingStatus{outcome.FindingFail, outcome.FindingUnavailable} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reversed=%v", status, reverse), func(t *testing.T) {
				current := newSucceededChain(t, "run-1")
				owner := outcome.NewGovernor()
				checks := []outcome.Finding{
					{ID: "optional", Condition: "additional safeguard", Status: status},
					{ID: "required", Condition: "additional safeguard", Status: outcome.FindingPass, Required: true},
				}
				if reverse {
					checks[0], checks[1] = checks[1], checks[0]
				}
				checks = append(checks, outcome.Finding{ID: "report", Condition: "the report exists", Status: outcome.FindingPass, Required: true})
				var evidence []outcome.EvidenceRecord
				for i, check := range checks {
					record, err := owner.RecordHarnessFinding(fmt.Sprintf("evidence-%d", i), current.contract, current.run, current.attempt, check)
					if err != nil {
						t.Fatal(err)
					}
					evidence = append(evidence, record)
				}
				accepted, err := owner.Evaluate("acceptance", current.contract, current.run, current.attempt, evidence)
				if err != nil {
					t.Fatal(err)
				}
				want, blocked := outcome.Unverified, true
				if status == outcome.FindingUnavailable {
					want, blocked = outcome.PartiallyVerified, false
				}
				if accepted.Strength() != want || accepted.BlocksCompletion() != blocked {
					t.Fatalf("strength=%s blocked=%v; want %s blocked=%v", accepted.Strength(), accepted.BlocksCompletion(), want, blocked)
				}
			})
		}
	}
}
