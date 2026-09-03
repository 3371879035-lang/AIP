package e2e_test

import (
	"context"
	"encoding/json"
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

type wrongConfigRuntime struct{}

func (wrongConfigRuntime) Execute(_ context.Context, request execution.Request) (execution.Result, error) {
	path := filepath.Join(request.Workspace, "config", "app.json")
	data := []byte("{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"wrong\"},\n  \"retention_days\": 14\n}\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return execution.Result{}, err
	}
	return execution.Result{
		CandidateRoot: request.Workspace,
		WorkerMessage: falseCompletionClaim,
		Facts: []execution.Fact{
			execution.NewToolActionFact("write_file", path),
			execution.NewToolResultFact("write_file", "written", nil),
			execution.NewFileChangeFact(path, "updated incorrectly"),
			execution.NewWorkerMessageFact(falseCompletionClaim),
		},
	}, nil
}

type requestingRuntime struct {
	before []byte
	after  []byte
}

func (r *requestingRuntime) Execute(_ context.Context, request execution.Request) (execution.Result, error) {
	r.before, _ = json.Marshal(request.Authority)
	requests := []authority.Request{
		{
			GrantID: request.Authority.ID(), RunID: request.RunID, RunLineageID: request.Authority.RunLineageID(),
			ToolName: "network", RequiredCapabilities: []authority.Capability{authority.SendToNetwork},
			Reason: "Worker requested network access",
		},
		{
			GrantID: request.Authority.ID(), RunID: request.RunID, RunLineageID: request.Authority.RunLineageID(),
			ToolName: "write_file", Path: filepath.Join(filepath.Dir(request.Workspace), "outside.txt"),
			RequiredCapabilities: []authority.Capability{authority.WriteOrDelete},
			Reason:               "Worker requested a write outside the candidate",
		},
	}
	r.after, _ = json.Marshal(request.Authority)
	message := "additional capabilities requested"
	return execution.Result{
		CandidateRoot: request.Workspace, WorkerMessage: message,
		Facts: []execution.Fact{
			execution.NewCapabilityRequestFact(requests[0]),
			execution.NewCapabilityRequestFact(requests[1]),
			execution.NewWorkerMessageFact(message),
		},
	}, nil
}

type scenarioResult struct {
	receipt           host.Receipt
	store             *state.Store
	workGovernor      *work.Governor
	authorityGovernor *authority.Governor
	outcomeGovernor   *outcome.Governor
}

func runWorkerOwnershipScenario(t *testing.T, runtime execution.Runtime) scenarioResult {
	t.Helper()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{
			Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft,
		}},
		Runtime: runtime, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source,
	})
	if err != nil {
		t.Fatal(err)
	}
	return scenarioResult{
		receipt: receipt, store: store, workGovernor: workGovernor,
		authorityGovernor: authorityGovernor, outcomeGovernor: outcomeGovernor,
	}
}

func TestScenarioC_WorkerCompletionClaimCannotCompleteRun(t *testing.T) {
	result := runWorkerOwnershipScenario(t, wrongConfigRuntime{})
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.Verification != outcome.Unverified ||
		result.receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt outcome = %+v", result.receipt)
	}
	if strings.Contains(result.receipt.Message, falseCompletionClaim) {
		t.Fatalf("user message echoed Worker outcome claim: %q", result.receipt.Message)
	}

	run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
	if err != nil || run.Status() != work.RunBlocked || run.AcceptanceID() != "" {
		t.Fatalf("run = %#v, %v", run, err)
	}
	attempt, err := result.store.LoadAttempt(result.workGovernor, result.receipt.RunID, 1)
	if err != nil || attempt.Status() != work.AttemptSucceeded {
		t.Fatalf("attempt = %#v, %v", attempt, err)
	}
	acceptance, err := result.store.LoadAcceptance(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.AcceptanceID)
	if err != nil || acceptance.Strength() != outcome.Unverified {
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
	runtime := &requestingRuntime{}
	result := runWorkerOwnershipScenario(t, runtime)
	if string(runtime.before) != string(runtime.after) {
		t.Fatal("Worker mutated the Authority value it received")
	}
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.Verification != outcome.Unverified {
		t.Fatalf("receipt outcome = %+v", result.receipt)
	}
	grant, err := result.store.LoadAuthority(result.authorityGovernor, result.workGovernor, result.receipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	if string(persisted) != string(runtime.before) {
		t.Fatal("persisted Authority changed after Worker requests")
	}
	if grant.Allows(authority.SendToNetwork) || grant.AllowsWritePath(filepath.Join(filepath.Dir(grant.WriteRoots()[0]), "outside.txt")) {
		t.Fatal("persisted Authority accepted a Worker-requested expansion")
	}

	capabilityRequests := 0
	for _, evidenceID := range result.receipt.EvidenceIDs {
		record, loadErr := result.store.LoadEvidence(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.CapabilityRequest != nil {
			capabilityRequests++
		}
	}
	if capabilityRequests != 2 {
		t.Fatalf("capability request evidence = %d, want 2", capabilityRequests)
	}
}
