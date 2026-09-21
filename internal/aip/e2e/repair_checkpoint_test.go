package e2e_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestRepairDiagnosisRunsInsideOneAttemptBeforeThirdWrite(t *testing.T) {
	for _, scope := range []outcome.RepairScope{outcome.RepairLocal, outcome.RepairStructural, outcome.RepairNonCode, outcome.RepairUnknown} {
		t.Run(string(scope), func(t *testing.T) {
			turns := []testutil.Turn{
				{ToolCalls: []provider.ToolCall{{ID: "write-one", Name: "write_file", Arguments: `{"path":"config/app.json","content":"first broken version"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "check-one", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				{Text: "My previous architecture was definitely right.", ToolCalls: []provider.ToolCall{{ID: "write-two", Name: "write_file", Arguments: `{"path":"config/app.json","content":"second broken version"}`}}},
				{ToolCalls: []provider.ToolCall{
					{ID: "check-two", Name: "read_file", Arguments: `{"path":"missing-check"}`},
					{ID: "blind-patch", Name: "write_file", Arguments: `{"path":"blind-patch.txt","content":"must not run"}`},
				}},
				{ToolCalls: []provider.ToolCall{{ID: "informed-repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
				{Text: "candidate prepared"},
			}
			criticTurns := []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"` + string(scope) + `","explanation":"Inspect the owning configuration before another change.","next_step":"Recheck the responsible component."}`}}}}
			turnHost, source, store, workGov, outcomeGov, worker, critic := newRepairHost(t, turns, criticTurns)
			receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			if critic.CallCount() != 1 || receipt.AttemptID != "attempt-0001" {
				t.Fatalf("diagnostic checkpoint missing: receipt=%+v critic=%d", receipt, critic.CallCount())
			}
			allowed := scope == outcome.RepairLocal || scope == outcome.RepairStructural
			if allowed {
				if worker.CallCount() != 6 || receipt.RunStatus != work.RunCompleted || !requestContains(worker.Requests()[4], "Recheck the responsible component.") {
					t.Fatalf("diagnosed continuation=%+v calls=%d", receipt, worker.CallCount())
				}
			} else if worker.CallCount() != 4 || receipt.RunStatus != work.RunBlocked {
				t.Fatalf("continued without justified repair: %+v calls=%d", receipt, worker.CallCount())
			}
			input := critic.Requests()[0].Messages[1].Content
			if !strings.Contains(input, "first broken version") || !strings.Contains(input, "second broken version") || strings.Contains(input, "definitely right") {
				t.Fatalf("diagnosis was not fact-isolated: %s", input)
			}
			evidence, err := store.LoadAttemptEvidence(outcomeGov, workGov, receipt.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, record := range evidence {
				if d, ok := record.RepairDiagnosis(); ok {
					found = len(d.AttemptIDs) == 1 && d.Metrics.SameFailureCount == 2
				}
				if fact, ok := record.ExecutionFact(); ok && fact.FileChange != nil && strings.HasSuffix(fact.FileChange.Path, "blind-patch.txt") {
					t.Fatal("queued patch ran before reconsideration")
				}
			}
			if !found {
				t.Fatal("diagnosis was not preserved under the actual Attempt")
			}
		})
	}
}

func TestLiveRepairReviewSurvivesExplicitContinuation(t *testing.T) {
	for _, mode := range []string{"unknown", "non-code", "semantic", "provider-error", "cancel", "cancel-evidence"} {
		t.Run(mode, func(t *testing.T) {
			turns := []testutil.Turn{
				{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"broken one"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "f1", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"config/app.json","content":"broken two"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "f2", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
				{Text: "prepared"},
			}
			answer := func(scope string) testutil.Turn {
				return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"` + scope + `","explanation":"An unresolved prerequisite needs inspection.","next_step":"Retained diagnosis marker: inspect before changes."}`}}}
			}
			criticTurns := []testutil.Turn{answer(mode)}
			if mode == "provider-error" {
				criticTurns = []testutil.Turn{testutil.ErrorTurn(errors.New("connection interrupted")), answer("structural")}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" || mode == "cancel-evidence" {
				criticTurns = []testutil.Turn{answer("structural")}
			}
			turnHost, source, _, _, _, worker, critic := newRepairHost(t, turns, criticTurns, func(d *host.Dependencies) {
				if mode == "cancel" {
					d.Diagnoser = &cancelReviewOnce{delegate: d.Diagnoser, cancel: cancel}
				}
				if mode == "cancel-evidence" {
					d.IDs = &cancelCheckpointID{IDSource: d.IDs, cancel: cancel}
				}
			})
			first, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			if err != nil || first.RunStatus != work.RunBlocked || worker.CallCount() != 4 {
				t.Fatalf("initial review: %+v %v", first, err)
			}
			continued, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "semantic" {
				if worker.CallCount() != 4 || continued.AttemptID != first.AttemptID {
					t.Fatal("obsolete task meaning resumed")
				}
				return
			}
			if mode == "provider-error" && critic.CallCount() != 2 {
				t.Fatal("unfinished diagnosis was bypassed")
			}
			if (mode == "cancel" || mode == "cancel-evidence") && critic.CallCount() != 1 {
				t.Fatal("cancelled diagnosis was bypassed")
			}
			if continued.RunID != first.RunID || worker.CallCount() != 6 || !requestContains(worker.Requests()[4], "Retained diagnosis marker") {
				t.Fatalf("continuation forgot diagnosis: %+v calls=%d", continued, worker.CallCount())
			}
		})
	}
}

type cancelCheckpointID struct {
	host.IDSource
	cancel   context.CancelFunc
	evidence int
}

func (s *cancelCheckpointID) Next(kind string) (string, error) {
	if kind == "evidence" {
		s.evidence++
		if s.evidence == 2 {
			s.cancel()
		}
	}
	return s.IDSource.Next(kind)
}

func TestHistoricalLiveReviewDoesNotReplaceNewFailureDiagnosis(t *testing.T) {
	turns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"one"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r1", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"config/app.json","content":"two"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r2", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "w3", Name: "write_file", Arguments: `{"path":"config/app.json","content":"new failure one"}`}}},
		testutil.ErrorTurn(errors.New("new implementation failure")),
		{ToolCalls: []provider.ToolCall{{ID: "w4", Name: "write_file", Arguments: `{"path":"config/app.json","content":"new failure two"}`}}},
		testutil.ErrorTurn(errors.New("new implementation failure")),
		{Text: "must not run"},
	}
	criticTurns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "old", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"unknown","explanation":"Earlier failure unknown.","next_step":"Inspect before continuing."}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "new", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"semantic","explanation":"The newer failure contradicts the goal.","next_step":"Revise the goal."}`}}},
	}
	turnHost, source, _, _, _, worker, critic := newRepairHost(t, turns, criticTurns)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	var last host.Receipt
	for i := 0; i < 3; i++ {
		last, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		if err != nil {
			t.Fatal(err)
		}
	}
	if critic.CallCount() != 2 || worker.CallCount() != 8 || last.AttemptID != "attempt-0003" {
		t.Fatalf("older diagnosis suppressed new failures: %+v critic=%d worker=%d", last, critic.CallCount(), worker.CallCount())
	}
}

func TestRepairCoverageNoticeReachesHostSubscribers(t *testing.T) {
	turnHost, source, _, _, _, _, _ := newRepairHost(t, []testutil.Turn{{Text: "inspection done"}}, nil)
	if err := os.WriteFile(filepath.Join(source, "large.bin"), make([]byte, 2<<20), 0600); err != nil {
		t.Fatal(err)
	}
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), "coverage", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "coverage", UserInput: "Enable export", Workspace: source, Authority: runScope(source)}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case item := <-events:
			if string(item.Kind) == "execution_notice" {
				return
			}
		default:
			t.Fatal("host dropped repair-observation coverage notice")
		}
	}
}

type cancelReviewOnce struct {
	delegate host.Diagnoser
	cancel   context.CancelFunc
}

func (d *cancelReviewOnce) Diagnose(ctx context.Context, request diagnosis.Request) (outcome.RepairDiagnosis, error) {
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
		return outcome.RepairDiagnosis{}, ctx.Err()
	}
	return d.delegate.Diagnose(ctx, request)
}
