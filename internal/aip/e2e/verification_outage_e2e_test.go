package e2e_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

type outageHarness struct {
	calls  int
	cancel context.CancelFunc
	mutate bool
}

func (h *outageHarness) Verify(_ context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	h.calls++
	if h.calls == 1 {
		if h.cancel != nil {
			if h.mutate {
				if err := os.WriteFile(filepath.Join(request.Candidate.WorkspacePath(), "tampered.txt"), []byte("tampered"), 0600); err != nil {
					return nil, err
				}
			}
			h.cancel()
			return nil, context.Canceled
		}
		return []outcome.Finding{{ID: "discard-partial", Condition: "candidate exists", Status: outcome.FindingPass}}, fmt.Errorf("provider error contains secret-token")
	}
	return []outcome.Finding{{ID: "candidate", Condition: "candidate exists", Status: outcome.FindingPass}}, nil
}

func TestVerificationOutagePreservesLimitedCandidateAndCanRetrySameAttempt(t *testing.T) {
	testVerificationOutage(t, false)
}

func TestVerificationCancellationPreservesLimitedCandidateAndCanRetrySameAttempt(t *testing.T) {
	testVerificationOutage(t, true)
}

func testVerificationOutage(t *testing.T, cancelVerification bool) {
	testVerificationFinalization(t, cancelVerification, false)
}

func TestVerificationCancellationCannotHideChangedCandidate(t *testing.T) {
	testVerificationFinalization(t, true, true)
}

func testVerificationFinalization(t *testing.T, cancelVerification, mutate bool) {
	ctx := context.Background()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	wg, ag, og := persistentGovernors(t, ctx, store)
	harness := &outageHarness{mutate: mutate}
	requestContext, cancel := context.WithCancel(ctx)
	defer cancel()
	if cancelVerification {
		harness.cancel = cancel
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
	first, err := turnHost.HandleTurn(requestContext, host.TurnRequest{UserInput: "prepare candidate", Workspace: source, Authority: runScope(source)})
	if mutate {
		if err == nil || first.DeliveryID != "" || first.AcceptanceID != "" {
			t.Fatalf("cancelled corrupt candidate offered: %+v %v", first, err)
		}
		ids, listErr := store.ListRunIDs(ctx)
		if listErr != nil || len(ids) != 1 {
			t.Fatalf("list corrupt verification Run: %v ids=%v", listErr, ids)
		}
		current, loadErr := store.LoadRun(wg, ids[0])
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if current.Status() != work.RunBlocked {
			t.Fatalf("corrupt verification resume changed authoritative Run status: %+v", current)
		}
		evidence, loadErr := store.LoadAttemptEvidence(og, wg, ids[0], 1)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		for _, record := range evidence {
			if _, ok := record.Finding(); ok {
				t.Fatal("corrupt verification batch persisted")
			}
		}
		return
	}
	if err != nil {
		t.Fatalf("outage lost the work receipt: %v", err)
	}
	if first.RunStatus != work.RunBlocked || first.Verification != outcome.Unverified || first.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("outage receipt = %+v", first)
	}
	evidence, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range evidence {
		if f, ok := record.Finding(); ok && (f.Status == outcome.FindingPass || strings.Contains(f.Detail, "secret-token")) {
			t.Fatalf("partial or secret provider result persisted: %+v", f)
		}
	}
	second, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil {
		t.Fatalf("verification-only retry: %v", err)
	}
	if harness.calls != 2 || second.AttemptID != first.AttemptID || second.RunStatus != work.RunCompleted || second.Verification != outcome.Verified {
		t.Fatalf("verification retry receipt=%+v calls=%d", second, harness.calls)
	}
	if harness.calls != 2 {
		t.Fatalf("unexpected verification retry count %d", harness.calls)
	}
}
