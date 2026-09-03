package e2e_test

import (
	"context"
	"fmt"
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

type fixedDecider struct {
	result interaction.Result
}

func (d fixedDecider) Decide(context.Context, string) (interaction.Result, error) {
	return d.result, nil
}

type configRuntime struct{}

func (configRuntime) Execute(_ context.Context, request execution.Request) (execution.Result, error) {
	path := filepath.Join(request.Workspace, "config", "app.json")
	data := []byte("{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return execution.Result{}, err
	}
	message := "candidate prepared"
	return execution.Result{
		CandidateRoot: request.Workspace,
		WorkerMessage: message,
		Facts: []execution.Fact{
			execution.NewToolActionFact("write_file", path),
			execution.NewToolResultFact("write_file", "written", nil),
			execution.NewFileChangeFact(path, "updated"),
			execution.NewWorkerMessageFact(message),
		},
	}, nil
}

type sequenceClock struct {
	next time.Time
}

func (c *sequenceClock) Now() time.Time {
	value := c.next
	c.next = c.next.Add(time.Second)
	return value
}

type sequenceIDs struct {
	counts map[string]int
}

func (s *sequenceIDs) Next(kind string) (string, error) {
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	s.counts[kind]++
	return fmt.Sprintf("%s-%d", kind, s.counts[kind]), nil
}

func TestScenarioA_MockSuccessIsOwnedByAIP(t *testing.T) {
	assertScenarioASuccessIsOwnedByAIP(t, configRuntime{})
}

func assertScenarioASuccessIsOwnedByAIP(t *testing.T, runtime execution.Runtime) host.Receipt {
	t.Helper()
	ctx := context.Background()
	source := copyFixture(t)
	sourceBefore, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	clock := &sequenceClock{next: time.Unix(100, 0).UTC()}
	ids := &sequenceIDs{}
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	turnHost, err := host.New(host.Dependencies{
		Decider:           fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft}},
		Runtime:           runtime,
		Harness:           newAppConfigHarness(t, source),
		Store:             store,
		WorkGovernor:      workGovernor,
		AuthorityGovernor: authorityGovernor,
		OutcomeGovernor:   outcomeGovernor,
		CandidateRoot:     candidateRoot,
		Clock:             clock,
		IDs:               ids,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "Enable export.", Workspace: source})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Disposition != interaction.Run || receipt.RunID != "run-1" || receipt.AttemptID != "attempt-0001" {
		t.Fatalf("receipt identity = %+v", receipt)
	}
	if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt outcome = %+v", receipt)
	}
	for _, internal := range []string{"Host", "Harness", "Candidate", "Checker", "method-work-failed"} {
		if strings.Contains(receipt.Message, internal) {
			t.Fatalf("user message leaked internal label %q: %q", internal, receipt.Message)
		}
	}

	contract, err := store.LoadTaskContract(workGovernor, receipt.RunID, 1)
	if err != nil || contract.Draft().Goal != draft.Goal {
		t.Fatalf("contract = %#v, %v", contract, err)
	}
	run, err := store.LoadRun(workGovernor, receipt.RunID)
	if err != nil || run.Status() != work.RunCompleted || run.AcceptanceID() != receipt.AcceptanceID {
		t.Fatalf("run = %#v, %v", run, err)
	}
	attempt, err := store.LoadAttempt(workGovernor, receipt.RunID, 1)
	if err != nil || attempt.Status() != work.AttemptSucceeded || attempt.CandidateHash() == "" {
		t.Fatalf("attempt = %#v, %v", attempt, err)
	}
	grant, err := store.LoadAuthority(authorityGovernor, workGovernor, receipt.RunID)
	if err != nil || grant.Allows(authority.SendToNetwork) || grant.Allows(authority.ExternalEffect) {
		t.Fatalf("grant = %#v, %v", grant, err)
	}
	if len(grant.WriteRoots()) != 1 || !strings.HasPrefix(grant.WriteRoots()[0], filepath.Join(candidateRoot, receipt.RunID)) {
		t.Fatalf("write roots = %v", grant.WriteRoots())
	}
	for _, evidenceID := range receipt.EvidenceIDs {
		evidence, loadErr := store.LoadEvidence(outcomeGovernor, workGovernor, receipt.RunID, evidenceID)
		if loadErr != nil {
			t.Fatalf("load evidence %s: %v", evidenceID, loadErr)
		}
		if fact, ok := evidence.ExecutionFact(); ok && fact.CapabilityRequest != nil {
			t.Fatalf("unexpected capability request: %+v", fact)
		}
	}
	acceptance, err := store.LoadAcceptance(outcomeGovernor, workGovernor, receipt.RunID, receipt.AcceptanceID)
	if err != nil || acceptance.Strength() != outcome.Verified {
		t.Fatalf("acceptance = %#v, %v", acceptance, err)
	}
	delivery, err := store.LoadDelivery(outcomeGovernor, workGovernor, receipt.RunID, receipt.DeliveryID)
	if err != nil || delivery.Status() != outcome.DeliveryCandidate || delivery.Strength() != outcome.Verified {
		t.Fatalf("delivery = %#v, %v", delivery, err)
	}
	sourceAfter, err := treeHash(source)
	if err != nil || sourceAfter != sourceBefore {
		t.Fatalf("source changed: %s -> %s, %v", sourceBefore, sourceAfter, err)
	}
	return receipt
}
