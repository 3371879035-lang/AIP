package e2e_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/artifact"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestRunningWorkReadsSupplementalDOCXThroughExistingInspector(t *testing.T) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	path := filepath.Join(t.TempDir(), "supplement.docx")
	writeTaskDOCX(t, path, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>`+strings.Repeat("x", artifact.MaxExtractedTextBytes)+`supplement-marker-417</w:t></w:r></w:p></w:body></w:document>`)
	denied := filepath.Join(t.TempDir(), "denied.docx")
	localOnly := filepath.Join(t.TempDir(), "local-only.docx")
	writeTaskDOCX(t, localOnly, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>must-not-disclose</w:t></w:r></w:p></w:body></w:document>`)
	scope := inputScope(source, path)
	scope.Custom.ReadFiles = append(scope.Custom.ReadFiles, localOnly)
	original := filepath.Join(t.TempDir(), "original.txt")
	if err := os.WriteFile(original, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	scope.Custom.ReadFiles = append(scope.Custom.ReadFiles, original)
	scope.Custom.DisclosureFiles = append(scope.Custom.DisclosureFiles, original)
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`))
	d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	worker := testutil.NewMock("worker",
		testutil.Turn{Text: "obsolete response"},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect-more", Name: "inspect_artifact", Arguments: fmt.Sprintf(`{"path":%s,"offset":%d}`, quoted(path), artifact.MaxExtractedTextBytes)}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Export is enabled."},
	)
	var h *host.TurnHost
	model := &workInputModel{model: worker, before: func(call int) {
		if call != 1 {
			return
		}
		match, found, err := store.FindRunRequest(ctx, wg, "c", "initial")
		if err != nil || !found {
			t.Fatalf("run: %v %v", found, err)
		}
		queue, ok := any(h).(interface {
			QueueInput(context.Context, string, string, string, string, ...work.InputSpec) error
		})
		if !ok {
			t.Fatal("Host cannot receive attachments while working")
		}
		if err := os.WriteFile(original, []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := queue.QueueInput(ctx, "c", match.Run.ID(), "replacement", "", work.InputSpec{Path: original}); err == nil {
			t.Fatal("supplement replaced immutable task input")
		}
		if err := os.WriteFile(original, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := queue.QueueInput(ctx, "c", match.Run.ID(), "denied", "", work.InputSpec{Path: denied}); err == nil {
			t.Fatal("attachment expanded Authority")
		}
		if err := queue.QueueInput(ctx, "c", match.Run.ID(), "local-only", "", work.InputSpec{Path: localOnly}); err == nil || !strings.Contains(err.Error(), "disclosure") {
			t.Fatalf("local read became model disclosure: %v", err)
		}
		for i := 0; i < 2; i++ {
			if err := queue.QueueInput(ctx, "c", match.Run.ID(), "supplement", "", work.InputSpec{Path: path, DisplayName: "Supplement"}); err != nil {
				t.Fatal(err)
			}
		}
	}}
	h, err = host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, model), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Now()}, IDs: &sequenceIDs{}})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "initial", UserInput: "Enable export", Workspace: source, Authority: scope, Inputs: []work.InputSpec{{Path: original}}})
	if err != nil || receipt.RunStatus != work.RunCompleted {
		t.Fatalf("receipt=%+v err=%v", receipt, err)
	}
	if worker.CallCount() != 5 || requestContains(worker.Requests()[2], "supplement-marker-417") || !requestContains(worker.Requests()[2], fmt.Sprintf("next_offset=%d", artifact.MaxExtractedTextBytes)) || !requestContains(worker.Requests()[3], "supplement-marker-417") {
		t.Fatalf("attachment not read: %+v", worker.Requests())
	}
	observedChunk := false
	for _, message := range worker.Requests()[2].Messages {
		if message.Role == "tool" && message.ToolCallID == "inspect" {
			observedChunk = true
			_, text, ok := strings.Cut(message.Content, "]\n")
			if !ok || text != strings.Repeat("x", artifact.MaxExtractedTextBytes) {
				t.Fatal("working model did not receive the complete document chunk")
			}
		}
	}
	if !observedChunk {
		t.Fatal("document observation never reached the working model")
	}
	items, err := h.ConversationHistory("c")
	if err != nil || len(items) != 2 || len(items[1].Inputs) != 1 || items[1].PendingInput {
		t.Fatalf("history=%+v err=%v", items, err)
	}
}
