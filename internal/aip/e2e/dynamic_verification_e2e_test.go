package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func TestDynamicVerificationRunsInDisposableCopy(t *testing.T) {
	if !sandbox.Available() {
		t.Skip("dynamic verification requires hard process confinement")
	}
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	wg, ag, og := persistentGovernors(t, context.Background(), store)
	checker := testutil.NewMock("dynamic-verifier",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "run-check", Name: "bash", Arguments: `{"command":"echo verifier-only-observation > verifier-only.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-check", Name: "read_file", Arguments: `{"path":"verifier-only.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "submit", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"candidate","condition":"candidate exists","status":"pass","unverified_parts":[],"scope":"execution","explanation":"The disposable verification command ran and its output was observed.","observation_ids":["run-check","read-check"]}]}`}}},
	)
	harness, err := outcome.NewInspectionHarnessWithWorkspace(checker, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "prepare candidate", ObservableResults: []string{"candidate exists"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Prepare candidate.", Contract: &draft}},
		Engine:  newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}), Diagnoser: rejectingDiagnoser{}, Harness: harness,
		Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "prepare candidate", Workspace: source, Authority: customSelection(dynamicVerificationScope()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified || receipt.Delivery != outcome.DeliveryCandidate {
		for _, id := range receipt.EvidenceIDs {
			if record, loadErr := store.LoadEvidence(og, wg, receipt.RunID, id); loadErr == nil {
				if finding, ok := record.Finding(); ok {
					t.Logf("finding %s %s %s", finding.Condition, finding.Status, finding.Detail)
				}
			}
		}
		t.Fatalf("receipt=%+v", receipt)
	}
	delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(delivery.CandidatePath(), "verifier-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("verification output escaped into sealed candidate: %v", err)
	}
	foundBoundary := false
	for _, id := range receipt.EvidenceIDs {
		record, loadErr := store.LoadEvidence(og, wg, receipt.RunID, id)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if finding, ok := record.Finding(); ok && strings.Contains(finding.Detail, "process_boundary") {
			foundBoundary = true
		}
	}
	if !foundBoundary {
		t.Fatal("dynamic verification did not retain its actual process boundary")
	}
}

func dynamicVerificationScope() authority.Scope {
	policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
	return authority.Scope{
		ToolPolicy: &policy,
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete,
			authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
		},
	}
}
