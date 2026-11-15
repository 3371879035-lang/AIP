package outcome_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func TestPartialObservationsDoNotCreateAnotherTask(t *testing.T) {
	for _, tc := range []struct {
		name    string
		part    outcome.FindingStatus
		want    outcome.VerificationStrength
		blocked bool
	}{
		{"partial uncertainty is not a new obligation", outcome.FindingUnavailable, outcome.Verified, false},
		{"partial support remains evidence", outcome.FindingPass, outcome.Verified, false},
		{"observed counterexample still blocks", outcome.FindingFail, outcome.Unverified, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain := newSucceededChain(t, "one-current-task")
			g := outcome.NewGovernor()
			const task = "Produce the report. Keep source data intact."
			source := outcome.VerifyRequest{UserRequests: []string{task}, TaskRequests: []string{task}}
			var evidence []outcome.EvidenceRecord
			for i, finding := range []outcome.Finding{
				{ID: "whole", Condition: task, Status: outcome.FindingPass},
				{ID: "part", Condition: "Produce the report", Status: tc.part},
			} {
				record, err := g.RecordHarnessFinding(fmt.Sprintf("observation-%d", i), chain.contract, chain.run, chain.attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			result, err := g.Evaluate("acceptance", chain.contract, chain.run, chain.attempt, evidence, source)
			if err != nil || result.Strength() != tc.want || result.BlocksCompletion() != tc.blocked {
				t.Fatalf("observations replaced task ownership: strength=%s blocked=%v unmet=%v err=%v", result.Strength(), result.BlocksCompletion(), result.UnmetConditions(), err)
			}
		})
	}
}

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

func TestAcceptanceWithoutEvidenceRemainsUnverified(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	accepted, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, nil)
	if err != nil || accepted.Strength() != outcome.Unverified || accepted.BlocksCompletion() || len(accepted.EvidenceIDs()) != 0 || len(accepted.UnmetConditions()) == 0 {
		t.Fatalf("missing evidence must be visible, not block an unverified candidate: %+v %v", accepted, err)
	}
	data, err := json.Marshal(accepted)
	if err != nil {
		t.Fatal(err)
	}
	if restored, err := governor.RestoreAcceptance(data); err != nil || restored.Strength() != outcome.Unverified || len(restored.EvidenceIDs()) != 0 {
		t.Fatalf("unverified empty-evidence round trip: %+v %v", restored, err)
	}
}

func TestAcceptanceUsesUserTaskSource(t *testing.T) {
	const source = "Enable export. Preserve other values; choose the formatting."
	const part = "Enable export."
	const boundary = "Preserve other values"
	const invented = "keep the original indentation"
	pass := func(id, condition string) outcome.Finding {
		return outcome.Finding{ID: id, Condition: condition, Status: outcome.FindingPass}
	}
	cases := []struct {
		name     string
		findings []outcome.Finding
		want     outcome.VerificationStrength
		blocked  bool
	}{
		{"worker only", nil, outcome.Unverified, false},
		{"unrequested check is not coverage", []outcome.Finding{pass("extra", invented)}, outcome.Unverified, false},
		{"part is not the whole task", []outcome.Finding{pass("part", part)}, outcome.PartiallyVerified, false},
		{"source is covered", []outcome.Finding{pass("source", source)}, outcome.Verified, false},
		{"generated failure cannot create policy", []outcome.Finding{pass("source", source), {ID: "extra", Condition: invented, Status: outcome.FindingFail, Required: true}}, outcome.Verified, false},
		{"user boundary cannot be made optional", []outcome.Finding{pass("source", source), {ID: "boundary", Condition: boundary, Status: outcome.FindingFail}}, outcome.Unverified, true},
		{"missing source evidence stays visible", []outcome.Finding{pass("part", part), {ID: "source", Condition: source, Status: outcome.FindingUnavailable}}, outcome.PartiallyVerified, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current := newSucceededChainWithDraft(t, "run", work.ContractDraft{Goal: "enable export", ObservableResults: []string{invented}})
			owner := outcome.NewGovernor()
			worker, err := owner.RecordExecutionFact("worker", current.contract, current.run, current.attempt, execution.NewWorkerMessageFact("done"))
			if err != nil {
				t.Fatal(err)
			}
			evidence := []outcome.EvidenceRecord{worker}
			for index, finding := range tc.findings {
				record, err := owner.RecordHarnessFinding(fmt.Sprintf("finding-%d", index), current.contract, current.run, current.attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			accepted, err := owner.Evaluate("acceptance", current.contract, current.run, current.attempt, evidence, outcome.VerifyRequest{UserRequests: []string{source}})
			if err != nil || accepted.Strength() != tc.want || accepted.BlocksCompletion() != tc.blocked {
				t.Fatalf("strength=%s blocked=%v unmet=%v error=%v", accepted.Strength(), accepted.BlocksCompletion(), accepted.UnmetConditions(), err)
			}
			if _, err := owner.Evaluate("missing-source", current.contract, current.run, current.attempt, evidence, outcome.VerifyRequest{UserRequests: []string{}}); err == nil {
				t.Fatal("missing source fell back to the generated draft")
			}
		})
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

func TestAcceptanceDistinguishesCurrentTaskFromHistoricalContext(t *testing.T) {
	const earlier = "Preserve source records. Explain the proposal without executing it in this turn."
	const boundary = "Preserve source records."
	const phase = "Explain the proposal without executing it in this turn."
	const current = "Now implement the report as agreed."
	cases := []struct {
		name    string
		extra   outcome.Finding
		want    outcome.VerificationStrength
		blocked bool
	}{
		{"historical uncertainty is not a current obligation", outcome.Finding{ID: "phase", Condition: phase, Status: outcome.FindingUnavailable, Required: true}, outcome.Verified, false},
		{"historical boundary failure still blocks", outcome.Finding{ID: "boundary", Condition: boundary, Status: outcome.FindingFail}, outcome.Unverified, true},
		{"current uncertainty remains visible", outcome.Finding{ID: "current", Condition: current, Status: outcome.FindingUnavailable}, outcome.Unverified, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := newSucceededChain(t, "timeline")
			g := outcome.NewGovernor()
			var evidence []outcome.EvidenceRecord
			for i, finding := range []outcome.Finding{{ID: "task", Condition: current, Status: outcome.FindingPass}, tc.extra} {
				record, err := g.RecordHarnessFinding(fmt.Sprintf("fact-%d", i), chain.contract, chain.run, chain.attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			source := outcome.VerifyRequest{UserRequests: []string{earlier, current}, TaskRequests: []string{current}}
			got, err := g.Evaluate("acceptance", chain.contract, chain.run, chain.attempt, evidence, source)
			if err != nil || got.Strength() != tc.want || got.BlocksCompletion() != tc.blocked {
				t.Fatalf("strength=%s blocked=%v unmet=%v error=%v", got.Strength(), got.BlocksCompletion(), got.UnmetConditions(), err)
			}
			for _, limit := range got.UnmetConditions() {
				if strings.Contains(limit, phase) {
					t.Fatalf("historical phase leaked into current limits: %q", limit)
				}
			}
		})
	}
}
