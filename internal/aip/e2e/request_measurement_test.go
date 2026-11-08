package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
)

// Counters describe provider input, not the serialized HTTP body or authority.
// No message contents, arguments, images or private reasoning are retained.
type requestMeasurement struct {
	Phase                 string                `json:"phase"`
	MessagesByRole        map[provider.Role]int `json:"messages_by_role"`
	ContentBytesByRole    map[provider.Role]int `json:"content_bytes_by_role"`
	ToolResultBytes       map[string]int        `json:"tool_result_bytes"`
	ArgumentBytes         int                   `json:"argument_bytes"`
	ReasoningBytes        int                   `json:"reasoning_bytes"`
	ImageBytes            int                   `json:"image_bytes"`
	SchemaBytes           int                   `json:"schema_bytes"`
	DuplicateContentBytes int                   `json:"duplicate_content_bytes"`
	ReturnedTools         []string              `json:"returned_tools,omitempty"`
	Usage                 provider.Usage        `json:"usage"`
	UsageUpdates          int                   `json:"usage_updates"`
	LatencyMS             int64                 `json:"latency_ms"`
	StartFailed           bool                  `json:"start_failed,omitempty"`
}

// Only synthetic inspection fixtures opt in. Capture tool returns even when
// the next request is refused by the fixture budget, never model context.
type inspectionTraceProvider struct {
	*measuredProvider
	stream  func(context.Context, provider.Request) (<-chan provider.Chunk, error)
	batches [][]inspectionToolReturn
}

type inspectionToolReturn struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

func (p *inspectionTraceProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if measureRequest(request).Phase == "inspection" {
		var batch []inspectionToolReturn
		for _, message := range request.Messages {
			if message.Role == provider.RoleTool {
				batch = append(batch, inspectionToolReturn{message.ToolCallID, message.Name, message.Content})
			}
		}
		if len(batch) != 0 {
			p.mu.Lock()
			p.batches = append(p.batches, batch)
			p.mu.Unlock()
		}
	}
	return p.stream(ctx, request)
}

func (p *inspectionTraceProvider) toolReturnBatches() [][]inspectionToolReturn {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := make([][]inspectionToolReturn, len(p.batches))
	for index, batch := range p.batches {
		result[index] = append([]inspectionToolReturn(nil), batch...)
	}
	return result
}

func measureRequest(request provider.Request) requestMeasurement {
	result := requestMeasurement{Phase: "execution", MessagesByRole: map[provider.Role]int{}, ContentBytesByRole: map[provider.Role]int{}, ToolResultBytes: map[string]int{}}
	for _, schema := range request.Tools {
		result.SchemaBytes += len(schema.Name) + len(schema.Description) + len(schema.Parameters)
		switch schema.Name {
		case "aip_submit_turn":
			result.Phase = "interaction"
		case "aip_submit_inspection":
			result.Phase = "inspection"
		case "aip_submit_repair_diagnosis":
			result.Phase = "diagnosis"
		}
	}
	seen := map[provider.Role]map[string]bool{}
	for _, message := range request.Messages {
		result.MessagesByRole[message.Role]++
		result.ContentBytesByRole[message.Role] += len(message.Content)
		result.ReasoningBytes += len(message.ReasoningContent)
		for _, image := range message.Images {
			result.ImageBytes += len(image)
		}
		for _, call := range message.ToolCalls {
			result.ArgumentBytes += len(call.Arguments)
		}
		if message.Role == provider.RoleTool {
			result.ToolResultBytes[message.Name] += len(message.Content)
		}
		if seen[message.Role] == nil {
			seen[message.Role] = map[string]bool{}
		}
		if seen[message.Role][message.Content] {
			result.DuplicateContentBytes += len(message.Content)
		}
		seen[message.Role][message.Content] = true
	}
	return result
}

func (p *measuredProvider) requestMeasurements() []requestMeasurement {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := append([]requestMeasurement(nil), p.requests...)
	for i, item := range result {
		result[i].MessagesByRole = make(map[provider.Role]int, len(item.MessagesByRole))
		for name, value := range item.MessagesByRole {
			result[i].MessagesByRole[name] = value
		}
		result[i].ContentBytesByRole = make(map[provider.Role]int, len(item.ContentBytesByRole))
		for name, value := range item.ContentBytesByRole {
			result[i].ContentBytesByRole[name] = value
		}
		result[i].ToolResultBytes = make(map[string]int, len(item.ToolResultBytes))
		for name, value := range item.ToolResultBytes {
			result[i].ToolResultBytes[name] = value
		}
		result[i].ReturnedTools = append([]string(nil), item.ReturnedTools...)
	}
	return result
}

func TestMeasuredProviderRequestMeasurements(t *testing.T) {
	usage := provider.Usage{PromptTokens: 8, CompletionTokens: 3, TotalTokens: 11, CacheHitTokens: 4, FinishReason: "tool_calls"}
	p := &measuredProvider{Provider: testutil.NewMock("measured", testutil.Turn{Usage: &usage, Reasoning: "private-response", ToolCalls: []provider.ToolCall{{Name: "read_file", Arguments: `{"path":"secret-path"}`}}})}
	request := provider.Request{Tools: []provider.ToolSchema{{Name: "aip_submit_inspection", Parameters: json.RawMessage(`{}`)}}, Messages: []provider.Message{
		{Role: provider.RoleSystem, Content: "secret-system"},
		{Role: provider.RoleTool, Name: "read_file", Content: "secret-result"},
		{Role: provider.RoleTool, Name: "read_file", Content: "secret-result"},
		{Role: provider.RoleAssistant, ReasoningContent: "private-request", ToolCalls: []provider.ToolCall{{Arguments: "secret-arguments", ThoughtSignature: "secret-signature"}}},
	}}
	stream, err := p.Stream(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	for range stream {
	}
	items := p.requestMeasurements()
	if len(items) != 1 || items[0].Phase != "inspection" || items[0].Usage.TotalTokens != 11 || items[0].DuplicateContentBytes != len("secret-result") || items[0].ToolResultBytes["read_file"] != 2*len("secret-result") || items[0].ReasoningBytes != len("private-request") || items[0].ArgumentBytes != len("secret-arguments") {
		t.Fatalf("incorrect input measurements: %+v", items)
	}
	encoded, err := json.Marshal(items)
	if err != nil || strings.Contains(string(encoded), "secret-") || strings.Contains(string(encoded), "private-") {
		t.Fatal("contents entered measurement receipt")
	}
	items[0].ToolResultBytes["read_file"] = 0
	items[0].ReturnedTools[0] = "modified"
	if p.requestMeasurements()[0].ToolResultBytes["read_file"] == 0 || p.requestMeasurements()[0].ReturnedTools[0] != "read_file" {
		t.Fatal("measurement snapshot mutated retained counters")
	}
	_, total, _ := p.snapshot()
	if total.TotalTokens != usage.TotalTokens {
		t.Fatal("per-request capture changed aggregate accounting")
	}
}

func TestMeasuredProviderRequestStartFailure(t *testing.T) {
	p := &measuredProvider{Provider: testutil.NewMock("measured", testutil.Turn{StreamError: errors.New("secret-error")})}
	if _, err := p.Stream(context.Background(), provider.Request{}); err == nil {
		t.Fatal("start failure was swallowed")
	}
	items := p.requestMeasurements()
	if len(items) != 1 || !items[0].StartFailed || items[0].Usage.TotalTokens != 0 {
		t.Fatal("failed request was omitted or counted as paid usage")
	}
	encoded, _ := json.Marshal(items)
	if strings.Contains(string(encoded), "secret-error") {
		t.Fatal("error text entered measurement receipt")
	}
}

func TestInspectionTraceRetainsToolReturnsBeforeBudgetStop(t *testing.T) {
	measured := &measuredProvider{Provider: testutil.NewMock("no-api", testutil.Turn{})}
	bounded := &feedbackLiveProvider{measuredProvider: measured, callLimit: 1, tokenLimit: 10}
	trace := &inspectionTraceProvider{measuredProvider: measured, stream: bounded.Stream}
	stream, err := trace.Stream(context.Background(), provider.Request{})
	if err != nil {
		t.Fatal(err)
	}
	for range stream {
	}
	request := provider.Request{Tools: []provider.ToolSchema{{Name: "aip_submit_inspection", Parameters: json.RawMessage(`{}`)}}, Messages: []provider.Message{
		{Role: provider.RoleSystem, Content: "private-system"},
		{Role: provider.RoleUser, Content: "private-user"},
		{Role: provider.RoleAssistant, Content: "private-explanation", ReasoningContent: "private-reasoning", ReasoningSignature: "private-signature"},
		{Role: provider.RoleTool, ToolCallID: "actual-01", Name: "read_file", Content: "Tool call ID: actual-01\nobserved synthetic content", ReasoningContent: "private-tool-reasoning", Images: []string{"private-image"}},
		{Role: provider.RoleTool, ToolCallID: "actual-02", Name: "ls", Content: "blocked by current Authority"},
	}}
	if _, err := trace.Stream(context.Background(), request); err == nil {
		t.Fatal("fixture budget refusal was swallowed")
	}
	batches := trace.toolReturnBatches()
	if len(batches) != 1 || len(batches[0]) != 2 || batches[0][0].ID != "actual-01" || batches[0][0].Content != request.Messages[3].Content || batches[0][1].Content != request.Messages[4].Content {
		t.Fatalf("lost actual tool feedback on refusal: %+v", batches)
	}
	encoded, err := json.Marshal(batches)
	if err != nil || strings.Contains(string(encoded), "private-") {
		t.Fatal("private context entered inspection trace")
	}
	batches[0][0].Content = "modified"
	if trace.toolReturnBatches()[0][0].Content != request.Messages[3].Content {
		t.Fatal("trace snapshot changed retained observations")
	}
	request.Tools = nil
	if _, err := trace.Stream(context.Background(), request); err == nil || len(trace.toolReturnBatches()) != 1 {
		t.Fatal("non-inspection input was captured or budget was bypassed")
	}
	if calls, _, _ := measured.snapshot(); calls != 1 {
		t.Fatal("trace issued a provider call after budget refusal")
	}
}

func TestMeasuredProviderDiagnosisPhase(t *testing.T) {
	request := provider.Request{Tools: []provider.ToolSchema{{Name: "aip_submit_repair_diagnosis", Parameters: json.RawMessage(`{}`)}}}
	if got := measureRequest(request); got.Phase != "diagnosis" {
		t.Fatalf("diagnosis counted as implementation: %+v", got)
	}
}

func TestMeasuredProviderCountsUsageUpdatesOncePerRequest(t *testing.T) {
	first := provider.Usage{PromptTokens: 8, CompletionTokens: 3, TotalTokens: 11, CacheHitTokens: 4}
	final := first
	final.FinishReason = "tool_calls"
	p := &measuredProvider{Provider: testutil.NewMock("usage-updates", testutil.Turn{Chunks: []provider.Chunk{
		{Type: provider.ChunkUsage, Usage: &first},
		{Type: provider.ChunkUsage, Usage: &final},
		{Type: provider.ChunkDone},
	}}, testutil.Turn{Usage: &final})}
	for i := 1; i <= 2; i++ {
		stream, err := p.Stream(context.Background(), provider.Request{})
		if err != nil {
			t.Fatal(err)
		}
		for range stream {
		}
		calls, total, _ := p.snapshot()
		items := p.requestMeasurements()
		if calls != i || total.TotalTokens != i*11 || total.PromptTokens != i*8 || total.CacheHitTokens != i*4 || items[i-1].Usage.TotalTokens != 11 || items[i-1].Usage.FinishReason != "tool_calls" {
			t.Fatalf("usage updates must replace one request, not add another: calls=%d total=%+v requests=%+v", calls, total, items)
		}
		if items[0].UsageUpdates != 2 || (i == 2 && items[1].UsageUpdates != 1) {
			t.Fatal("number of usage updates was not retained")
		}
	}
}

func TestPaidFixtureDoesNotInheritGitCheckout(t *testing.T) {
	for _, gitFile := range []bool{false, true} {
		root := t.TempDir()
		checkout := filepath.Join(root, "checkout")
		if err := os.Mkdir(checkout, 0700); err != nil {
			t.Fatal(err)
		}
		git := filepath.Join(checkout, ".git")
		var err error
		if gitFile {
			err = os.WriteFile(git, []byte("gitdir: elsewhere"), 0600)
		} else {
			err = os.Mkdir(git, 0700)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := validateSmokeOutput(filepath.Join(checkout, "output", "not-created")); err == nil {
			t.Fatal("enclosing repository would contaminate fixture commands")
		}
		if err := validateSmokeOutput(filepath.Join(root, "independent", "not-created")); err != nil {
			t.Fatal(err)
		}
	}
}
