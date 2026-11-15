package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/product"
	"reasonix/internal/provider"
	"reasonix/internal/provider/openai"
)

func TestAdmissionStreamPreservesArgumentsAndRejectsIncompleteProposal(t *testing.T) {
	const valid = `{"disposition":"clarify","message":"确认最终结果与边界。","task_contract":{"goal":"让两个入口使用同一规则","observable_results":["规则改变后两个入口一致"],"constraints":["离线","保留路径 C:\\研究\\资料 与引号 \"原文\""],"unresolved_decisions":[]}}`
	for _, tc := range []struct {
		name, arguments, finish string
		terminal, accepted      bool
	}{
		{"fragmented-valid", valid, "tool_calls", true, true},
		{"incomplete-json-with-terminal", valid[:len(valid)-2], "tool_calls", true, false},
		{"transport-interrupted", valid[:len(valid)-2], "", false, false},
		{"complete-json-without-stream-terminal", valid, "", false, false},
		{"two-json-values", valid + ` {}`, "tool_calls", true, false},
		{"unknown-field", `{"disposition":"run","message":"work","unexpected":true}`, "tool_calls", true, false},
		{"complete-json-but-length-limited", valid, "length", true, false},
		{"complete-json-but-content-filtered", valid, "content_filter", true, false},
		{"complete-json-but-repetition-truncated", valid, "repetition_truncation", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestNumber := requests.Add(1)
				arguments, finish, terminal := tc.arguments, tc.finish, tc.terminal
				if requestNumber > 1 {
					arguments, finish, terminal = valid, "tool_calls", true
				}
				var request struct {
					ToolChoice json.RawMessage `json:"tool_choice"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if string(request.ToolChoice) != "" && string(request.ToolChoice) != `"auto"` {
					t.Errorf("admission forced tool choice: %s", request.ToolChoice)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				// One character per tool-argument delta, including split JSON escapes.
				for index, char := range []rune(arguments) {
					function := map[string]any{"arguments": string(char)}
					call := map[string]any{"index": 0, "function": function}
					if index == 0 {
						call["id"], call["type"] = "submit-1", "function"
						function["name"] = "aip_submit_turn"
					}
					data, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
						"delta": map[string]any{"tool_calls": []any{call}},
					}}})
					if err != nil {
						t.Error(err)
						return
					}
					fmt.Fprintf(w, "data: %s\n\n", data)
					w.(http.Flusher).Flush()
				}
				if terminal {
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", finish)
				}
			}))
			defer server.Close()
			backend, err := openai.New(provider.Config{Name: "fixture", Model: "fixture", BaseURL: server.URL, APIKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			measured := &measuredProvider{Provider: backend}
			root, source := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "source.txt"), []byte("unchanged"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			turnHost, err := app.Compose(ctx, app.Options{
				InteractionProvider: measured, ExecutionProvider: measured,
				StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates"),
			})
			if err != nil {
				t.Fatal(err)
			}
			session, err := product.NewSession(product.SessionOptions{
				Host: turnHost, ConversationID: "stream-test", Workspace: source,
				Authority: authority.Selection{Profile: authority.Auto},
			})
			if err != nil {
				t.Fatal(err)
			}
			receipt, submitErr := session.Submit(ctx, product.Turn{RequestID: "first", Text: "Align the intended result before working."})
			if tc.accepted {
				if submitErr != nil || receipt.Disposition != interaction.Clarify || receipt.Understanding == nil || receipt.Understanding.Goal != "让两个入口使用同一规则" {
					t.Fatalf("complete proposal changed: %+v, %v", receipt, submitErr)
				}
			} else if tc.terminal && tc.finish != "tool_calls" {
				if !errors.Is(submitErr, interaction.ErrInteractionFormat) || !strings.Contains(submitErr.Error(), "finish_reason="+tc.finish) || receipt.Understanding != nil {
					t.Fatalf("abnormal terminal response accepted or cause lost: %+v, %v", receipt, submitErr)
				}
			} else if tc.terminal {
				if !errors.Is(submitErr, interaction.ErrInteractionFormat) || receipt.Understanding != nil {
					t.Fatalf("invalid proposal accepted: %+v, %v", receipt, submitErr)
				}
			} else if !errors.Is(submitErr, io.ErrUnexpectedEOF) {
				t.Fatalf("interrupted transport lost cause: %v", submitErr)
			}
			calls := measured.publicToolCalls()
			if tc.terminal {
				if len(calls) != 1 || calls[0].Arguments != tc.arguments {
					t.Fatalf("provider changed public arguments: %+v", calls)
				}
			} else if len(calls) != 0 {
				t.Fatalf("interrupted transport published complete call: %+v", calls)
			}
			history, err := session.History()
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range history {
				if item.RunID != "" || (!tc.accepted && item.Contract != nil) {
					t.Fatalf("invalid proposal acquired task state: %+v", item)
				}
			}
			after, err := treeHash(source)
			if err != nil || before != after || receipt.RunID != "" || requests.Load() != 1 {
				t.Fatalf("admission wrote, ran or retried: receipt=%+v requests=%d error=%v", receipt, requests.Load(), err)
			}
			if tc.accepted {
				return
			}
			// Reconstruction must not retry; only the following explicit user turn may.
			restoredHost, err := app.Compose(ctx, app.Options{
				InteractionProvider: measured, ExecutionProvider: measured,
				StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates"),
			})
			if err != nil {
				t.Fatal(err)
			}
			restored, err := product.NewSession(product.SessionOptions{
				Host: restoredHost, ConversationID: "stream-test", Workspace: source,
				Authority: authority.Selection{Profile: authority.Auto},
			})
			if err != nil || requests.Load() != 1 {
				t.Fatalf("reconstruction retried admission: requests=%d error=%v", requests.Load(), err)
			}
			recovered, err := restored.Submit(ctx, product.Turn{RequestID: "explicit-retry", Text: "Continue aligning the original goal; do not implement yet."})
			if err != nil || recovered.Disposition != interaction.Clarify || recovered.Understanding == nil || recovered.Understanding.Goal != "让两个入口使用同一规则" || recovered.RunID != "" || requests.Load() != 2 {
				t.Fatalf("explicit admission recovery failed: receipt=%+v requests=%d error=%v", recovered, requests.Load(), err)
			}
			after, err = treeHash(source)
			if err != nil || before != after {
				t.Fatalf("admission recovery changed source: %v", err)
			}
		})
	}
}
