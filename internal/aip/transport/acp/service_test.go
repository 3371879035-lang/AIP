package acp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/product"
	acp "reasonix/internal/aip/transport/acp"
)

type fakeSession struct {
	id         string
	mu         sync.Mutex
	turns      []product.Turn
	continued  []string
	inspected  []string
	deliveries [][2]string
}

func (session *fakeSession) ConversationID() string { return session.id }
func (session *fakeSession) Submit(_ context.Context, turn product.Turn) (host.Receipt, error) {
	session.mu.Lock()
	session.turns = append(session.turns, turn)
	session.mu.Unlock()
	return host.Receipt{ConversationID: session.id, TurnID: "turn-1", Disposition: interaction.Chat, Message: "AIP reply"}, nil
}
func (session *fakeSession) Verify(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{ConversationID: session.id, RunID: "run-1", Message: "verified"}, nil
}
func (session *fakeSession) Continue(context.Context, string, string) (host.Receipt, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	session.continued = append(session.continued, "run-1")
	return host.Receipt{ConversationID: session.id, RunID: "run-1", Message: "continued"}, nil
}
func (session *fakeSession) Subscribe(context.Context, uint64) (<-chan host.Event, func(), error) {
	events := make(chan host.Event)
	close(events)
	return events, func() {}, nil
}
func (session *fakeSession) AnswerApproval(string, bool) error  { return nil }
func (session *fakeSession) Stop(context.Context, string) error { return nil }
func (session *fakeSession) Inspect(runID string) (host.Receipt, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	session.inspected = append(session.inspected, runID)
	return host.Receipt{ConversationID: session.id, RunID: runID, Message: "inspected"}, nil
}
func (session *fakeSession) ApplyDelivery(_ context.Context, runID, deliveryID string) (host.Receipt, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	session.deliveries = append(session.deliveries, [2]string{runID, deliveryID})
	return host.Receipt{ConversationID: session.id, RunID: runID, DeliveryID: deliveryID, Message: "delivered"}, nil
}

func TestACPMapsOnePromptToOneAIPTurn(t *testing.T) {
	serverInput, clientInput := io.Pipe()
	clientOutput, serverOutput := io.Pipe()
	session := &fakeSession{id: "conversation-1"}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- acp.Serve(context.Background(), serverInput, serverOutput, acp.Options{
			Version: "test", Factory: func(context.Context, acp.SessionRequest) (acp.Session, error) { return session, nil },
		})
	}()
	reader := bufio.NewReader(clientOutput)

	writeRPC(t, clientInput, 1, "initialize", map[string]any{"protocolVersion": 1})
	initialize := readRPC(t, reader)
	if initialize.Error != nil || initialize.Result["agentInfo"].(map[string]any)["name"] != "AIP" {
		t.Fatalf("initialize = %+v", initialize)
	}

	writeRPC(t, clientInput, 2, "session/new", map[string]any{"cwd": t.TempDir()})
	opened := readRPC(t, reader)
	if opened.Error != nil || opened.Result["sessionId"] != "conversation-1" {
		t.Fatalf("session/new = %+v", opened)
	}

	writeRPC(t, clientInput, 3, "session/prompt", map[string]any{
		"sessionId": "conversation-1", "prompt": []map[string]any{{"type": "text", "text": "hello"}},
	})
	var response rpcResponse
	for {
		response = readRPC(t, reader)
		if response.ID == 3 {
			break
		}
	}
	if response.Error != nil || response.Result["stopReason"] != "end_turn" {
		t.Fatalf("session/prompt = %+v", response)
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if len(session.turns) != 1 || session.turns[0].Text != "hello" {
		t.Fatalf("turns = %+v", session.turns)
	}

	_ = clientInput.Close()
	_ = clientOutput.Close()
	if err := <-serveDone; err != nil {
		t.Fatal(err)
	}
}

func TestACPExposesExistingAIPSessionActionsWithoutOwningState(t *testing.T) {
	serverInput, clientInput := io.Pipe()
	clientOutput, serverOutput := io.Pipe()
	session := &fakeSession{id: "conversation-1"}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- acp.Serve(context.Background(), serverInput, serverOutput, acp.Options{
			Version: "test", Factory: func(context.Context, acp.SessionRequest) (acp.Session, error) { return session, nil },
		})
	}()
	reader := bufio.NewReader(clientOutput)
	writeRPC(t, clientInput, 1, "session/new", map[string]any{"cwd": t.TempDir()})
	_ = readRPC(t, reader)

	writeRPC(t, clientInput, 2, "_aip/session/continue", map[string]any{"sessionId": "conversation-1", "runId": "run-1"})
	writeRPC(t, clientInput, 3, "_aip/session/inspect", map[string]any{"sessionId": "conversation-1", "runId": "run-1"})
	writeRPC(t, clientInput, 4, "_aip/session/apply_delivery", map[string]any{"sessionId": "conversation-1", "runId": "run-1", "deliveryId": "delivery-1"})
	seen := map[int]bool{}
	for len(seen) != 3 {
		response := readRPC(t, reader)
		if response.ID >= 2 && response.ID <= 4 {
			if response.Error != nil {
				t.Fatalf("action %d: %+v", response.ID, response.Error)
			}
			seen[response.ID] = true
		}
	}
	session.mu.Lock()
	if len(session.continued) != 1 || len(session.inspected) != 1 || len(session.deliveries) != 1 {
		t.Fatalf("actions continue=%v inspect=%v delivery=%v", session.continued, session.inspected, session.deliveries)
	}
	session.mu.Unlock()
	_ = clientInput.Close()
	_ = clientOutput.Close()
	if err := <-serveDone; err != nil {
		t.Fatal(err)
	}
}

func TestACPPromptCarriesAIPUnderstandingCorrelation(t *testing.T) {
	serverInput, clientInput := io.Pipe()
	clientOutput, serverOutput := io.Pipe()
	session := &fakeSession{id: "conversation-1"}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- acp.Serve(context.Background(), serverInput, serverOutput, acp.Options{
			Version: "test", Factory: func(context.Context, acp.SessionRequest) (acp.Session, error) { return session, nil },
		})
	}()
	reader := bufio.NewReader(clientOutput)
	writeRPC(t, clientInput, 1, "session/new", map[string]any{"cwd": t.TempDir()})
	_ = readRPC(t, reader)
	writeRPC(t, clientInput, 2, "session/prompt", map[string]any{
		"sessionId": "conversation-1",
		"prompt":    []map[string]any{{"type": "text", "text": "corrected meaning"}},
		"_meta": map[string]any{"aip": map[string]any{
			"requestId": "request-2", "replyToTurnId": "turn-1", "confirmUnderstandingId": "understanding-1",
		}},
	})
	for {
		response := readRPC(t, reader)
		if response.ID == 2 {
			if response.Error != nil {
				t.Fatalf("prompt: %+v", response.Error)
			}
			break
		}
	}
	session.mu.Lock()
	if len(session.turns) != 1 || session.turns[0].RequestID != "request-2" || session.turns[0].ReplyToTurnID != "turn-1" || session.turns[0].ConfirmUnderstandingID != "understanding-1" {
		t.Fatalf("turn = %+v", session.turns)
	}
	session.mu.Unlock()
	_ = clientInput.Close()
	_ = clientOutput.Close()
	if err := <-serveDone; err != nil {
		t.Fatal(err)
	}
}

func TestACPResourceIsAnExplicitAIPInput(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "brief.docx")
	if err := os.WriteFile(inputPath, []byte("document"), 0o600); err != nil {
		t.Fatal(err)
	}
	resourceURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(inputPath)}).String()
	serverInput, clientInput := io.Pipe()
	clientOutput, serverOutput := io.Pipe()
	session := &fakeSession{id: "conversation-input"}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- acp.Serve(context.Background(), serverInput, serverOutput, acp.Options{
			Version: "test", Factory: func(context.Context, acp.SessionRequest) (acp.Session, error) { return session, nil },
		})
	}()
	reader := bufio.NewReader(clientOutput)
	writeRPC(t, clientInput, 1, "session/new", map[string]any{"cwd": t.TempDir()})
	_ = readRPC(t, reader)
	writeRPC(t, clientInput, 2, "session/prompt", map[string]any{
		"sessionId": "conversation-input",
		"prompt": []map[string]any{
			{"type": "text", "text": "Use the attached brief."},
			{"type": "resource", "resource": map[string]any{"uri": resourceURL, "mimeType": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}},
		},
	})
	for {
		response := readRPC(t, reader)
		if response.ID == 2 {
			if response.Error != nil {
				t.Fatalf("prompt: %+v", response.Error)
			}
			break
		}
	}
	session.mu.Lock()
	if len(session.turns) != 1 || len(session.turns[0].Inputs) != 1 || session.turns[0].Inputs[0].Path != inputPath {
		t.Fatalf("turn inputs = %+v", session.turns)
	}
	session.mu.Unlock()
	_ = clientInput.Close()
	_ = clientOutput.Close()
	if err := <-serveDone; err != nil {
		t.Fatal(err)
	}
}

func TestACPLoadRestoresTheNamedAIPConversation(t *testing.T) {
	serverInput, clientInput := io.Pipe()
	clientOutput, serverOutput := io.Pipe()
	var requested acp.SessionRequest
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- acp.Serve(context.Background(), serverInput, serverOutput, acp.Options{
			Version: "test",
			Factory: func(_ context.Context, request acp.SessionRequest) (acp.Session, error) {
				requested = request
				return &fakeSession{id: request.ConversationID}, nil
			},
		})
	}()
	reader := bufio.NewReader(clientOutput)
	writeRPC(t, clientInput, 1, "session/load", map[string]any{"sessionId": "conversation-persisted", "cwd": "C:/workspace"})
	response := readRPC(t, reader)
	if response.Error != nil || requested.ConversationID != "conversation-persisted" || requested.Workspace != "C:/workspace" {
		t.Fatalf("response=%+v requested=%+v", response, requested)
	}
	_ = clientInput.Close()
	_ = clientOutput.Close()
	if err := <-serveDone; err != nil {
		t.Fatal(err)
	}
}

type rpcResponse struct {
	ID     int            `json:"id"`
	Result map[string]any `json:"result"`
	Error  map[string]any `json:"error"`
}

func writeRPC(t *testing.T, writer io.Writer, id int, method string, params any) {
	t.Helper()
	if err := json.NewEncoder(writer).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		t.Fatal(err)
	}
}

func readRPC(t *testing.T, reader *bufio.Reader) rpcResponse {
	t.Helper()
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var response rpcResponse
	if err := json.Unmarshal(line, &response); err != nil {
		t.Fatalf("decode %s: %v", line, err)
	}
	return response
}
