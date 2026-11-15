package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

type historyProjectionDecider struct{ items []interaction.HistoryItem }

func (*historyProjectionDecider) Decide(context.Context, interaction.Request) (interaction.Result, error) {
	panic("history query invoked model")
}

func (*historyProjectionDecider) CommittedRequest(string, string) (string, string, bool, error) {
	panic("history query replayed a request")
}

func (d *historyProjectionDecider) History(string) ([]interaction.HistoryItem, error) {
	return append([]interaction.HistoryItem(nil), d.items...), nil
}

func TestInspectionUserRequestsAreBoundToRunAndCurrentRevision(t *testing.T) {
	h, _, _ := inspectionHistory(t, 1)
	g := h.dependencies.WorkGovernor
	run, contract, err := h.dependencies.Store.LoadRunWithContract(g, "run-history")
	if err != nil {
		t.Fatal(err)
	}
	draft := contract.Draft()
	d := &historyProjectionDecider{items: []interaction.HistoryItem{
		{Disposition: interaction.Chat, UserInput: "old idea"},
		{Disposition: interaction.Run, UserInput: "old task", RunID: "other"},
		{Disposition: interaction.Continue, UserInput: "old follow-up", RunID: "other"},
		{Disposition: interaction.Chat, UserInput: "discuss the report"},
		{Disposition: interaction.Chat, UserInput: "correct the report scope", Message: "private model explanation"},
		{RequestID: run.RequestID(), TurnID: run.TurnID(), Disposition: interaction.Run, UserInput: "produce the report", Contract: &draft, ConfirmedUnderstanding: true},
		{RunID: run.ID(), UserInput: "consumed guidance"},
		{RunID: run.ID(), UserInput: "unconsumed guidance", PendingInput: true},
		{RunID: "other", UserInput: "other task guidance"},
		{RunID: run.ID(), Disposition: interaction.Clarify, UserInput: "unconfirmed goal", Contract: &draft, PendingUnderstanding: true},
		{Disposition: interaction.Run, UserInput: "another task"},
		{Disposition: interaction.Chat, UserInput: "another task discussion"},
	}}
	h.dependencies.Decider = d
	want := []string{"discuss the report", "correct the report scope", "produce the report", "consumed guidance"}
	request := outcome.VerifyRequest{Run: run, Contract: contract}
	err = h.inspectionUserRequests(&request)
	if err != nil || !reflect.DeepEqual(request.UserRequests, want) || !request.ConfirmedUnderstanding ||
		!reflect.DeepEqual(request.TaskRequests, []string{"produce the report", "consumed guidance"}) {
		t.Fatalf("user source = %+v, %v; want %q", request, err, want)
	}
	if d.items[5].RunID != "" || d.items[7].PendingInput != true {
		t.Fatal("inspection projection changed conversation ownership")
	}
	blocked, err := g.BlockRun(run, "revise the goal", run.UpdatedAt().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	revisedDraft := work.ContractDraft{Goal: "produce a shorter report", ObservableResults: []string{"short report exists"}}
	revision, revisedRun, _, err := g.ReviseRunForRequest(blocked, contract, revisedDraft, "revision", fmt.Sprintf("sha256:%064x", 1), "turn-revision", blocked.UpdatedAt().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	// A newer proposal must not replace the request that actually formed this revision.
	d.items = append(d.items, interaction.HistoryItem{RunID: run.ID(), BaseContractID: contract.ID(), Disposition: interaction.Continue, UserInput: "make the report shorter", Contract: &revisedDraft},
		interaction.HistoryItem{RunID: run.ID(), BaseContractID: revision.ID(), Disposition: interaction.Continue, UserInput: "unapplied future goal", Contract: &revisedDraft})
	request = outcome.VerifyRequest{Run: revisedRun, Contract: revision}
	err = h.inspectionUserRequests(&request)
	want = append(want, "make the report shorter")
	if err != nil || !reflect.DeepEqual(request.UserRequests, want) || request.ConfirmedUnderstanding ||
		!reflect.DeepEqual(request.TaskRequests, []string{"make the report shorter"}) {
		t.Fatalf("revision source = %+v, %v; want %q", request, err, want)
	}
	d.items[len(d.items)-2].BaseContractID = "wrong-base"
	if err := h.inspectionUserRequests(&request); err == nil {
		t.Fatal("accepted a revision without its actual originating request")
	}
	d.items[5].TurnID = "wrong-initial-turn"
	request = outcome.VerifyRequest{Run: run, Contract: contract}
	if err := h.inspectionUserRequests(&request); err == nil {
		t.Fatal("accepted user source without the original Run turn")
	}
}

func TestInspectionSeparatesCurrentTaskFromEarlierConversation(t *testing.T) {
	for _, current := range []string{"Apply the agreed change now.", "Execute the task we just discussed.", "按刚才纠正后的要求执行。"} {
		t.Run(current, func(t *testing.T) {
			h, _, _ := inspectionHistory(t, 1)
			run, contract, err := h.dependencies.Store.LoadRunWithContract(h.dependencies.WorkGovernor, "run-history")
			if err != nil {
				t.Fatal(err)
			}
			draft := contract.Draft()
			before := []string{"Keep the source records intact. Discuss the result before changing files.", "I want a short report, not a new application. Do not execute this discussion."}
			h.dependencies.Decider = &historyProjectionDecider{items: []interaction.HistoryItem{
				{Disposition: interaction.Explore, UserInput: before[0]},
				{Disposition: interaction.Chat, UserInput: before[1]},
				{RequestID: run.RequestID(), TurnID: run.TurnID(), Disposition: interaction.Run, UserInput: current, Contract: &draft},
			}}
			request := outcome.VerifyRequest{Run: run, Contract: contract}
			err = h.inspectionUserRequests(&request)
			if err != nil || !reflect.DeepEqual(request.UserRequests, append(before, current)) {
				t.Fatalf("lost the original boundary or correction context: %+v, %v", request, err)
			}
			if got := request.AcceptanceConditions(); !reflect.DeepEqual(got, []string{current}) {
				t.Fatalf("historical dialogue became simultaneous requirements: %q; want current task %q", got, current)
			}
		})
	}
}

func TestConversationHistoryRecoversRunIdentityWithoutCopyingWorkState(t *testing.T) {
	h, request, root := inspectionHistory(t, 1)
	d := &historyProjectionDecider{items: []interaction.HistoryItem{
		{RequestID: "run-history-initial", TurnID: "turn-initial", Disposition: interaction.Run, Message: "Work requested."},
		{RequestID: "not-created", TurnID: "not-created", Disposition: interaction.Run},
		{RequestID: "run-history-initial", Disposition: interaction.Chat},
		{RequestID: "run-history-initial", PendingInput: true},
	}}
	h.dependencies.Decider = d
	items, err := h.ConversationHistory(request.ConversationID)
	if err != nil || len(items) != 4 || items[0].RunID != "run-history" {
		t.Fatalf("history did not recover work identity: %+v, %v", items, err)
	}
	if d.items[0].RunID != "" || items[0].Message != d.items[0].Message || items[1].RunID != "" || items[2].RunID != "" || items[3].RunID != "" {
		t.Fatal("history rewrote its owner, invented work or linked an unrelated input")
	}
	other, err := h.ConversationHistory("another-conversation")
	if err != nil || other[0].RunID != "" {
		t.Fatalf("exposed another conversation's Run: %+v, %v", other, err)
	}
	run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, "run-history")
	if err != nil || run.Version() != 1 || run.Status() != work.RunRunning || len(run.AttemptIDs()) != 1 {
		t.Fatalf("history changed work: %+v, %v", run, err)
	}
	d.items[0].TurnID = "wrong-turn"
	if _, err := h.ConversationHistory(request.ConversationID); err == nil {
		t.Fatal("accepted mismatched turn correlation")
	}
	d.items[0].TurnID = "turn-initial"
	if err := os.WriteFile(filepath.Join(root, "runs", "run-history", "run-v00000000000000000001.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ConversationHistory(request.ConversationID); err == nil {
		t.Fatal("projected a Run from corrupt work records")
	}
	// Ordinary chat history does not query work records at all.
	d.items = []interaction.HistoryItem{{Disposition: interaction.Chat, Message: "Answer."}}
	h.dependencies.Store = nil
	if items, err := h.ConversationHistory(request.ConversationID); err != nil || len(items) != 1 || items[0].Message != "Answer." {
		t.Fatalf("chat history required work state: %+v, %v", items, err)
	}
}

func TestInteractionWorkContextKeepsCurrentStateAndBoundaries(t *testing.T) {
	h, request, root := inspectionHistory(t, 4)
	read := func() Receipt {
		t.Helper()
		text, err := h.interactionWorkContext(context.Background(), request)
		var receipts []Receipt
		if err != nil || json.Unmarshal([]byte(text), &receipts) != nil || len(receipts) != 1 {
			t.Fatalf("work context = %q, %v", text, err)
		}
		return receipts[0]
	}
	before := read()
	if before.RunStatus != work.RunRunning || before.Understanding == nil || before.Understanding.Goal != "produce a report" {
		t.Fatalf("lost task meaning: %+v", before)
	}
	expected, err := h.InspectRun(request.ConversationID, before.RunID)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := h.dependencies.Store.LoadCurrentTaskContract(h.dependencies.WorkGovernor, before.RunID)
	if err != nil {
		t.Fatal(err)
	}
	draft := contract.Draft()
	expected.Understanding, expected.View.Report = &draft, ""
	if !reflect.DeepEqual(before, expected) {
		t.Fatal("combined query differs from independently loaded public state and contract")
	}
	for _, other := range []interaction.Request{
		{ConversationID: "other", Workspace: request.Workspace},
		{ConversationID: request.ConversationID, Workspace: t.TempDir()},
	} {
		if text, err := h.interactionWorkContext(context.Background(), other); err != nil || text != "" {
			t.Fatalf("exposed another conversation or workspace: %q, %v", text, err)
		}
	}
	if _, err := h.InspectRun("other", "run-history"); err == nil {
		t.Fatal("public inspection accepted another conversation")
	}
	g := h.dependencies.WorkGovernor
	run, err := h.dependencies.Store.LoadRun(g, "run-history")
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := g.BlockRun(run, "waiting for input", run.UpdatedAt().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.dependencies.Store.SaveRun(context.Background(), run, blocked); err != nil {
		t.Fatal(err)
	}
	if after := read(); after.RunStatus != work.RunBlocked || before.RunStatus != work.RunRunning || after.View.StopReason != blocked.BlockReason() || before.View.StopReason != "" {
		t.Fatal("reused stale state or changed a previous receipt")
	}
	// A fresh query must still authenticate earlier versions, not only the tail.
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), "run-v00000000000000000001.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.interactionWorkContext(context.Background(), request); err == nil {
		t.Fatal("accepted tampered history")
	}
}

func BenchmarkInteractionWorkHistory(b *testing.B) {
	for _, count := range []int{8, 64} {
		b.Run(fmt.Sprintf("attempts=%d", count), func(b *testing.B) {
			h, request, _ := inspectionHistory(b, count)
			b.Run("context", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					text, err := h.interactionWorkContext(context.Background(), request)
					if err != nil || text == "" {
						b.Fatalf("context = %q, %v", text, err)
					}
				}
			})
			b.Run("request_lookup", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					match, found, err := h.dependencies.Store.FindRunRequest(context.Background(), h.dependencies.WorkGovernor, request.ConversationID, "run-history-initial")
					if err != nil || !found || len(match.Run.AttemptIDs()) != count {
						b.Fatalf("lookup = %+v, %t, %v", match, found, err)
					}
				}
			})
		})
	}
}

func inspectionHistory(t testing.TB, count int) (*TurnHost, interaction.Request, string) {
	t.Helper()
	root, source := t.TempDir(), t.TempDir()
	s, g := state.NewStore(root), work.NewGovernor()
	h := &TurnHost{dependencies: Dependencies{Store: s, WorkGovernor: g, OutcomeGovernor: outcome.NewGovernor()}}
	addInspectionHistory(t, h, source, "run-history", "conversation", count, 0)
	return h, interaction.Request{ConversationID: "conversation", Workspace: source}, root
}

func addInspectionHistory(t testing.TB, h *TurnHost, source, id, conversation string, count, evidenceCount int) {
	t.Helper()
	ctx := context.Background()
	s, g := h.dependencies.Store, h.dependencies.WorkGovernor
	now := time.Unix(100, 0).UTC()
	contract, err := g.NewTaskContractRevision(id, 1, work.ContractDraft{Goal: "produce a report", ObservableResults: []string{"report exists"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.NewRun(work.NewRunParams{ID: id, ConversationID: conversation, RequestID: id + "-initial", TurnID: "turn-initial",
		SourceWorkspace: source, ContractRevision: contract, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := g.NewAttempt(run, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{source}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= count; i++ {
		for j := 0; j < evidenceCount; j++ {
			record, err := h.dependencies.OutcomeGovernor.RecordExecutionFact(fmt.Sprintf("fact-%04d-%04d", i, j), contract, run, attempt, execution.NewWorkerMessageFact("observed output"))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SaveEvidence(ctx, contract, run, attempt, record); err != nil {
				t.Fatal(err)
			}
		}
		if i == count {
			break
		}
		now = now.Add(time.Second)
		failed, err := g.FailAttempt(run, attempt, "retry", now)
		if err != nil {
			t.Fatal(err)
		}
		blocked, err := g.BlockRun(run, "retry", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
			t.Fatal(err)
		}
		run, attempt, err = g.ResumeRun(blocked, now.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveResumption(ctx, blocked, run, attempt); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
}

// Real record IO, including authentication and public receipt projection.
// Fixture creation is excluded. No provider, cache, or secondary index is used.
func BenchmarkMultiRunWorkHistory(b *testing.B) {
	for _, size := range []struct{ runs, attempts, evidence int }{{1, 8, 8}, {4, 16, 8}, {8, 32, 8}} {
		b.Run(fmt.Sprintf("runs=%d/attempts=%d/evidence=%d", size.runs, size.attempts, size.evidence), func(b *testing.B) {
			h := &TurnHost{dependencies: Dependencies{Store: state.NewStore(b.TempDir()), WorkGovernor: work.NewGovernor(), OutcomeGovernor: outcome.NewGovernor()}}
			source := b.TempDir()
			for i := 0; i < size.runs; i++ {
				addInspectionHistory(b, h, source, fmt.Sprintf("run-%04d", i), "conversation", size.attempts, size.evidence)
			}
			for _, mode := range []string{"context", "other_conversation", "request_lookup"} {
				b.Run(mode, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if mode == "request_lookup" {
							match, found, err := h.dependencies.Store.FindRunRequest(context.Background(), h.dependencies.WorkGovernor, "conversation", "run-0000-initial")
							if err != nil || !found || match.Run.ID() != "run-0000" {
								b.Fatalf("lookup lost work: %v, %v", found, err)
							}
							continue
						}
						conversation := "conversation"
						if mode == "other_conversation" {
							conversation = "other"
						}
						text, err := h.interactionWorkContext(context.Background(), interaction.Request{ConversationID: conversation, Workspace: source})
						if err != nil {
							b.Fatal(err)
						}
						b.StopTimer()
						if mode == "other_conversation" {
							if text != "" {
								b.Fatal("exposed another conversation")
							}
						} else {
							var receipts []Receipt
							if err := json.Unmarshal([]byte(text), &receipts); err != nil || len(receipts) != size.runs {
								b.Fatalf("incomplete receipts: %d, %v", len(receipts), err)
							}
							for _, receipt := range receipts {
								if receipt.AttemptID != fmt.Sprintf("attempt-%04d", size.attempts) || len(receipt.EvidenceIDs) != size.evidence || receipt.View.Report != "" {
									b.Fatal("lost current evidence or duplicated the worker report")
								}
							}
						}
						b.StartTimer()
					}
				})
			}
		})
	}
}
