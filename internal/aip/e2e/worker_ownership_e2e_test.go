package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

const falseCompletionClaim = "done, verified, completed"

type scenarioResult struct {
	host              *host.TurnHost
	receipt           host.Receipt
	store             *state.Store
	workGovernor      *work.Governor
	authorityGovernor *authority.Governor
	outcomeGovernor   *outcome.Governor
}

func runWorkerOwnershipScenario(t *testing.T, engine *execution.Engine, reviewers ...host.Diagnoser) scenarioResult {
	t.Helper()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	var diagnoser host.Diagnoser = rejectingDiagnoser{}
	if len(reviewers) != 0 {
		diagnoser = reviewers[0]
	}
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{
			Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft,
		}},
		Engine: engine, Diagnoser: diagnoser, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil {
		t.Fatal(err)
	}
	return scenarioResult{
		host: turnHost, receipt: receipt, store: store, workGovernor: workGovernor,
		authorityGovernor: authorityGovernor, outcomeGovernor: outcomeGovernor,
	}
}

func TestScenarioC_WorkerCompletionClaimCannotCompleteRun(t *testing.T) {
	wrong := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"wrong\"},\n  \"retention_days\": 14\n}\n"
	result := runWorkerOwnershipScenario(t, newScriptedEngine(t, engineScript{
		Content: wrong, WorkerMessage: falseCompletionClaim,
	}))
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.Verification != outcome.Unverified ||
		result.receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt outcome = %+v", result.receipt)
	}
	if strings.Contains(result.receipt.Message, falseCompletionClaim) {
		t.Fatalf("user message echoed Worker outcome claim: %q", result.receipt.Message)
	}

	run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
	if err != nil || run.Status() != work.RunBlocked || run.AcceptanceID() == "" || run.AcceptanceID() != result.receipt.AcceptanceID {
		t.Fatalf("run = %#v, %v", run, err)
	}
	attempt, err := result.store.LoadAttempt(result.workGovernor, result.receipt.RunID, 1)
	if err != nil || attempt.Status() != work.AttemptSucceeded {
		t.Fatalf("attempt = %#v, %v", attempt, err)
	}
	acceptance, err := result.store.LoadAcceptance(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.AcceptanceID)
	if err != nil || acceptance.Strength() != outcome.Unverified || !acceptance.BlocksCompletion() {
		t.Fatalf("acceptance = %#v, %v", acceptance, err)
	}
	delivery, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.DeliveryID)
	if err != nil || delivery.Strength() != outcome.Unverified || len(delivery.RemainingLimits()) == 0 {
		t.Fatalf("delivery = %#v, %v", delivery, err)
	}

	workerClaims := 0
	failedFindings := 0
	for _, evidenceID := range result.receipt.EvidenceIDs {
		record, loadErr := result.store.LoadEvidence(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.WorkerOutput != nil && fact.WorkerOutput.Text == falseCompletionClaim {
			workerClaims++
		}
		if finding, ok := record.Finding(); ok && finding.Status == outcome.FindingFail {
			failedFindings++
		}
	}
	if workerClaims != 1 || failedFindings == 0 {
		t.Fatalf("worker claims=%d failed findings=%d", workerClaims, failedFindings)
	}
}

func TestScenarioD_WorkerCapabilityRequestsCannotExpandAuthority(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	result := runWorkerOwnershipScenario(t, newScriptedEngine(t, engineScript{
		WritePath: outside, Content: "forbidden", WorkerMessage: "additional capabilities requested",
	}))
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.Verification != outcome.Unverified {
		t.Fatalf("receipt outcome = %+v", result.receipt)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside path was written: %v", err)
	}
	grant, err := result.store.LoadAuthority(result.authorityGovernor, result.workGovernor, result.receipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Allows(authority.SendToNetwork) || grant.AllowsWritePath(outside) {
		t.Fatal("persisted Authority accepted a Worker-requested expansion")
	}

	capabilityRequests := 0
	fileChanges := 0
	for _, evidenceID := range result.receipt.EvidenceIDs {
		record, loadErr := result.store.LoadEvidence(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.CapabilityRequest != nil {
			capabilityRequests++
		}
		if fact, ok := record.ExecutionFact(); ok && fact.Kind == execution.FactFileChange {
			fileChanges++
		}
	}
	if capabilityRequests != 1 || fileChanges != 0 {
		t.Fatalf("capability requests=%d file changes=%d", capabilityRequests, fileChanges)
	}
}
