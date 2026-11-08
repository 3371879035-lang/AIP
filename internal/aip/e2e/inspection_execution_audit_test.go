package e2e_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestInspectionExecutionObservationHandoffAudit(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	stateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	const measured = "AIP-OBSERVED-PROCESS-7283"
	const privateClaim = "worker-private-claim: everything passed"
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "observed-check", Name: "bash", Arguments: `{"command":"echo ` + measured + `"}`}}},
		testutil.Turn{Text: privateClaim},
	)
	checker := &handoffInspector{MockProvider: testutil.NewMock("independent"), t: t, measured: measured}
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "Check the existing project locally", ObservableResults: []string{"A local verification step reports its result."}}
	dependencies := host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Check the project.", Contract: &draft}},
		Engine:  mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: &handoffHarness{Harness: harness, t: t}, Store: store,
		WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(),
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	turnHost, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "execution-evidence", RequestID: "first", UserInput: "Check the project", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	if err != nil {
		t.Fatal(err)
	}
	observed := false
	for _, id := range receipt.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.ToolResult != nil {
			observed = observed || fact.ToolResult.ToolName == "bash" && fact.ToolResult.Error == "" && strings.Contains(fact.ToolResult.Output, measured)
		}
	}
	if !observed {
		t.Fatal("fixture did not produce the actual process observation; cannot audit handoff")
	}
	visible := false
	for _, request := range checker.Requests() {
		for _, message := range request.Messages {
			if strings.Contains(message.Content, privateClaim) {
				t.Fatal("worker justification leaked into independent inspection")
			}
			visible = visible || strings.Contains(message.Content, measured)
		}
	}
	if !visible {
		t.Fatal("AIP recorded actual process output but withheld it from independent inspection")
	}
	if receipt.RunStatus != work.RunBlocked || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("truncated inspection did not retain resumable work: %+v", receipt)
	}
	dependencies.Store = state.NewStore(stateRoot)
	dependencies.WorkGovernor, dependencies.AuthorityGovernor, dependencies.OutcomeGovernor = persistentGovernors(t, ctx, dependencies.Store)
	restoredHost, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := restoredHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "execution-evidence", RequestID: "continue", ContinueRunID: receipt.RunID})
	if err != nil || resumed.RunID != receipt.RunID || resumed.AttemptID != receipt.AttemptID || resumed.RunStatus != work.RunCompleted || resumed.Verification != outcome.Verified {
		t.Fatalf("persisted execution evidence did not survive verification-only continuation: %+v %v", resumed, err)
	}
	if worker.CallCount() != 2 || checker.CallCount() != 2 {
		t.Fatal("continuing verification repeated work or added model calls")
	}
}

type handoffInspector struct {
	*testutil.MockProvider
	t                    *testing.T
	measured, observedID string
}

type handoffHarness struct {
	outcome.Harness
	t *testing.T
}

func (h *handoffHarness) Verify(ctx context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	for _, record := range request.ExecutionEvidence {
		fact, _ := record.ExecutionFact()
		if fact.WorkerOutput != nil {
			h.t.Fatal("Host supplied worker explanation to independent Harness")
		}
	}
	return h.Harness.Verify(ctx, request)
}

func (p *handoffInspector) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	var payload struct {
		Observations map[string]execution.Fact `json:"execution_observations"`
	}
	if err := json.Unmarshal([]byte(request.Messages[1].Content), &payload); err != nil {
		p.t.Fatal(err)
	}
	var id string
	for key, fact := range payload.Observations {
		if fact.ToolResult != nil && fact.ToolResult.Complete && strings.Contains(fact.ToolResult.Output, p.measured) {
			id = key
		}
	}
	if id == "" {
		p.t.Fatal("actual complete process result not supplied")
	}
	if p.CallCount() == 0 {
		p.observedID = id
		raw, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{"id": "check-result", "condition": "A local verification step reports its result.", "status": "pass", "unverified_parts": []string{}, "scope": "execution", "explanation": "The supplied process returned the measured output.", "observation_ids": []string{id}}}})
		final := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_inspection", Arguments: string(raw)}}}
		truncated := final
		truncated.Usage = &provider.Usage{FinishReason: "length"}
		p.SetScript(truncated, final)
	} else if id != p.observedID {
		p.t.Fatal("restored execution evidence changed identity")
	}
	return p.MockProvider.Stream(ctx, request)
}
