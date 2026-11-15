package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
)

type wireResponse struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	Action string          `json:"action"`
	OK     bool            `json:"ok"`
	Data   json.RawMessage `json:"data"`
	Error  string          `json:"error"`
}

type scriptedRequest struct {
	Messages []struct {
		Role       string `json:"role"`
		Content    any    `json:"content"`
		ToolCallID string `json:"tool_call_id"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

func TestCompiledCLIChatUsesOneAIPTurnAndPersistsHistory(t *testing.T) {
	var mu sync.Mutex
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		requestCount++
		mu.Unlock()
		writeToolCall(writer, "chat-result", "aip_submit_turn", `{"disposition":"chat","message":"Hello from AIP."}`)
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	stateRoot, candidateRoot := t.TempDir(), t.TempDir()
	config := writeCLIConfig(t, server.URL)
	turn := `{"id":"turn-1","action":"turn","conversation_id":"conversation-chat","request_id":"request-chat","user_input":"Hello."}` + "\n"
	responses := runAIPBinary(t, binary, config, stateRoot, candidateRoot, turn)
	if len(responses) != 1 || !responses[0].OK || responses[0].Action != "turn" {
		t.Fatalf("turn responses = %+v", responses)
	}
	var receipt host.Receipt
	if err := json.Unmarshal(responses[0].Data, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Chat || receipt.Message != "Hello from AIP." || receipt.RunID != "" {
		t.Fatalf("chat receipt = %+v", receipt)
	}
	mu.Lock()
	calls := requestCount
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("provider requests = %d, want 1", calls)
	}
	runs, err := state.NewStore(stateRoot).ListRunIDs(t.Context())
	if err != nil || len(runs) != 0 {
		t.Fatalf("chat created Runs: %v, %v", runs, err)
	}

	historyCommand := `{"id":"history-1","action":"history","conversation_id":"conversation-chat"}` + "\n"
	historyResponses := runAIPBinary(t, binary, config, stateRoot, candidateRoot, historyCommand)
	if len(historyResponses) != 1 || !historyResponses[0].OK {
		t.Fatalf("history responses = %+v", historyResponses)
	}
	var history []interaction.HistoryItem
	if err := json.Unmarshal(historyResponses[0].Data, &history); err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].UserInput != "Hello." || history[0].Message != "Hello from AIP." {
		t.Fatalf("history = %+v", history)
	}
}

func TestCompiledHumanCLIUsesAIPProductSession(t *testing.T) {
	var mu sync.Mutex
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		requestCount++
		mu.Unlock()
		writeToolCall(writer, "chat-result", "aip_submit_turn", `{"disposition":"chat","message":"Hello from the AIP product."}`)
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	command := exec.Command(binary,
		"run",
		"--config", writeCLIConfig(t, server.URL),
		"--state-root", t.TempDir(),
		"--candidate-root", t.TempDir(),
		"--conversation", "conversation-human-cli",
		"Hello.",
	)
	command.Env = append(os.Environ(), "AIP_CLI_TEST_KEY=test-key")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run aip product CLI: %v\nstderr:\n%s\nstdout:\n%s", err, stderr.String(), stdout.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "Hello from the AIP product." {
		t.Fatalf("stdout = %q", got)
	}
	if strings.Contains(stderr.String(), "Controller") || strings.Contains(stderr.String(), "Reasonix") {
		t.Fatalf("legacy product leaked into stderr: %s", stderr.String())
	}
	mu.Lock()
	calls := requestCount
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("provider requests = %d, want 1", calls)
	}
}

func TestCompiledInteractiveCLIKeepsOneAIPConversation(t *testing.T) {
	var mu sync.Mutex
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		requestCount++
		call := requestCount
		mu.Unlock()
		writeToolCall(writer, fmt.Sprintf("chat-%d", call), "aip_submit_turn", fmt.Sprintf(`{"disposition":"chat","message":"reply-%d"}`, call))
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	stateRoot := t.TempDir()
	command := exec.Command(binary,
		"chat",
		"--config", writeCLIConfig(t, server.URL),
		"--state-root", stateRoot,
		"--candidate-root", t.TempDir(),
		"--conversation", "conversation-interactive-cli",
	)
	command.Stdin = strings.NewReader("first\nsecond\n/exit\n")
	command.Env = append(os.Environ(), "AIP_CLI_TEST_KEY=test-key")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run AIP chat: %v\nstderr:\n%s\nstdout:\n%s", err, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "reply-1") || !strings.Contains(stdout.String(), "reply-2") {
		t.Fatalf("chat output = %q", stdout.String())
	}
	mu.Lock()
	calls := requestCount
	mu.Unlock()
	if calls != 2 {
		t.Fatalf("provider requests = %d, want 2", calls)
	}
	conversationDirectory := filepath.Join(stateRoot, "conversations")
	entries, err := os.ReadDir(conversationDirectory)
	identities := map[string]struct{}{}
	for _, entry := range entries {
		identities[strings.SplitN(entry.Name(), ".", 2)[0]] = struct{}{}
	}
	if err != nil || len(identities) != 1 {
		t.Fatalf("persisted conversations = %v, %v", entries, err)
	}
}

func TestCompiledCLIInspectsWordBeforeRunAndProducesCandidate(t *testing.T) {
	workspace := t.TempDir()
	word := filepath.Join(t.TempDir(), "training-requirements.docx")
	writeCLIDOCX(t, word, "Create the training marker")
	var mu sync.Mutex
	var stages []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "read", http.StatusBadRequest)
			return
		}
		var call scriptedRequest
		if err := json.Unmarshal(body, &call); err != nil {
			http.Error(writer, "decode", http.StatusBadRequest)
			return
		}
		switch {
		case hasScriptedTool(call, "aip_submit_turn"):
			if hasToolResult(call) {
				mu.Lock()
				stages = append(stages, "interaction-run")
				mu.Unlock()
				writeToolCall(writer, "run-result", "aip_submit_turn", `{"disposition":"run","message":"I will create and verify the requested training marker for review.","task_contract":{"goal":"Create the requested training marker","observable_results":["result.txt contains trained"],"candidate_only":true}}`)
				return
			}
			mu.Lock()
			stages = append(stages, "interaction-inspect")
			mu.Unlock()
			writeToolCall(writer, "inspect-word", "inspect_artifact", fmt.Sprintf(`{"path":%q}`, word))
		case hasScriptedTool(call, "aip_submit_inspection"):
			if hasToolResult(call) {
				mu.Lock()
				stages = append(stages, "verification-result")
				mu.Unlock()
				writeToolCall(writer, "inspection-result", "aip_submit_inspection", `{"findings":[{"id":"result","condition":"result.txt contains trained","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The inspected candidate contains trained.","observation_ids":["verify-read"]}]}`)
				return
			}
			mu.Lock()
			stages = append(stages, "verification-read")
			mu.Unlock()
			writeToolCall(writer, "verify-read", "read_file", `{"path":"result.txt"}`)
		default:
			if hasToolResult(call, "write-result") {
				mu.Lock()
				stages = append(stages, "execution-finished")
				mu.Unlock()
				writeText(writer, "The candidate is ready for independent verification.")
				return
			}
			mu.Lock()
			stages = append(stages, "execution-write")
			mu.Unlock()
			writeToolCall(writer, "write-result", "write_file", `{"path":"result.txt","content":"trained\n"}`)
		}
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	stateRoot, candidateRoot := t.TempDir(), t.TempDir()
	config := writeCLIConfig(t, server.URL)
	command := fmt.Sprintf(`{"id":"task-1","action":"turn","conversation_id":"conversation-task","request_id":"request-task","user_input":"Read the Word attachment and complete the task. Keep the result for review; do not apply it yet.","workspace":%q,"inputs":[{"path":%q,"media_type":"application/vnd.openxmlformats-officedocument.wordprocessingml.document"}],"authority_profile":"auto"}`, workspace, word) + "\n"
	responses := runAIPBinary(t, binary, config, stateRoot, candidateRoot, command)
	if len(responses) != 1 || !responses[0].OK {
		t.Fatalf("task responses = %+v", responses)
	}
	var receipt host.Receipt
	if err := json.Unmarshal(responses[0].Data, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.RunID == "" || receipt.View == nil || receipt.View.Candidate == "" || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("task receipt = %+v", receipt)
	}
	data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, "result.txt"))
	if err != nil || string(data) != "trained\n" {
		t.Fatalf("candidate result = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("source workspace was modified: %v", err)
	}
	applyCommand := fmt.Sprintf(`{"id":"apply-1","action":"apply_delivery","conversation_id":%q,"run_id":%q,"delivery_id":%q}`, receipt.ConversationID, receipt.RunID, receipt.DeliveryID) + "\n"
	applyResponses := runAIPBinary(t, binary, config, stateRoot, candidateRoot, applyCommand)
	if len(applyResponses) != 1 || !applyResponses[0].OK {
		t.Fatalf("apply responses = %+v", applyResponses)
	}
	var applied host.Receipt
	if err := json.Unmarshal(applyResponses[0].Data, &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Delivery != outcome.Delivered {
		t.Fatalf("applied receipt = %+v", applied)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "result.txt")); err != nil || string(data) != "trained\n" {
		t.Fatalf("applied source result = %q, %v", data, err)
	}
	statusCommand := fmt.Sprintf(`{"id":"delivery-status-1","action":"delivery_status","conversation_id":%q,"run_id":%q,"delivery_id":%q}`, receipt.ConversationID, receipt.RunID, receipt.DeliveryID) + "\n"
	statusResponses := runAIPBinary(t, binary, config, stateRoot, candidateRoot, statusCommand)
	if len(statusResponses) != 1 || !statusResponses[0].OK {
		t.Fatalf("delivery status after restart = %+v", statusResponses)
	}
	var restored host.Receipt
	if err := json.Unmarshal(statusResponses[0].Data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Delivery != outcome.Delivered || restored.DeliveryID != receipt.DeliveryID {
		t.Fatalf("restored Delivery = %+v", restored)
	}
	mu.Lock()
	gotStages := append([]string(nil), stages...)
	mu.Unlock()
	wantStages := []string{"interaction-inspect", "interaction-run", "execution-write", "execution-finished", "verification-read", "verification-result"}
	if strings.Join(gotStages, ",") != strings.Join(wantStages, ",") {
		t.Fatalf("stages = %v, want %v", gotStages, wantStages)
	}
}

func TestCompiledCLIRunsIndependentConversationsConcurrently(t *testing.T) {
	var mu sync.Mutex
	active, maximum, entered := 0, 0, 0
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		active++
		entered++
		if active > maximum {
			maximum = active
		}
		if entered == 2 {
			once.Do(func() { close(release) })
		}
		mu.Unlock()
		select {
		case <-release:
		case <-request.Context().Done():
			return
		}
		mu.Lock()
		active--
		mu.Unlock()
		writeToolCall(writer, "parallel", "aip_submit_turn", `{"disposition":"chat","message":"parallel"}`)
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	commands := strings.Join([]string{
		`{"id":"left","action":"turn","conversation_id":"conversation-left","request_id":"left-1","user_input":"parallel left"}`,
		`{"id":"right","action":"turn","conversation_id":"conversation-right","request_id":"right-1","user_input":"parallel right"}`,
	}, "\n") + "\n"
	responses := runAIPBinary(t, binary, writeCLIConfig(t, server.URL), t.TempDir(), t.TempDir(), commands)
	if len(responses) != 2 || !responses[0].OK || !responses[1].OK {
		t.Fatalf("parallel responses = %+v", responses)
	}
	mu.Lock()
	gotMaximum := maximum
	mu.Unlock()
	if gotMaximum != 2 {
		t.Fatalf("maximum concurrent provider calls = %d, want 2", gotMaximum)
	}
}

func TestCompiledCLIStopsActualCommandAndContinuesSameRunAfterRestart(t *testing.T) {
	workspace := t.TempDir()
	var mu sync.Mutex
	executionEntries := 0
	restoredCommand := false
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var call scriptedRequest
		_ = json.Unmarshal(body, &call)
		switch {
		case hasScriptedTool(call, "aip_submit_turn"):
			writeToolCall(writer, "run", "aip_submit_turn", `{"disposition":"run","message":"I will create and verify the marker.","task_contract":{"goal":"Create a completion marker","observable_results":["done.txt contains done"]}}`)
		case hasScriptedTool(call, "aip_submit_inspection"):
			if hasToolResult(call) {
				writeToolCall(writer, "finding", "aip_submit_inspection", `{"findings":[{"id":"done","condition":"Create a marker after a long managed step.","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The candidate marker contains done after the stopped managed step and explicit continuation.","observation_ids":["verify"]}]}`)
			} else {
				writeToolCall(writer, "verify", "read_file", `{"path":"done.txt"}`)
			}
		default:
			if hasToolResult(call, "write-done") {
				writeText(writer, "Ready for independent verification.")
				return
			}
			mu.Lock()
			executionEntries++
			entry := executionEntries
			if entry > 1 {
				restoredCommand = hasToolResult(call, "long-command")
			}
			mu.Unlock()
			if entry == 1 {
				writeToolCall(writer, "long-command", "bash", `{"command":"powershell.exe -NoProfile -NonInteractive -Command \"Set-Content -LiteralPath command-started.txt -Value started; Start-Sleep -Seconds 60\""}`)
			} else {
				writeToolCall(writer, "write-done", "write_file", `{"path":"done.txt","content":"done\n"}`)
			}
		}
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	config := writeCLIConfig(t, server.URL)
	stateRoot, candidateRoot := t.TempDir(), t.TempDir()
	first := startAIPBinary(t, binary, config, stateRoot, candidateRoot)
	first.send(t, `{"id":"subscribe","action":"subscribe","conversation_id":"conversation-stop"}`)
	if response := first.waitResponse(t, "subscribe"); !response.OK {
		t.Fatalf("subscribe = %+v", response)
	}
	first.send(t, fmt.Sprintf(`{"id":"turn","action":"turn","conversation_id":"conversation-stop","request_id":"request-stop","user_input":"Create a marker after a long managed step.","workspace":%q,"authority_profile":"auto"}`, workspace))
	started := first.waitEvent(t, "tool_started")
	if started.RunID == "" {
		t.Fatalf("execution event = %+v", started)
	}
	marker := filepath.Join(candidateRoot, started.RunID, "candidates", started.RunID, "attempt-0001", "workspace", "command-started.txt")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("managed command did not create %s", marker)
		}
		time.Sleep(25 * time.Millisecond)
	}
	first.send(t, fmt.Sprintf(`{"id":"stop","action":"stop","conversation_id":"conversation-stop","run_id":%q}`, started.RunID))
	if response := first.waitResponse(t, "stop"); !response.OK {
		t.Fatalf("stop = %+v", response)
	}
	stoppedResponse := first.waitResponse(t, "turn")
	var stopped host.Receipt
	if err := json.Unmarshal(stoppedResponse.Data, &stopped); err != nil {
		t.Fatal(err)
	}
	if stopped.RunID != started.RunID || stopped.RunStatus != "blocked" {
		t.Fatalf("stopped receipt = %+v", stopped)
	}
	first.close(t)

	second := startAIPBinary(t, binary, config, stateRoot, candidateRoot)
	second.send(t, fmt.Sprintf(`{"id":"wrong-continue","action":"continue","conversation_id":"another-conversation","request_id":"request-wrong-continue","run_id":%q}`, started.RunID))
	if response := second.waitResponse(t, "wrong-continue"); response.OK || !strings.Contains(response.Error, "another conversation") {
		t.Fatalf("cross-conversation continuation = %+v", response)
	}
	second.send(t, fmt.Sprintf(`{"id":"wrong-status","action":"status","conversation_id":"another-conversation","run_id":%q}`, started.RunID))
	if response := second.waitResponse(t, "wrong-status"); response.OK || !strings.Contains(response.Error, "another conversation") {
		t.Fatalf("cross-conversation status = %+v", response)
	}
	second.send(t, fmt.Sprintf(`{"id":"wrong-candidate","action":"candidate","conversation_id":"another-conversation","run_id":%q}`, started.RunID))
	if response := second.waitResponse(t, "wrong-candidate"); response.OK || !strings.Contains(response.Error, "another conversation") {
		t.Fatalf("cross-conversation candidate = %+v", response)
	}
	second.send(t, fmt.Sprintf(`{"id":"continue","action":"continue","conversation_id":"conversation-stop","request_id":"request-continue","run_id":%q}`, started.RunID))
	continuedResponse := second.waitResponse(t, "continue")
	if !continuedResponse.OK {
		t.Fatalf("continue = %+v", continuedResponse)
	}
	var continued host.Receipt
	if err := json.Unmarshal(continuedResponse.Data, &continued); err != nil {
		t.Fatal(err)
	}
	if continued.RunID != started.RunID || continued.RunStatus != "completed" || continued.View == nil || continued.View.Candidate == "" {
		t.Fatalf("continued receipt = %+v", continued)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "done.txt")); err != nil || string(data) != "done\n" || continued.Delivery != "delivered" {
		t.Fatalf("CLI did not apply completed automatic work: %q, %v, %+v", data, err, continued)
	}
	if data, err := os.ReadFile(filepath.Join(continued.View.Candidate, "done.txt")); err != nil || string(data) != "done\n" {
		t.Fatalf("continued candidate = %q, %v", data, err)
	}
	mu.Lock()
	restored := restoredCommand
	mu.Unlock()
	if !restored {
		t.Fatal("compiled CLI continuation discarded the interrupted command result")
	}
	second.send(t, fmt.Sprintf(`{"id":"status","action":"status","conversation_id":"conversation-stop","run_id":%q}`, started.RunID))
	if response := second.waitResponse(t, "status"); !response.OK {
		t.Fatalf("status = %+v", response)
	}
	second.send(t, fmt.Sprintf(`{"id":"candidate","action":"candidate","conversation_id":"conversation-stop","run_id":%q}`, started.RunID))
	response := second.waitResponse(t, "candidate")
	var candidate struct {
		Path     string `json:"candidate"`
		Delivery string `json:"delivery"`
	}
	if err := json.Unmarshal(response.Data, &candidate); err != nil {
		t.Fatal(err)
	}
	if !response.OK || candidate.Path != continued.View.Candidate || candidate.Delivery != string(continued.Delivery) {
		t.Fatalf("candidate = %+v", response)
	}
	second.close(t)
}

func TestCompiledCLIApprovalIsCorrelatedAndResumesSameToolCall(t *testing.T) {
	workspace := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var call scriptedRequest
		_ = json.Unmarshal(body, &call)
		switch {
		case hasScriptedTool(call, "aip_submit_turn"):
			writeToolCall(writer, "run", "aip_submit_turn", `{"disposition":"run","message":"I will create the approved marker.","task_contract":{"goal":"Create an approved marker","observable_results":["approved.txt exists"]}}`)
		case hasScriptedTool(call, "aip_submit_inspection"):
			if hasToolResult(call) {
				writeToolCall(writer, "finding", "aip_submit_inspection", `{"findings":[{"id":"approved","condition":"approved.txt exists","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The file is present.","observation_ids":["verify"]}]}`)
			} else {
				writeToolCall(writer, "verify", "read_file", `{"path":"approved.txt"}`)
			}
		default:
			if hasToolResult(call) {
				writeText(writer, "Ready.")
			} else {
				writeToolCall(writer, "write", "write_file", `{"path":"approved.txt","content":"approved\n"}`)
			}
		}
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	process := startAIPBinary(t, binary, writeCLIConfig(t, server.URL), t.TempDir(), t.TempDir())
	process.send(t, `{"id":"subscribe","action":"subscribe","conversation_id":"conversation-approval"}`)
	_ = process.waitResponse(t, "subscribe")
	turn := fmt.Sprintf(`{"id":"turn","action":"turn","conversation_id":"conversation-approval","request_id":"request-approval","user_input":"Create the marker.","workspace":%q,"authority_profile":"custom","custom_authority":{"tool_mode":"ask","capabilities":["READ_LOCAL","DISCLOSE_TO_MODEL","WRITE_OR_DELETE","EXECUTE_LOCAL_PROCESS","UNCONFINED_HOST_PROCESS"],"read_roots":[%q],"disclosure_roots":[%q]}}`, workspace, workspace, workspace)
	process.send(t, turn)
	approval := process.waitEvent(t, "approval_requested")
	if approval.ApprovalID == "" || approval.Approval == nil || approval.Approval.ToolName != "write_file" || filepath.Base(approval.Approval.Path) != "approved.txt" {
		t.Fatalf("approval event = %+v action=%+v", approval, approval.Approval)
	}
	process.send(t, `{"id":"pending","action":"approvals","conversation_id":"conversation-approval"}`)
	pendingResponse := process.waitResponse(t, "pending")
	var pending []host.PendingApproval
	if !pendingResponse.OK || json.Unmarshal(pendingResponse.Data, &pending) != nil || len(pending) != 1 || filepath.Base(pending[0].Action.Path) != "approved.txt" {
		t.Fatalf("pending approvals = %+v data=%s", pendingResponse, pendingResponse.Data)
	}
	process.send(t, fmt.Sprintf(`{"id":"wrong","action":"approval","conversation_id":"another-conversation","approval_id":%q,"allow":true}`, approval.ApprovalID))
	if response := process.waitResponse(t, "wrong"); response.OK || !strings.Contains(response.Error, "another conversation") {
		t.Fatalf("cross-conversation approval = %+v", response)
	}
	process.send(t, fmt.Sprintf(`{"id":"allow","action":"approval","conversation_id":"conversation-approval","approval_id":%q,"allow":true}`, approval.ApprovalID))
	if response := process.waitResponse(t, "allow"); !response.OK {
		t.Fatalf("approval = %+v", response)
	}
	if response := process.waitResponse(t, "turn"); !response.OK {
		t.Fatalf("approved turn = %+v", response)
	}
	process.close(t)
}

func TestCompiledCLIConfirmsCurrentUnderstandingBeforeRun(t *testing.T) {
	workspace := t.TempDir()
	inputPath := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(inputPath, []byte("Confirm the existing marker."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "marker.txt"), []byte("ready\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	interactionCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var call scriptedRequest
		_ = json.Unmarshal(body, &call)
		switch {
		case hasScriptedTool(call, "aip_submit_turn"):
			mu.Lock()
			interactionCalls++
			callNumber := interactionCalls
			mu.Unlock()
			if callNumber == 1 {
				writeToolCall(writer, "clarify", "aip_submit_turn", `{"disposition":"clarify","message":"I understand the requested result; please confirm it.","task_contract":{"goal":"Confirm the existing marker","observable_results":["marker.txt contains ready"],"unresolved_decisions":[]}}`)
			} else {
				writeToolCall(writer, "run", "aip_submit_turn", `{"disposition":"run","message":"I will verify the confirmed marker.","task_contract":{"goal":"Confirm the existing marker","observable_results":["marker.txt contains ready"]}}`)
			}
		case hasScriptedTool(call, "aip_submit_inspection"):
			if hasToolResult(call) {
				writeToolCall(writer, "finding", "aip_submit_inspection", `{"findings":[{"id":"marker","condition":"marker.txt contains ready","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The candidate marker contains ready.","observation_ids":["verify"]}]}`)
			} else {
				writeToolCall(writer, "verify", "read_file", `{"path":"marker.txt"}`)
			}
		default:
			writeText(writer, "Ready for independent verification.")
		}
	}))
	defer server.Close()

	binary := buildAIPBinary(t)
	stateRoot, candidateRoot := t.TempDir(), t.TempDir()
	process := startAIPBinary(t, binary, writeCLIConfig(t, server.URL), stateRoot, candidateRoot)
	process.send(t, fmt.Sprintf(`{"id":"clarify","action":"turn","conversation_id":"conversation-confirm","request_id":"request-clarify","user_input":"Please confirm the marker task before starting.","workspace":%q,"authority_profile":"protected","inputs":[{"path":%q}]}`, workspace, inputPath))
	clarifyResponse := process.waitResponse(t, "clarify")
	var clarification host.Receipt
	if err := json.Unmarshal(clarifyResponse.Data, &clarification); err != nil {
		t.Fatal(err)
	}
	if !clarifyResponse.OK || clarification.Disposition != interaction.Clarify || clarification.UnderstandingID == "" {
		t.Fatalf("clarification = %+v", clarification)
	}
	if len(clarification.Inputs) != 1 || clarification.Inputs[0].Path != inputPath {
		t.Fatalf("confirmation lost explicit input: %+v", clarification)
	}
	if runs, err := state.NewStore(stateRoot).ListRunIDs(t.Context()); err != nil || len(runs) != 0 {
		t.Fatalf("work started before confirmation: %v, %v", runs, err)
	}
	process.send(t, fmt.Sprintf(`{"id":"confirm","action":"confirm","conversation_id":"conversation-confirm","request_id":"request-confirm","user_input":"Yes, continue with that understanding.","in_reply_to_turn_id":%q,"understanding_id":%q,"workspace":%q,"authority_profile":"protected","inputs":[{"path":%q}]}`, clarification.TurnID, clarification.UnderstandingID, workspace, clarification.Inputs[0].Path))
	confirmResponse := process.waitResponse(t, "confirm")
	var confirmed host.Receipt
	if err := json.Unmarshal(confirmResponse.Data, &confirmed); err != nil {
		t.Fatal(err)
	}
	if !confirmResponse.OK || confirmed.RunID == "" || confirmed.RunStatus != "completed" {
		t.Fatalf("confirmed Run = %+v, response=%+v", confirmed, confirmResponse)
	}
	mu.Lock()
	defer mu.Unlock()
	if interactionCalls != 1 {
		t.Fatalf("confirmation reinterpreted goal: %d calls", interactionCalls)
	}
	process.close(t)
}

func TestCompiledCLICreatesAndOpensConversationHandles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "provider must not be called", http.StatusInternalServerError)
	}))
	defer server.Close()
	binary := buildAIPBinary(t)
	commands := `{"id":"create","action":"create_conversation"}` + "\n" +
		`{"id":"open","action":"open_conversation","conversation_id":"conversation-existing"}` + "\n"
	responses := runAIPBinary(t, binary, writeCLIConfig(t, server.URL), t.TempDir(), t.TempDir(), commands)
	if len(responses) != 2 {
		t.Fatalf("responses = %+v", responses)
	}
	for _, response := range responses {
		if !response.OK {
			t.Fatalf("conversation action = %+v", response)
		}
	}
}

type runningAIP struct {
	stdin   io.WriteCloser
	lines   chan wireResponse
	errors  chan error
	done    chan error
	cmd     *exec.Cmd
	pending []wireResponse
}

func startAIPBinary(t *testing.T, binary, config, stateRoot, candidateRoot string) *runningAIP {
	t.Helper()
	command := exec.Command(binary, "serve", "--config", config, "--state-root", stateRoot, "--candidate-root", candidateRoot)
	command.Env = append(os.Environ(), "AIP_CLI_TEST_KEY=test-key")
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	process := &runningAIP{stdin: stdin, lines: make(chan wireResponse, 64), errors: make(chan error, 1), done: make(chan error, 1), cmd: command}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var line wireResponse
			if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
				process.errors <- fmt.Errorf("decode %q: %w", scanner.Text(), err)
				return
			}
			process.lines <- line
		}
		if err := scanner.Err(); err != nil {
			process.errors <- err
		}
	}()
	go func() {
		err := command.Wait()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, stderr.String())
		}
		process.done <- err
	}()
	t.Cleanup(func() {
		if command.Process != nil {
			_ = command.Process.Kill()
		}
	})
	return process
}

func (process *runningAIP) send(t *testing.T, value string) {
	t.Helper()
	if _, err := io.WriteString(process.stdin, value+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (process *runningAIP) waitResponse(t *testing.T, id string) wireResponse {
	t.Helper()
	return process.waitMatching(t, func(line wireResponse) bool {
		return line.Type == "response" && line.ID == id
	})
}

func (process *runningAIP) waitEvent(t *testing.T, kind host.EventKind) host.Event {
	t.Helper()
	line := process.waitMatching(t, func(line wireResponse) bool {
		if line.Type != "event" {
			return false
		}
		var event host.Event
		if err := json.Unmarshal(line.Data, &event); err != nil {
			return false
		}
		return event.Kind == kind
	})
	var event host.Event
	if err := json.Unmarshal(line.Data, &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func (process *runningAIP) waitMatching(t *testing.T, matches func(wireResponse) bool) wireResponse {
	t.Helper()
	for index, line := range process.pending {
		if matches(line) {
			process.pending = append(process.pending[:index], process.pending[index+1:]...)
			return line
		}
	}
	for {
		line := process.waitLine(t)
		if matches(line) {
			return line
		}
		process.pending = append(process.pending, line)
	}
}

func (process *runningAIP) waitLine(t *testing.T) wireResponse {
	t.Helper()
	select {
	case line := <-process.lines:
		return line
	case err := <-process.errors:
		t.Fatal(err)
	case err := <-process.done:
		t.Fatalf("AIP exited early: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for AIP output; pending=%+v", process.pending)
	}
	return wireResponse{}
}

func (process *runningAIP) close(t *testing.T) {
	t.Helper()
	if err := process.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-process.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		_ = process.cmd.Process.Kill()
		t.Fatal("AIP did not exit after input closed")
	}
}

func buildAIPBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	name := "aip"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	output := filepath.Join(t.TempDir(), name)
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	command := exec.Command(goTool, "build", "-ldflags", "-X main.version=test-alpha -X main.revision=test-revision", "-o", output, "./cmd/aip")
	command.Dir = root
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build aip: %v\n%s", err, data)
	}
	return output
}

func writeCLIConfig(t *testing.T, baseURL string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aip.toml")
	content := fmt.Sprintf("default_model = 'local/test'\n[[providers]]\nname = 'local'\nkind = 'openai'\nbase_url = '%s/v1'\nmodel = 'test'\napi_key_env = 'AIP_CLI_TEST_KEY'\n", baseURL)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runAIPBinary(t *testing.T, binary, config, stateRoot, candidateRoot, input string) []wireResponse {
	t.Helper()
	// These pre-existing scripts include independent-inspection responses.
	command := exec.Command(binary, "serve", "--verify", "--config", config, "--state-root", stateRoot, "--candidate-root", candidateRoot)
	command.Stdin = strings.NewReader(input)
	command.Env = append(os.Environ(), "AIP_CLI_TEST_KEY=test-key")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run aip: %v\nstderr:\n%s\nstdout:\n%s", err, stderr.String(), stdout.String())
	}
	var responses []wireResponse
	scanner := bufio.NewScanner(bytes.NewReader(stdout.Bytes()))
	for scanner.Scan() {
		var response wireResponse
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
			t.Fatalf("decode output %q: %v", scanner.Text(), err)
		}
		if response.Type == "response" {
			responses = append(responses, response)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return responses
}

func hasScriptedTool(request scriptedRequest, name string) bool {
	for _, candidate := range request.Tools {
		if candidate.Function.Name == name {
			return true
		}
	}
	return false
}

func hasToolResult(request scriptedRequest, callID ...string) bool {
	for _, message := range request.Messages {
		if message.Role == "tool" && (len(callID) == 0 || message.ToolCallID == callID[0]) {
			return true
		}
	}
	return false
}

func writeToolCall(writer http.ResponseWriter, id, name, arguments string) {
	writer.Header().Set("Content-Type", "text/event-stream")
	payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{
		"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": arguments},
	}}}}}})
	fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", payload)
}

func writeText(writer http.ResponseWriter, value string) {
	writer.Header().Set("Content-Type", "text/event-stream")
	payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": value}}}})
	fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", payload)
}

func writeCLIDOCX(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	entry, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(entry, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:body></w:document>`, text); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCompiledCLIVersionIncludesBuildIdentity(t *testing.T) {
	binary := buildAIPBinary(t)
	command := exec.Command(binary, "version")
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(output)) != "AIP test-alpha (test-revision)" {
		t.Fatalf("version = %q", output)
	}
}
