package host

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestEvidenceProductionFailureKeepsEarlierFacts(t *testing.T) {
	for _, failure := range []string{"id", "record", "cancel", "cancel_before_save"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
			created := time.Unix(100, 0).UTC()
			contract, err := wg.NewTaskContractRevision("run-1", 1, work.ContractDraft{Goal: "produce a report", ObservableResults: []string{"report exists"}}, created)
			if err != nil {
				t.Fatal(err)
			}
			run, err := wg.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: created})
			if err != nil {
				t.Fatal(err)
			}
			attempt, err := wg.NewAttempt(run, 1, created)
			if err != nil {
				t.Fatal(err)
			}
			grant, err := ag.NewRunGrant("authority-1", run, authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{run.CandidateWorkspaceRoot()}})
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			store := state.NewStore(root)
			if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			ids := &evidenceFailureIDs{fail: failure == "id"}
			if failure == "cancel" {
				ids.cancel = cancel
			}
			host := &TurnHost{dependencies: Dependencies{Store: store, OutcomeGovernor: og, IDs: ids}}
			facts := []execution.Fact{execution.NewToolResultFact("read_file", "first observation", nil), execution.NewWorkerMessageFact("second"), execution.NewWorkerMessageFact("third")}
			callCtx := context.Context(ctx)
			wantIDs := 2
			if failure == "cancel_before_save" {
				facts = facts[:1]
				wantIDs = 1
				callCtx = &cancelAtSaveBoundary{Context: ctx, cancel: cancel}
			}
			if failure == "record" {
				facts[1] = execution.Fact{}
			}
			_, err = host.recordExecutionEvidence(callCtx, contract, run, attempt, facts...)
			if err == nil || (failure == "id" && !errors.Is(err, errEvidenceID)) {
				t.Fatalf("producer error was lost: %v", err)
			}
			if (failure == "cancel" || failure == "cancel_before_save") && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation was lost: %v", err)
			}
			if ids.calls != wantIDs {
				t.Fatalf("continued producing after error: %d", ids.calls)
			}
			loaded, err := state.NewStore(root).LoadAttemptEvidence(og, wg, run.ID(), 1)
			if err != nil || len(loaded) != 1 {
				t.Fatalf("restart lost valid prefix: %d %v", len(loaded), err)
			}
			fact, ok := loaded[0].ExecutionFact()
			if !ok || fact.ToolResult == nil || fact.ToolResult.Output != "first observation" {
				t.Fatalf("earlier fact changed: %+v", fact)
			}
		})
	}
}

// Reproduce cancellation just after the last nil Err snapshot, before saving.
type cancelAtSaveBoundary struct {
	context.Context
	cancel context.CancelFunc
	calls  atomic.Int32
}

func (c *cancelAtSaveBoundary) Err() error {
	if c.calls.Add(1) == 3 {
		c.cancel()
		return nil
	}
	return c.Context.Err()
}

var errEvidenceID = errors.New("evidence ID unavailable")

type evidenceFailureIDs struct {
	calls  int
	fail   bool
	cancel context.CancelFunc
}

func (ids *evidenceFailureIDs) Next(kind string) (string, error) {
	ids.calls++
	if ids.calls == 2 && ids.cancel != nil {
		ids.cancel()
	}
	if ids.fail && ids.calls == 2 {
		return "", errEvidenceID
	}
	return fmt.Sprintf("%s-%d", kind, ids.calls), nil
}
