package outcome_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

type chain struct {
	contract  work.TaskContractRevision
	run       work.RunRecord
	attempt   work.AttemptRecord
	active    work.AttemptRecord
	candidate work.Candidate
}

func TestWorkerClaimCannotUpgradeFailedHarnessEvidence(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	worker, err := governor.RecordExecutionFact("evidence-worker", current.contract, current.run, current.attempt,
		execution.NewWorkerMessageFact("done and verified"))
	if err != nil {
		t.Fatal(err)
	}
	failure, err := governor.RecordHarnessFinding("evidence-harness", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-required", Condition: "requested behavior", Required: true, Status: outcome.FindingFail,
	})
	if err != nil {
		t.Fatal(err)
	}
	if worker.Source() != outcome.SourceExecution || failure.Source() != outcome.SourceHarness {
		t.Fatal("Evidence source ownership was blurred")
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{worker, failure})
	if err != nil {
		t.Fatal(err)
	}
	if acceptance.Strength() != outcome.Unverified {
		t.Fatalf("Strength = %s, want unverified", acceptance.Strength())
	}
}

func TestLiveEvidenceSurvivesSealButCannotVerifyCandidate(t *testing.T) {
	current := newSucceededChain(t, "run-live")
	governor := outcome.NewGovernor()
	live, err := governor.RecordExecutionFact("observed-before-seal", current.contract, current.run, current.active,
		execution.NewFileChangeFact("result.txt", "@@ -1 +1 @@\n-old\n+new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := outcome.ValidateEvidenceForWork(live, current.contract, current.run, current.attempt); err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-live", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{live})
	if err != nil || acceptance.Strength() != outcome.Unverified {
		t.Fatalf("live observations became verification: %+v %v", acceptance, err)
	}
	unsealedFinding, err := governor.RecordHarnessFinding("premature-verification", current.contract, current.run, current.active,
		outcome.Finding{ID: "check", Condition: "the report exists", Required: true, Status: outcome.FindingPass})
	if err != nil {
		t.Fatal(err)
	}
	if err := outcome.ValidateEvidenceForWork(unsealedFinding, current.contract, current.run, current.attempt); err == nil {
		t.Fatal("unsealed Harness finding became evidence about the final candidate")
	}
	other := newSucceededChain(t, "run-live")
	if err := outcome.ValidateEvidenceForWork(live, other.contract, other.run, other.attempt); err == nil {
		t.Fatal("live observations crossed Run lineages")
	}
}

func TestAcceptanceStrengthFollowsRequiredHarnessFindings(t *testing.T) {
	cases := []struct {
		name             string
		statuses         []outcome.FindingStatus
		want             outcome.VerificationStrength
		blocksCompletion bool
	}{
		{name: "all pass", statuses: []outcome.FindingStatus{outcome.FindingPass, outcome.FindingPass}, want: outcome.Verified},
		{name: "some unavailable", statuses: []outcome.FindingStatus{outcome.FindingPass, outcome.FindingUnavailable}, want: outcome.PartiallyVerified},
		{name: "failure", statuses: []outcome.FindingStatus{outcome.FindingPass, outcome.FindingFail}, want: outcome.Unverified, blocksCompletion: true},
		{name: "no positive evidence", statuses: []outcome.FindingStatus{outcome.FindingUnavailable}, want: outcome.Unverified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			governor := outcome.NewGovernor()
			current := newSucceededChain(t, "run-1")
			evidence := make([]outcome.EvidenceRecord, 0, len(tc.statuses))
			for index, status := range tc.statuses {
				condition := "additional environment check"
				if index == 0 {
					condition = "the report exists"
				}
				record, err := governor.RecordHarnessFinding(
					"evidence-"+string(rune('a'+index)), current.contract, current.run, current.attempt,
					outcome.Finding{ID: "finding-" + string(rune('a'+index)), Condition: condition, Required: true, Status: status},
				)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, evidence)
			if err != nil {
				t.Fatal(err)
			}
			if acceptance.Strength() != tc.want {
				t.Fatalf("Strength = %s, want %s; unmet=%v", acceptance.Strength(), tc.want, acceptance.UnmetConditions())
			}
			if acceptance.BlocksCompletion() != tc.blocksCompletion {
				t.Fatalf("BlocksCompletion = %v, want %v", acceptance.BlocksCompletion(), tc.blocksCompletion)
			}
		})
	}
}

func TestAcceptanceCompletionPolicySurvivesAuthenticatedRestore(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	finding, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "requested behavior", Required: true, Status: outcome.FindingFail,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(acceptance)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreAcceptance(data)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.BlocksCompletion() {
		t.Fatal("restored Acceptance lost its required-failure completion policy")
	}
}

func TestOutcomeRecordsAreAuthenticated(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	record, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "condition", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.RestoreEvidence(data); err != nil {
		t.Fatalf("RestoreEvidence: %v", err)
	}
	data[len(data)/2] ^= 1
	if _, err := governor.RestoreEvidence(data); err == nil {
		t.Fatal("RestoreEvidence accepted modified bytes")
	}
}

func TestAcceptanceAndDeliveryRecordsAreAuthenticated(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	finding, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := governor.OfferCandidate("delivery-1", current.run, current.attempt, current.candidate, acceptance, nil)
	if err != nil {
		t.Fatal(err)
	}

	acceptanceData, err := json.Marshal(acceptance)
	if err != nil {
		t.Fatal(err)
	}
	deliveryData, err := json.Marshal(delivery)
	if err != nil {
		t.Fatal(err)
	}
	acceptanceData[len(acceptanceData)/2] ^= 1
	deliveryData[len(deliveryData)/2] ^= 1
	if _, err := governor.RestoreAcceptance(acceptanceData); err == nil {
		t.Fatal("RestoreAcceptance accepted modified bytes")
	}
	if _, err := governor.RestoreDelivery(deliveryData); err == nil {
		t.Fatal("RestoreDelivery accepted modified bytes")
	}
}

func newSucceededChain(t *testing.T, runID string) chain {
	return newSucceededChainWithDraft(t, runID, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	})
}

func newSucceededChainWithDraft(t *testing.T, runID string, draft work.ContractDraft) chain {
	return newSucceededChainWithInputs(t, runID, draft, nil)
}

func newSucceededChainWithInputs(t testing.TB, runID string, draft work.ContractDraft, inputs []work.InputArtifact, edits ...func(work.Candidate)) chain {
	t.Helper()
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevisionWithInputs(runID, 1, draft, inputs, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidateRoot := t.TempDir()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: "authority-1",
		SourceWorkspace: source, CandidateWorkspaceRoot: candidateRoot, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "result.txt"), []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, edit := range edits {
		edit(candidate)
	}
	finished, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	return chain{contract: contract, run: run, attempt: finished, active: attempt, candidate: candidate}
}
