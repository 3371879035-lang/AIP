package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type protocolContextModel struct {
	work, summaries int
	failSummary     bool
	summaryChunks   []provider.Chunk
}

func TestEstimateTextTokensAccountsForASCIIAndUnicode(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
	}{
		{"", 0},
		{"abcd", 1},
		{"abcde", 2},
		{"\u4e2d\u6587", 2},
		{"abcd\u4e2d\u6587", 3},
	} {
		if got := estimateTextTokens(tc.text); got != tc.want {
			t.Errorf("estimateTextTokens(%q) = %d, want %d", tc.text, got, tc.want)
		}
	}
}

func (*protocolContextModel) Name() string       { return "context-test" }
func (*protocolContextModel) ContextWindow() int { return 16000 }
func (m *protocolContextModel) Stream(ctx context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	if estimateMessagesTokens(req.Messages) > 16000 {
		return nil, errors.New("context window exceeded")
	}
	if len(req.Tools) == 0 {
		m.summaries++
		if m.failSummary {
			return nil, errors.New("summary unavailable")
		}
		if m.summaryChunks != nil {
			ch := make(chan provider.Chunk, len(m.summaryChunks))
			for _, chunk := range m.summaryChunks {
				ch <- chunk
			}
			close(ch)
			return ch, nil
		}
		return testutil.NewMock("summary", testutil.Turn{Text: "Read several chunks; continue inspecting the current project."}).Stream(ctx, req)
	}
	m.work++
	turn := testutil.Turn{Text: "finished"}
	if m.work <= 8 {
		turn.ToolCalls = []provider.ToolCall{{ID: "read", Name: "read", Arguments: `{}`}}
	}
	return testutil.NewMock("worker", turn).Stream(ctx, req)
}

func oversizedProtocolHistory() []provider.Message {
	return []provider.Message{
		{Role: provider.RoleSystem, Content: "Current confirmed task and permissions"},
		{Role: provider.RoleUser, Content: "Original user request"},
		{Role: provider.RoleAssistant, Content: strings.Repeat("old observations ", 5000)},
		{Role: provider.RoleUser, Content: "Correction: keep the source unchanged."},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "recent", Name: "read", Arguments: `{}`}}},
		{Role: provider.RoleTool, ToolCallID: "recent", Content: "Recent observation"},
	}
}

func TestProtocolCompactionAccountsForCurrentContextWithoutDiscardingIt(t *testing.T) {
	model := &protocolContextModel{}
	before := []provider.Message{{Role: provider.RoleUser, Content: "Original user request"}}
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{
		Provider: model, ContextArchiveDir: t.TempDir(), ContextData: strings.Repeat("x", 64000),
	}, before)
	if err == nil || !reflect.DeepEqual(after, before) || model.work != 0 || model.summaries != 0 {
		t.Fatal("oversized current context was silently omitted, saved or sent over budget")
	}
}

func TestProtocolCompactionPreservesRecentNoteBesideOversizedToolBatch(t *testing.T) {
	before := oversizedProtocolHistory()
	before[len(before)-1].Content = strings.Repeat("large tool output ", 4000)
	before = append(before, provider.Message{Role: provider.RoleAssistant, Content: "most recent working note"})
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{
		Provider: &protocolContextModel{}, ContextArchiveDir: t.TempDir(), ContextData: "current task view",
	}, before)
	if err != nil || after[len(after)-1].Content != "most recent working note" ||
		!strings.Contains(fmt.Sprint(after), "Correction: keep the source unchanged.") {
		t.Fatalf("latest user correction or small working note lost: %v", err)
	}
}

func TestProtocolCompactionArchivesOriginalsAndKeepsToolPairs(t *testing.T) {
	model := &protocolContextModel{}
	dir := t.TempDir()
	before := oversizedProtocolHistory()
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: dir}, before)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after[len(after)-3:], before[len(before)-3:]) {
		t.Fatal("correction or recent tool pair was altered")
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archives=%v err=%v", files, err)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	for _, want := range before {
		var got provider.Message
		if err := decoder.Decode(&got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal("archive lost original data")
		}
	}
	calls := model.summaries
	if _, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: dir}, after); err != nil {
		t.Fatal(err)
	}
	if model.summaries != calls {
		t.Fatal("short context caused another summary call")
	}
}

func TestProtocolCompactionRejectsIncompleteSummary(t *testing.T) {
	for _, finish := range []string{"missing", "length", "content_filter"} {
		t.Run(finish, func(t *testing.T) {
			chunks := []provider.Chunk{{Type: provider.ChunkText, Text: "Partial working summary"}}
			if finish != "missing" {
				chunks = append(chunks, provider.Chunk{Type: provider.ChunkUsage, Usage: &provider.Usage{FinishReason: finish}}, provider.Chunk{Type: provider.ChunkDone})
			}
			model := &protocolContextModel{summaryChunks: chunks}
			before := oversizedProtocolHistory()
			after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: t.TempDir()}, before)
			if err == nil {
				t.Fatal("incomplete summary accepted")
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("incomplete summary discarded history")
			}
		})
	}
}

func TestProtocolCompactionArchiveFailureDoesNotCallModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	model := &protocolContextModel{}
	before := oversizedProtocolHistory()
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: path}, before)
	if err == nil || model.summaries != 0 || !reflect.DeepEqual(before, after) {
		t.Fatalf("err=%v summaries=%d", err, model.summaries)
	}
}

func TestProtocolCompactionKeepsOversizedCurrentInput(t *testing.T) {
	model := &protocolContextModel{}
	before := oversizedProtocolHistory()
	before[3].Content = strings.Repeat("Current user requirement ", 4000)
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: t.TempDir()}, before)
	if err == nil || model.summaries != 0 || !reflect.DeepEqual(before, after) {
		t.Fatal("oversized current input must not be silently summarized or discarded")
	}
}

func TestProtocolCompactionCancellationKeepsHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	model := &protocolContextModel{}
	before := oversizedProtocolHistory()
	after, err := compactProtocolContext(ctx, ProtocolRequest{Provider: model, ContextArchiveDir: t.TempDir()}, before)
	if !errors.Is(err, context.Canceled) || model.summaries != 0 || !reflect.DeepEqual(before, after) {
		t.Fatalf("err=%v summaries=%d", err, model.summaries)
	}
}

func TestContextArchivesDoNotOverwriteEachOther(t *testing.T) {
	dir := t.TempDir()
	first, err := archiveMessages(dir, oversizedProtocolHistory())
	if err != nil {
		t.Fatal(err)
	}
	second, err := archiveMessages(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("archive paths collide")
	}
	info, err := os.Stat(first)
	if err != nil || info.Size() == 0 {
		t.Fatal("later archive overwrote earlier history")
	}
}

func TestProtocolCompactionFoldsOversizedCompletedToolResult(t *testing.T) {
	before := oversizedProtocolHistory()
	before[len(before)-1].Content = strings.Repeat("large observation ", 2000)
	model := &protocolContextModel{}
	after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: t.TempDir()}, before)
	if err != nil {
		t.Fatal(err)
	}
	if estimateMessagesTokens(after) >= 12800 || model.summaries == 0 {
		t.Fatal("oversized completed result still blocks continuation")
	}
	if after[len(after)-1].Content != before[3].Content {
		t.Fatal("current correction was not retained verbatim")
	}
}

func TestProtocolCompactionAcceptsSummaryWithinAvailableContext(t *testing.T) {
	for _, words := range []int{450, 1700} {
		model := &protocolContextModel{summaryChunks: []provider.Chunk{
			{Type: provider.ChunkText, Text: strings.Repeat("word ", words)},
			{Type: provider.ChunkUsage, Usage: &provider.Usage{CompletionTokens: words, FinishReason: "stop"}},
			{Type: provider.ChunkDone},
		}}
		after, err := compactProtocolContext(context.Background(), ProtocolRequest{Provider: model, ContextArchiveDir: t.TempDir()}, oversizedProtocolHistory())
		if err != nil {
			t.Fatal(err)
		}
		if estimateMessagesTokens(after) > 12800 {
			t.Fatal("summary exceeded available context")
		}
	}
}

func TestProtocolCompactsWithinSingleExecutionAndKeepsCurrentInput(t *testing.T) {
	model := &protocolContextModel{}
	registry := tool.NewRegistry()
	registry.Add(&protocolTool{name: "read", value: strings.Repeat("observation ", 1800)})
	var saved []provider.Message
	result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		Messages:          []provider.Message{{Role: provider.RoleSystem, Content: "host contract"}, {Role: provider.RoleUser, Content: "Do not change the source data."}},
		ContextArchiveDir: t.TempDir(), SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
	})
	if err != nil || result.FinalText != "finished" || model.summaries == 0 {
		t.Fatalf("final=%q err=%v summaries=%d", result.FinalText, err, model.summaries)
	}
	found := false
	for _, message := range saved {
		found = found || message.Role == provider.RoleUser && message.Content == "Do not change the source data."
	}
	if !found || saved[0].Content != "host contract" {
		t.Fatal("current instructions were summarized away")
	}
}

func TestProtocolFailedSummaryDoesNotReplaceSavedHistory(t *testing.T) {
	model := &protocolContextModel{failSummary: true}
	registry := tool.NewRegistry()
	registry.Add(&protocolTool{name: "read", value: strings.Repeat("observation ", 1800)})
	var saved []provider.Message
	result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		Messages:          []provider.Message{{Role: provider.RoleSystem, Content: "host contract"}, {Role: provider.RoleUser, Content: "current task"}},
		ContextArchiveDir: t.TempDir(), SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "summary unavailable") {
		t.Fatalf("want summary failure, got %v", err)
	}
	if len(saved) != len(result.Messages) {
		t.Fatal("summary failure discarded original working history")
	}
	for _, message := range saved {
		if isCompactionSummary(message) {
			t.Fatal("failed summary replaced history")
		}
	}
}
