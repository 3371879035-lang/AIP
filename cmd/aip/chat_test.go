package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/product"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func TestInteractiveChatAcceptsRunningInputAndStop(t *testing.T) {
	for _, command := range []string{"stop", "cancel"} {
		t.Run(command, func(t *testing.T) { interactiveChatInputAndTermination(t, command) })
	}
}

func interactiveChatInputAndTermination(t *testing.T, command string) {
	serverDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request scriptedRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if hasScriptedTool(request, "aip_submit_turn") {
			writeToolCall(w, "intent", "aip_submit_turn", `{"disposition":"run","message":"Create the requested marker.","task_contract":{"goal":"Create marker.txt","observable_results":["marker.txt exists"]}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Working.\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-serverDone:
		}
	}))
	t.Cleanup(func() { close(serverDone); server.Close() })
	binary := buildAIPBinary(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	configuration, stateRoot, candidates := writeCLIConfig(t, server.URL), t.TempDir(), t.TempDir()
	cmd := exec.CommandContext(ctx, binary, "chat", "--config", configuration, "--state-root", stateRoot, "--candidate-root", candidates, "--workspace", t.TempDir(), "--conversation", "interactive-stop")
	cmd.Env = append(os.Environ(), "AIP_CLI_TEST_KEY=test-key")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	t.Cleanup(func() { input.Close(); cancel(); <-done })
	var seen []string
	waitFor := func(want string) {
		t.Helper()
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("chat ended before %q: %v", want, seen)
				}
				seen = append(seen, line)
				if strings.Contains(line, want) {
					return
				}
			case <-ctx.Done():
				t.Fatalf("chat cannot accept input while running; waiting for %q: %v", want, seen)
			}
		}
	}
	_, _ = io.WriteString(input, "Create marker.txt.\n")
	waitFor("正在执行")
	_, _ = io.WriteString(input, "Preserve the original data.\n")
	waitFor("已保存补充")
	_, _ = fmt.Fprintf(input, "/%s\n", command)
	if command == "cancel" {
		waitFor("Run: cancelled")
	} else {
		waitFor("Run: blocked")
	}
	_, _ = io.WriteString(input, "/exit\n")
	<-done
	if waitErr != nil {
		t.Fatalf("chat failed: %v: %s", waitErr, stderr.String())
	}
	responses := runAIPBinary(t, binary, configuration, stateRoot, candidates, `{"id":"history","action":"history","conversation_id":"interactive-stop"}`+"\n")
	var history []interaction.HistoryItem
	if len(responses) != 1 || json.Unmarshal(responses[0].Data, &history) != nil {
		t.Fatal("saved chat history was not readable")
	}
	found := false
	for _, item := range history {
		found = found || strings.Contains(item.UserInput, "Preserve the original data.")
	}
	if !found {
		t.Fatal("stopping work lost the accepted user input")
	}
}

func TestNoArgumentsStartsConversationWithoutCallingModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("opening or closing an empty conversation called the model")
		http.Error(w, "unrequested model call", http.StatusBadRequest)
	}))
	defer server.Close()
	home := t.TempDir()
	t.Setenv("REASONIX_HOME", home)
	t.Setenv("AIP_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	data, err := os.ReadFile(writeCLIConfig(t, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("AIP_CLI_TEST_KEY=test-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), nil, strings.NewReader("/exit\n"), &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "AIP conversation") {
		t.Fatalf("default entry code=%d, stdout=%s, stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestChatApprovalWhileExecutionIsWaiting(t *testing.T) {
	for _, decision := range []string{"approve", "deny", "eof"} {
		t.Run(decision, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			source, candidates := t.TempDir(), t.TempDir()
			h, err := aipapp.Compose(ctx, aipapp.Options{
				InteractionProvider: testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "intent", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Create the requested marker.","task_contract":{"goal":"Create approved.txt","observable_results":["approved.txt exists"]}}`}}}),
				ExecutionProvider:   testutil.NewMock("work", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"approved.txt","content":"approved"}`}}}, testutil.Turn{Text: "Work returned."}),
				Harness:             composeHarness{}, StateRoot: t.TempDir(), CandidateRoot: candidates,
			})
			if err != nil {
				t.Fatal(err)
			}
			policy := permission.New("ask", nil, nil, nil)
			session, err := product.NewSession(product.SessionOptions{Host: h, Workspace: source, Authority: authority.Selection{Profile: authority.Custom, Custom: &authority.Scope{
				ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete}, ReadRoots: []string{source}, DisclosureRoots: []string{source},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			input, send := io.Pipe()
			output, publish := io.Pipe()
			defer input.Close()
			defer send.Close()
			defer output.Close()
			defer publish.Close()
			lines := make(chan string, 32)
			go func() {
				scanner := bufio.NewScanner(output)
				for scanner.Scan() {
					lines <- scanner.Text()
				}
			}()
			done := make(chan int, 1)
			var stderr bytes.Buffer
			go func() { done <- chatSession(ctx, session, input, publish, &stderr) }()
			_, _ = io.WriteString(send, "Create approved.txt.\n")
			answered := false
			var code int
		wait:
			for {
				select {
				case line := <-lines:
					if strings.HasPrefix(line, "需要授权 ") && !answered {
						answered = true
						id := strings.TrimSuffix(strings.Fields(line)[1], ":")
						if decision == "eof" {
							send.Close()
						} else {
							_, _ = fmt.Fprintf(send, "/%s %s\n", decision, id)
						}
					}
					if strings.HasPrefix(line, "Run:") {
						send.Close()
					}
				case code = <-done:
					break wait
				case <-ctx.Done():
					t.Fatal("approval could not be answered during the active turn")
				}
			}
			if !answered || (decision == "eof" && code != 1) || (decision != "eof" && code != 0) {
				t.Fatalf("approval=%v, code=%d: %s", answered, code, stderr.String())
			}
			written := false
			err = filepath.WalkDir(candidates, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				written = written || (!entry.IsDir() && entry.Name() == "approved.txt")
				return nil
			})
			if err != nil || written != (decision == "approve") {
				t.Fatalf("approval did not govern the actual write: written=%v, %v", written, err)
			}
		})
	}
}
