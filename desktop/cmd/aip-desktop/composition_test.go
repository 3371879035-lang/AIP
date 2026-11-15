package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
)

func configuredDesktopFixture(t *testing.T, handler http.HandlerFunc) (*App, sessionFactory, string) {
	t.Helper()
	root := t.TempDir()
	home, source := filepath.Join(root, "home"), filepath.Join(root, "source")
	for _, dir := range []string{home, source} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("REASONIX_HOME", home)
	t.Setenv("AIP_DESKTOP_FIXTURE_KEY", "fixture-key")
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	configuration := fmt.Sprintf(`default_model = "fixture/fixture-model"
[[providers]]
name = "fixture"
kind = "openai"
base_url = %q
model = "fixture-model"
api_key_env = "AIP_DESKTOP_FIXTURE_KEY"
`, server.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(configuration), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "keep.txt"), []byte("preserve this"), 0600); err != nil {
		t.Fatal(err)
	}
	productionFactory := composeProductSession(filepath.Join(root, "state"), filepath.Join(root, "candidates"))
	// These scripted fixtures exercise independent inspection explicitly; it is no longer the product default.
	factory := func(ctx context.Context, request SessionRequest) (sessionAPI, error) {
		request.VerifyBeforeDelivery = true
		return productionFactory(ctx, request)
	}
	return newAppForTest(factory), factory, source
}

func desktopStream(w http.ResponseWriter, name, args, text string) {
	delta := map[string]any{"content": text}
	if name != "" {
		delta = map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": name + "-call", "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}}}
	}
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta}}})
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}

func TestDesktopProjectlessConversationUsesGlobalModelAndSurvivesWorkspaceSelection(t *testing.T) {
	var calls atomic.Int32
	input := filepath.Join(t.TempDir(), "idea.txt")
	if err := os.WriteFile(input, []byte("input-artifact-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	app, _, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string          `json:"model"`
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "fixture-model" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Errorf("global configured transport was not preserved: model=%q, error=%v", request.Model, err)
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		call := calls.Add(1)
		if call == 3 && !strings.Contains(string(request.Messages), "projectless-idea-marker") {
			t.Error("choosing a project lost the earlier model conversation")
		}
		switch call {
		case 1:
			args, _ := json.Marshal(map[string]string{"path": input})
			desktopStream(w, "inspect_artifact", string(args), "")
		case 2:
			if !strings.Contains(string(request.Messages), "input-artifact-marker") {
				t.Error("explicit projectless attachment could not be read")
			}
			desktopStream(w, "aip_submit_turn", `{"disposition":"chat","message":"Let us discuss projectless-idea-marker."}`, "")
		case 3:
			desktopStream(w, "aip_submit_turn", `{"disposition":"run","message":"Create the agreed report without changing the other file.","task_contract":{"goal":"Create report.txt containing projectless-idea-marker","observable_results":["report.txt contains projectless-idea-marker"],"constraints":["keep.txt is unchanged"]}}`, "")
		case 4:
			desktopStream(w, "write_file", `{"path":"report.txt","content":"projectless-idea-marker"}`, "")
		case 5:
			desktopStream(w, "", "", "Created the agreed report.")
		case 6:
			desktopStream(w, "read_file", `{"path":"report.txt"}`, "")
		case 7:
			if !strings.Contains(string(request.Messages), "projectless-idea-marker") {
				t.Error("independent inspection did not receive the report observation")
			}
			desktopStream(w, "aip_submit_inspection", `{"findings":[{"id":"report","condition":"Create report.txt containing projectless-idea-marker","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The independent read found the agreed marker; this assesses the quoted part of the user request, not all boundaries.","observation_ids":["read_file-call"]}]}`, "")
		default:
			t.Error("unexpected model call after project selection")
			http.Error(w, "fixture exhausted", http.StatusBadRequest)
		}
	})
	if err := os.WriteFile(config.UserCredentialsPath(), []byte("AIP_DESKTOP_FIXTURE_KEY=fixture-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	unrelated := t.TempDir()
	if err := os.WriteFile(filepath.Join(unrelated, "reasonix.toml"), []byte("default_model = 'unrequested/project-model'\n[[providers]]\nname = 'unrequested'\nkind = 'openai'\nbase_url = 'http://127.0.0.1:1'\nmodel = 'project-model'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(unrelated)
	models, err := app.Models("")
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		if model.Default && model.Ref != "fixture/fixture-model" {
			t.Fatalf("projectless model listing adopted process project: %+v", model)
		}
	}
	view, err := app.CreateSession(SessionRequest{SessionID: "idea", ConversationID: "idea-conversation"})
	if err != nil || view.Workspace != "" {
		t.Fatalf("projectless composition = %+v, %v", view, err)
	}
	first, err := app.Submit("idea", SubmitRequest{RequestID: "idea-first", Text: "Discuss projectless-idea-marker.", Inputs: []InputRequest{{Path: input, DisplayName: "Idea"}}})
	if err != nil || first.Disposition != interaction.Explore || first.RunID != "" {
		t.Fatalf("projectless chat = %+v, %v", first, err)
	}
	view, err = app.UpdateSession("idea", SessionRequest{Workspace: source})
	if err != nil || view.ConversationID != "idea-conversation" || view.Workspace != source {
		t.Fatalf("first workspace = %+v, %v", view, err)
	}
	second, err := app.Submit("idea", SubmitRequest{RequestID: "idea-second", Text: "Create report.txt containing projectless-idea-marker for the idea we discussed. Leave keep.txt unchanged."})
	if err != nil || second.Disposition != interaction.Run || second.RunStatus != work.RunCompleted || second.Delivery != outcome.Delivered || second.Verification == outcome.Unverified || calls.Load() != 7 {
		t.Fatalf("work after discussion = %+v, calls=%d, %v", second, calls.Load(), err)
	}
	history, err := app.History("idea")
	if err != nil || len(history) != 2 || history[0].TurnID != first.TurnID || history[1].TurnID != second.TurnID {
		t.Fatalf("conversation history was not preserved: %+v, %v", history, err)
	}
	if data, err := os.ReadFile(input); err != nil || string(data) != "input-artifact-marker" {
		t.Fatalf("input changed during discussion: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "keep.txt")); err != nil || string(data) != "preserve this" {
		t.Fatalf("unrelated source changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "report.txt")); err != nil || string(data) != "projectless-idea-marker" {
		t.Fatalf("automatic result did not reach the project: %q, %v", data, err)
	}
}

func TestDesktopDocumentDiscussionAndCorrectionContinueSameWork(t *testing.T) {
	input := filepath.Join(t.TempDir(), "idea.docx")
	file, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(`<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>document-idea-marker: prepare a report; its destination is undecided.</w:t></w:r></w:p></w:body></w:document>`)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	inputBefore, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var paused atomic.Pointer[host.Receipt]
	app, factory, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		messages := string(request.Messages)
		switch calls.Add(1) {
		case 1:
			args, _ := json.Marshal(map[string]string{"path": input})
			desktopStream(w, "inspect_artifact", string(args), "")
		case 2:
			if !strings.Contains(messages, "document-idea-marker") {
				t.Error("projectless exploration did not receive the parsed Word content")
			}
			desktopStream(w, "aip_submit_turn", `{"disposition":"clarify","message":"Should the report replace an existing file or be separate?","task_contract":{"goal":"Prepare the report from the attached idea","unresolved_decisions":["Replace an existing file or create a separate report?"]}}`, "")
		case 3:
			if !strings.Contains(messages, "document-idea-marker") || !strings.Contains(messages, "Create a separate report.txt") {
				t.Error("choosing the first workspace lost the document or the user's answer")
			}
			desktopStream(w, "aip_submit_turn", `{"disposition":"run","message":"Create a separate report and preserve existing files.","task_contract":{"goal":"Create report.txt containing draft-marker","observable_results":["report.txt contains draft-marker"],"constraints":["keep.txt is unchanged","the original document is unchanged"]}}`, "")
		case 4:
			desktopStream(w, "write_file", `{"path":"report.txt","content":"draft-marker"}`, "")
		case 5:
			http.Error(w, "fixture connection interrupted", http.StatusBadRequest)
		case 6:
			previous := paused.Load()
			if previous == nil || !strings.Contains(messages, "Use corrected-marker instead") {
				t.Error("restored interaction did not receive the explicit correction")
				http.Error(w, "missing correction context", http.StatusBadRequest)
				return
			}
			args, _ := json.Marshal(map[string]any{"disposition": "continue", "run_id": previous.RunID, "base_contract_id": previous.ContractRevisionID, "message": "Use the corrected content in the same separate report.", "task_contract": work.ContractDraft{Goal: "Create report.txt containing corrected-marker", ObservableResults: []string{"report.txt contains corrected-marker"}, Constraints: []string{"keep.txt is unchanged", "the original document is unchanged"}}})
			desktopStream(w, "aip_submit_turn", string(args), "")
		case 7:
			if !strings.Contains(messages, "Create report.txt containing corrected-marker") {
				t.Error("worker did not receive the revised goal")
			}
			desktopStream(w, "write_file", `{"path":"report.txt","content":"corrected-marker"}`, "")
		case 8:
			desktopStream(w, "", "", "Created the corrected report.")
		case 9:
			if !strings.Contains(messages, "report.txt contains corrected-marker") {
				t.Error("independent verification is checking the old goal")
			}
			desktopStream(w, "read_file", `{"path":"report.txt"}`, "")
		case 10:
			if !strings.Contains(messages, "corrected-marker") {
				t.Error("independent inspection did not observe corrected content")
			}
			desktopStream(w, "aip_submit_inspection", `{"findings":[{"id":"report","condition":"Use corrected-marker instead in report.txt.","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The independent read found the corrected marker; this assesses the current correction, not all boundaries.","observation_ids":["read_file-call"]}]}`, "")
		default:
			t.Error("unexpected model call during restoration or replay")
			http.Error(w, "fixture exhausted", http.StatusBadRequest)
		}
	})
	if err := os.WriteFile(config.UserCredentialsPath(), []byte("AIP_DESKTOP_FIXTURE_KEY=fixture-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rpc := startDesktopTestTransport(t, app)
	if _, err := desktopCall[SessionView](rpc, "CreateSession", SessionRequest{SessionID: "s", ConversationID: "document-discussion"}); err != nil {
		t.Fatal(err)
	}
	question, err := desktopCall[host.Receipt](rpc, "Submit", "s", SubmitRequest{RequestID: "idea", Text: "Help me develop the attached idea.", Inputs: []InputRequest{{Path: input, DisplayName: "Idea"}}})
	if err != nil || question.Disposition != interaction.Clarify || question.RunID != "" || question.UnderstandingID == "" || calls.Load() != 2 {
		t.Fatalf("document discussion = %+v, calls=%d, %v", question, calls.Load(), err)
	}
	t.Logf("Word read before project selection; disposition=%s, run=%q, calls=%d", question.Disposition, question.RunID, calls.Load())
	if _, err := desktopCall[SessionView](rpc, "UpdateSession", "s", SessionRequest{Workspace: source}); err != nil || calls.Load() != 2 {
		t.Fatalf("workspace selection executed work: %v calls=%d", err, calls.Load())
	}
	first, err := desktopCall[host.Receipt](rpc, "Submit", "s", SubmitRequest{RequestID: "answer", Text: "Create a separate report.txt containing draft-marker. Preserve keep.txt and the original document.", ReplyToTurnID: question.TurnID, Inputs: []InputRequest{{Path: input, DisplayName: "Idea"}}})
	if err != nil || first.RunID == "" || first.RunStatus != work.RunBlocked || first.Disposition == interaction.Clarify || calls.Load() != 5 {
		t.Fatalf("answered work = %+v, calls=%d, %v", first, calls.Load(), err)
	}
	t.Logf("interrupted run=%s, contract=%s, attempt=%s, status=%s", first.RunID, first.ContractRevisionID, first.AttemptID, first.RunStatus)
	paused.Store(&first)
	app = newAppForTest(factory)
	rpc = startDesktopTestTransport(t, app)
	if _, err := desktopCall[SessionView](rpc, "CreateSession", SessionRequest{SessionID: "s", ConversationID: "document-discussion", Workspace: source}); err != nil {
		t.Fatal(err)
	}
	restored, err := desktopCall[host.Receipt](rpc, "Inspect", "s", first.RunID)
	if err != nil || restored.RunStatus != work.RunBlocked || restored.AttemptID != first.AttemptID || calls.Load() != 5 {
		t.Fatalf("restart did not preserve paused work: %+v, %v", restored, err)
	}
	t.Logf("restart preserved run=%s and attempt=%s without a model call", restored.RunID, restored.AttemptID)
	correction := SubmitRequest{RequestID: "correction", Text: "Use corrected-marker instead in report.txt. Keep all other files unchanged."}
	last, err := desktopCall[host.Receipt](rpc, "Submit", "s", correction)
	if err != nil || last.RunID != first.RunID || last.AttemptID == first.AttemptID || last.ContractRevisionID == first.ContractRevisionID || last.Disposition == interaction.Clarify || last.RunStatus != work.RunCompleted || last.Delivery != outcome.Delivered || last.Verification != outcome.PartiallyVerified || calls.Load() != 10 {
		t.Fatalf("explicit correction = %+v, calls=%d, %v", last, calls.Load(), err)
	}
	t.Logf("correction retained run=%s; contract=%s, attempt=%s, verification=%s, delivery=%s", last.RunID, last.ContractRevisionID, last.AttemptID, last.Verification, last.Delivery)
	history, err := desktopCall[[]interaction.HistoryItem](rpc, "History", "s")
	if err != nil || len(history) != 3 {
		t.Fatalf("lost conversation history: %+v, %v", history, err)
	}
	for _, item := range history {
		if item.PendingUnderstanding {
			t.Fatal("old question revived after the explicit correction")
		}
	}
	if data, err := os.ReadFile(filepath.Join(source, "keep.txt")); err != nil || string(data) != "preserve this" {
		t.Fatalf("source changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "report.txt")); err != nil || string(data) != "corrected-marker" {
		t.Fatalf("automatic delivery lost the corrected goal: %q, %v", data, err)
	}
	replay, err := desktopCall[host.Receipt](rpc, "Submit", "s", correction)
	if err != nil || replay.RunID != last.RunID || replay.DeliveryID != last.DeliveryID || calls.Load() != 10 {
		t.Fatalf("correction replay repeated work: %+v, %v", replay, err)
	}
	applied, err := desktopCall[host.Receipt](rpc, "ApplyDelivery", "s", DeliveryRequest{RunID: last.RunID, DeliveryID: last.DeliveryID})
	if err != nil || applied.Delivery != outcome.Delivered || applied.Verification != last.Verification || calls.Load() != 10 {
		t.Fatalf("corrected delivery = %+v, %v", applied, err)
	}
	for name, want := range map[string]string{"report.txt": "corrected-marker", "keep.txt": "preserve this"} {
		if data, err := os.ReadFile(filepath.Join(source, name)); err != nil || string(data) != want {
			t.Fatalf("corrected delivery changed %s: %q, %v", name, data, err)
		}
	}
	if data, err := os.ReadFile(input); err != nil || !reflect.DeepEqual(data, inputBefore) {
		t.Fatalf("original document changed: %v", err)
	}
	t.Logf("explicit delivery=%s, verification=%s; corrected file matches, input and keep.txt unchanged; calls=%d", applied.Delivery, applied.Verification, calls.Load())
}

func TestDesktopConfiguredCompositionDeliversAndRestoresWithoutModelReplay(t *testing.T) {
	var calls atomic.Int32
	app, factory, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string          `json:"model"`
			Messages json.RawMessage `json:"messages"`
			Tools    json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "fixture-model" {
			t.Errorf("desktop configured transport lost model selection: %v", err)
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		name, args, text := "", "", ""
		switch calls.Add(1) {
		case 1:
			name, args = "aip_submit_turn", `{"disposition":"run","message":"Create the requested report, preserving the other file.","task_contract":{"goal":"Create report.txt containing desktop-marker-617","observable_results":["report.txt contains desktop-marker-617"],"constraints":["keep.txt is unchanged"]}}`
		case 2:
			name, args = "write_file", `{"path":"report.txt","content":"desktop-marker-617"}`
		case 3:
			text = "Created report.txt."
		case 4:
			name, args = "read_file", `{"path":"report.txt"}`
		case 5:
			if !strings.Contains(string(request.Messages), "desktop-marker-617") {
				t.Error("independent inspection did not receive the real file observation")
			}
			name, args = "aip_submit_inspection", `{"findings":[{"id":"report","condition":"Create report.txt containing desktop-marker-617.","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The independent read found the requested marker; the remaining user boundary is not established by this read.","observation_ids":["read_file-call"]}]}`
		default:
			t.Error("unexpected model request or replay")
			http.Error(w, "fixture exhausted", http.StatusBadRequest)
			return
		}
		if name != "" && !strings.Contains(string(request.Tools), `"`+name+`"`) {
			t.Errorf("configured desktop did not supply %s", name)
		}
		desktopStream(w, name, args, text)
	})
	rpc := startDesktopTestTransport(t, app)
	if _, err := desktopCall[SessionView](rpc, "CreateSession", SessionRequest{SessionID: "s", ConversationID: "c", Workspace: source}); err != nil {
		t.Fatal(err)
	}
	request := SubmitRequest{RequestID: "work", Text: "Create report.txt containing desktop-marker-617. Leave keep.txt unchanged."}
	receipt, err := desktopCall[host.Receipt](rpc, "Submit", "s", request)
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered || receipt.Verification == outcome.Unverified {
		t.Fatalf("desktop work = %+v, %v", receipt, err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "report.txt")); err != nil || string(data) != "desktop-marker-617" {
		t.Fatalf("desktop work was not automatically delivered: %q, %v", data, err)
	}
	restarted := newAppForTest(factory)
	restoredRPC := startDesktopTestTransport(t, restarted)
	if _, err := desktopCall[SessionView](restoredRPC, "CreateSession", SessionRequest{SessionID: "restored", ConversationID: "c", Workspace: source}); err != nil {
		t.Fatal(err)
	}
	recoveredHistory, err := desktopCall[[]interaction.HistoryItem](restoredRPC, "History", "restored")
	if err != nil || len(recoveredHistory) != 1 || recoveredHistory[0].RunID != receipt.RunID || recoveredHistory[0].TurnID != receipt.TurnID || calls.Load() != 5 {
		t.Fatalf("history cannot find committed work without a receipt: %+v, calls=%d, %v", recoveredHistory, calls.Load(), err)
	}
	replayed, err := desktopCall[host.Receipt](restoredRPC, "Submit", "restored", request)
	if err != nil || replayed.RunID != receipt.RunID || replayed.DeliveryID != receipt.DeliveryID || replayed.TurnID != receipt.TurnID || calls.Load() != 5 {
		t.Fatalf("lost receipt retry repeated work: %+v, calls=%d, %v", replayed, calls.Load(), err)
	}
	changed := request
	changed.Text = "Replace keep.txt."
	if _, err := desktopCall[host.Receipt](restoredRPC, "Submit", "restored", changed); err == nil || calls.Load() != 5 {
		t.Fatalf("same request ID accepted a changed payload or called the model: calls=%d, %v", calls.Load(), err)
	}
	loaded, err := desktopCall[host.Receipt](restoredRPC, "Inspect", "restored", receipt.RunID)
	if err != nil || loaded.DeliveryID != receipt.DeliveryID || loaded.Verification != receipt.Verification || loaded.Delivery != receipt.Delivery {
		t.Fatalf("desktop restart lost work state: %+v, %v", loaded, err)
	}
	history, err := desktopCall[[]interaction.HistoryItem](restoredRPC, "History", "restored")
	if err != nil || len(history) != 1 || history[0].TurnID != receipt.TurnID || history[0].UnderstandingID != receipt.UnderstandingID {
		t.Fatalf("desktop restart history = %+v, %v", history, err)
	}
	applied, err := desktopCall[host.Receipt](restoredRPC, "ApplyDelivery", "restored", DeliveryRequest{RunID: receipt.RunID, DeliveryID: receipt.DeliveryID})
	if err != nil || applied.Delivery != outcome.Delivered || applied.Verification != receipt.Verification {
		t.Fatalf("desktop apply = %+v, %v", applied, err)
	}
	for name, want := range map[string]string{"report.txt": "desktop-marker-617", "keep.txt": "preserve this"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || string(data) != want {
			t.Fatalf("delivered %s = %q, %v", name, data, err)
		}
	}
	loaded, err = desktopCall[host.Receipt](restoredRPC, "Inspect", "restored", receipt.RunID)
	if err != nil || loaded.Delivery != outcome.Delivered || calls.Load() != 5 {
		t.Fatalf("desktop delivery replayed model or lost state: %+v, calls=%d, %v", loaded, calls.Load(), err)
	}
}

func TestDesktopConfiguredVerificationPauseRestoresAndContinuesSameWork(t *testing.T) {
	var calls atomic.Int32
	app, factory, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			desktopStream(w, "aip_submit_turn", `{"disposition":"run","message":"Create the requested report for review and preserve the other file.","task_contract":{"goal":"Create report.txt containing pause-marker-617","observable_results":["report.txt contains pause-marker-617"],"constraints":["keep.txt is unchanged"],"candidate_only":true}}`, "")
		case 2:
			desktopStream(w, "write_file", `{"path":"report.txt","content":"pause-marker-617"}`, "")
		case 3:
			desktopStream(w, "", "", "Created report.txt.")
		case 4:
			http.Error(w, "verification provider unavailable: secret-token", http.StatusBadRequest)
		case 5:
			desktopStream(w, "read_file", `{"path":"report.txt"}`, "")
		case 6:
			var request struct {
				Messages json.RawMessage `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !strings.Contains(string(request.Messages), "pause-marker-617") {
				t.Errorf("resumed verification did not observe the retained candidate: %v", err)
			}
			desktopStream(w, "aip_submit_inspection", `{"findings":[{"id":"report","condition":"Create report.txt containing pause-marker-617.","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The independent read found the requested marker; the remaining user boundary is not established by this read.","observation_ids":["read_file-call"]}]}`, "")
		default:
			t.Error("restore or continuation replayed implementation")
			http.Error(w, "unexpected model request", http.StatusBadRequest)
		}
	})
	rpc := startDesktopTestTransport(t, app)
	if _, err := desktopCall[SessionView](rpc, "CreateSession", SessionRequest{SessionID: "s", ConversationID: "c", Workspace: source}); err != nil {
		t.Fatal(err)
	}
	first, err := desktopCall[host.Receipt](rpc, "Submit", "s", SubmitRequest{RequestID: "prepare", Text: "Create report.txt containing pause-marker-617. Leave keep.txt unchanged. Keep the result as a candidate for review; do not apply it yet."})
	if err != nil || first.RunStatus != work.RunBlocked || first.Delivery != outcome.DeliveryCandidate || first.Verification != outcome.Unverified || first.View == nil || first.View.StopReason != "independent verification is unavailable" {
		t.Fatalf("desktop verification pause = %+v, %v", first, err)
	}
	restoredRPC := startDesktopTestTransport(t, newAppForTest(factory))
	if _, err := desktopCall[SessionView](restoredRPC, "CreateSession", SessionRequest{SessionID: "restored", ConversationID: "c", Workspace: source}); err != nil {
		t.Fatal(err)
	}
	restored, err := desktopCall[host.Receipt](restoredRPC, "Inspect", "restored", first.RunID)
	if err != nil || !reflect.DeepEqual(first.View, restored.View) || calls.Load() != 4 {
		t.Fatalf("desktop restore lost pause facts or restarted work: %+v %v calls=%d", restored.View, err, calls.Load())
	}
	data, err := json.Marshal(restored)
	if err != nil || strings.Contains(string(data), "secret-token") {
		t.Fatalf("desktop receipt disclosed a raw provider error: %s %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(source, "report.txt")); !os.IsNotExist(err) {
		t.Fatal("paused work changed the source before delivery")
	}
	continued, err := desktopCall[host.Receipt](restoredRPC, "Continue", "restored", ContinueRequest{RequestID: "resume", RunID: first.RunID})
	if err != nil || continued.RunID != first.RunID || continued.AttemptID != first.AttemptID || continued.DeliveryID != first.DeliveryID || continued.RunStatus != work.RunCompleted || continued.Verification == outcome.Unverified || continued.View.StopReason != "" || calls.Load() != 6 {
		t.Fatalf("desktop did not resume only verification of the same work: %+v %v calls=%d", continued, err, calls.Load())
	}
	applied, err := desktopCall[host.Receipt](restoredRPC, "ApplyDelivery", "restored", DeliveryRequest{RunID: first.RunID, DeliveryID: first.DeliveryID})
	if err != nil || applied.Delivery != outcome.Delivered || applied.Verification != continued.Verification || calls.Load() != 6 {
		t.Fatalf("delivery after continuation = %+v %v", applied, err)
	}
	for name, want := range map[string]string{"report.txt": "pause-marker-617", "keep.txt": "preserve this"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || string(data) != want {
			t.Fatalf("continued delivery changed %s: %q %v", name, data, err)
		}
	}
}

func TestDesktopConfiguredCorrectionFailureDoesNotRestoreOldConfirmation(t *testing.T) {
	var calls atomic.Int32
	app, factory, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			desktopStream(w, "aip_submit_turn", `{"disposition":"clarify","message":"Replace the original?","task_contract":{"goal":"Replace the original report.","observable_results":["The original report changes."]}}`, "")
		case 2:
			desktopStream(w, "aip_submit_turn", `{unreadable-correction`, "")
		case 3:
			desktopStream(w, "aip_submit_turn", `{"disposition":"clarify","message":"Create a separate report?","task_contract":{"goal":"Create a separate report.","observable_results":["A new report exists."],"constraints":["Preserve the original."]}}`, "")
		default:
			t.Error("history or stale confirmation called the model")
			http.Error(w, "unexpected model call", http.StatusBadRequest)
		}
	})
	create := func(app *App) {
		t.Helper()
		if _, err := app.CreateSession(SessionRequest{SessionID: "s", ConversationID: "c", Workspace: source}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(app *App, want ...bool) {
		t.Helper()
		items, err := app.History("s")
		if err != nil || len(items) != len(want) {
			t.Fatalf("history=%+v, error=%v", items, err)
		}
		for i, item := range items {
			if item.PendingUnderstanding != want[i] {
				t.Fatalf("history %d pending=%t, want %t", i, item.PendingUnderstanding, want[i])
			}
		}
	}
	create(app)
	first, err := app.Submit("s", SubmitRequest{RequestID: "initial", Text: "Prepare a report."})
	if err != nil || first.RunID != "" {
		t.Fatalf("initial=%+v, error=%v", first, err)
	}
	check(app, true)
	correction := SubmitRequest{RequestID: "correction", Text: "Create a separate report; preserve the original.", ReplyToTurnID: first.TurnID}
	if _, err := app.Submit("s", correction); err == nil {
		t.Fatal("expected invalid model proposal")
	}
	check(app, false)
	app = newAppForTest(factory)
	create(app)
	check(app, false)
	if _, err := app.Submit("s", SubmitRequest{RequestID: "stale", Text: "Yes", ReplyToTurnID: first.TurnID, ConfirmUnderstandingID: first.UnderstandingID}); err == nil {
		t.Fatal("stale understanding started work after restart")
	}
	if calls.Load() != 2 {
		t.Fatal("stale confirmation triggered model work")
	}
	if revised, err := app.Submit("s", correction); err != nil || revised.RunID != "" || revised.UnderstandingID == first.UnderstandingID {
		t.Fatalf("revised=%+v, error=%v", revised, err)
	}
	check(app, false, true)
	kept, err := os.ReadFile(filepath.Join(source, "keep.txt"))
	if err != nil || string(kept) != "preserve this" || calls.Load() != 3 {
		t.Fatal("clarification changed source or replayed model")
	}
}

func TestDesktopConfiguredConversationsReachTransportConcurrently(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	app, _, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			desktopStream(w, "", "", "Read-only discussion.")
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	app.ctx = ctx
	var running sync.WaitGroup
	t.Cleanup(func() { cancel(); running.Wait() })
	for _, id := range []string{"a", "b"} {
		if _, err := app.CreateSession(SessionRequest{SessionID: id, Workspace: source}); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		receipt host.Receipt
		err     error
	}
	results := make(chan result, 2)
	for _, id := range []string{"a", "b"} {
		running.Add(1)
		go func(id string) {
			defer running.Done()
			receipt, err := app.Submit(id, SubmitRequest{Text: "Discuss only; do not change files."})
			results <- result{receipt, err}
		}(id)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("desktop serialized independent configured conversations")
		}
	}
	close(release)
	var previous string
	for i := 0; i < 2; i++ {
		finished := <-results
		if finished.err != nil || finished.receipt.RunID != "" || finished.receipt.ConversationID == previous {
			t.Fatalf("desktop conversation isolation = %+v, %v", finished.receipt, finished.err)
		}
		previous = finished.receipt.ConversationID
	}
}

func TestDesktopConfiguredParallelWriteRunsKeepConflictingDeliveriesSeparate(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var calls atomic.Int32
	var workerMu sync.Mutex
	workerCalls := map[string]int{}
	app, factory, source := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages json.RawMessage `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		calls.Add(1)
		marker := ""
		for _, candidate := range []string{"parallel-alpha-913", "parallel-beta-827"} {
			if strings.Contains(string(request.Messages), candidate) {
				marker = candidate
			}
		}
		if marker == "" {
			t.Error("request lost its task identity")
			http.Error(w, "missing task", http.StatusBadRequest)
			return
		}
		for _, tool := range request.Tools {
			switch tool.Function.Name {
			case "aip_submit_turn":
				args, _ := json.Marshal(map[string]any{"disposition": "run", "message": "Create the requested report, leaving keep.txt unchanged.", "task_contract": map[string]any{
					"goal": "Create report.txt containing " + marker, "observable_results": []string{"report.txt contains " + marker}, "constraints": []string{"keep.txt is unchanged"},
				}})
				desktopStream(w, "aip_submit_turn", string(args), "")
				return
			case "aip_submit_inspection":
				if !strings.Contains(string(request.Messages), `"role":"tool"`) {
					desktopStream(w, "read_file", `{"path":"report.txt"}`, "")
				} else {
					args, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
						"id": "report", "condition": "Create report.txt containing " + marker, "status": "pass", "unverified_parts": []string{}, "scope": "artifact",
						"explanation": "The independent file read found the requested marker.", "observation_ids": []string{"read_file-call"},
					}}})
					desktopStream(w, "aip_submit_inspection", string(args), "")
				}
				return
			}
		}
		workerMu.Lock()
		workerCalls[marker]++
		step := workerCalls[marker]
		workerMu.Unlock()
		if step == 1 {
			entered <- marker
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			args, _ := json.Marshal(map[string]string{"path": "report.txt", "content": marker})
			desktopStream(w, "write_file", string(args), "")
		} else if step == 2 {
			desktopStream(w, "", "", "Created the requested report.")
		} else {
			t.Error("unexpected worker replay")
			http.Error(w, "fixture exhausted", http.StatusBadRequest)
		}
	})
	rpc := startDesktopTestTransport(t, app)
	for _, id := range []string{"a", "b"} {
		if _, err := desktopCall[SessionView](rpc, "CreateSession", SessionRequest{SessionID: id, ConversationID: "parallel-" + id, Workspace: source}); err != nil {
			t.Fatal(err)
		}
	}
	type response struct {
		ID      uint64
		Receipt host.Receipt
		Err     error
	}
	responses := make(chan response, 2)
	go func() {
		for count := 0; count < 2; {
			var message struct {
				ID     uint64          `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  string          `json:"error"`
			}
			if err := rpc.receive.Decode(&message); err != nil {
				responses <- response{Err: err}
				return
			}
			if message.ID == 0 {
				continue
			}
			got := response{ID: message.ID}
			if message.Error != "" {
				got.Err = fmt.Errorf("%s", message.Error)
			} else {
				got.Err = json.Unmarshal(message.Result, &got.Receipt)
			}
			responses <- got
			count++
		}
	}()
	ids := map[uint64]string{}
	markers := map[string]string{"a": "parallel-alpha-913", "b": "parallel-beta-827"}
	for _, id := range []string{"a", "b"} {
		rpc.sequence++
		ids[rpc.sequence] = id
		if err := rpc.send.Encode(map[string]any{"id": rpc.sequence, "method": "Submit", "args": []any{id, SubmitRequest{RequestID: "work-" + id, Text: "Create report.txt containing " + markers[id] + ". Leave keep.txt unchanged."}}}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case marker := <-entered:
			seen[marker] = true
		case <-time.After(10 * time.Second):
			t.Fatal("desktop serialized independent write Runs before either finished")
		}
	}
	if _, err := os.Stat(filepath.Join(source, "report.txt")); !os.IsNotExist(err) {
		t.Fatal("work changed source before delivery")
	}
	releaseOnce.Do(func() { close(release) })
	receipts := map[string]host.Receipt{}
	for len(receipts) < 2 {
		select {
		case got := <-responses:
			if got.Err != nil || got.Receipt.RunStatus != work.RunCompleted || (got.Receipt.Delivery != outcome.DeliveryCandidate && got.Receipt.Delivery != outcome.Delivered) || got.Receipt.Verification == outcome.Unverified {
				t.Fatalf("parallel work=%+v, %v", got.Receipt, got.Err)
			}
			receipts[ids[got.ID]] = got.Receipt
		case <-time.After(20 * time.Second):
			t.Fatal("parallel desktop work did not finish")
		}
	}
	if receipts["a"].RunID == receipts["b"].RunID {
		t.Fatal("independent tasks shared a Run")
	}
	winner, loser := "", ""
	for id, receipt := range receipts {
		if receipt.Delivery == outcome.Delivered {
			if winner != "" {
				t.Fatal("conflicting automatic results both claimed delivery")
			}
			winner = id
		} else {
			loser = id
			if receipt.View == nil || !reflect.DeepEqual(receipt.View.Conflicts, []string{"report.txt"}) {
				t.Fatalf("automatic conflict was not preserved: %+v", receipt)
			}
		}
	}
	if winner == "" || loser == "" {
		t.Fatal("automatic delivery did not distinguish the first result from its conflict")
	}
	for id, receipt := range receipts {
		data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, "report.txt"))
		if err != nil || string(data) != markers[id] {
			t.Fatalf("candidate %s=%q, %v", id, data, err)
		}
	}
	first, err := desktopCall[host.Receipt](rpc, "ApplyDelivery", winner, DeliveryRequest{RunID: receipts[winner].RunID, DeliveryID: receipts[winner].DeliveryID})
	if err != nil || first.Delivery != outcome.Delivered {
		t.Fatalf("first delivery=%+v, %v", first, err)
	}
	second, err := desktopCall[host.Receipt](rpc, "ApplyDelivery", loser, DeliveryRequest{RunID: receipts[loser].RunID, DeliveryID: receipts[loser].DeliveryID})
	if err != nil || second.Delivery != outcome.DeliveryCandidate || second.Verification != receipts[loser].Verification || second.View == nil || len(second.View.Conflicts) != 1 || second.View.Conflicts[0] != "report.txt" {
		t.Fatalf("conflicting delivery=%+v, %v", second, err)
	}
	for name, want := range map[string]string{"report.txt": markers[winner], "keep.txt": "preserve this"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || string(data) != want {
			t.Fatalf("shared source %s=%q, %v", name, data, err)
		}
	}
	restored := startDesktopTestTransport(t, newAppForTest(factory))
	for _, id := range []string{"a", "b"} {
		if _, err := desktopCall[SessionView](restored, "CreateSession", SessionRequest{SessionID: id, ConversationID: "parallel-" + id, Workspace: source}); err != nil {
			t.Fatal(err)
		}
		loaded, err := desktopCall[host.Receipt](restored, "Inspect", id, receipts[id].RunID)
		want := first
		if id == loser {
			want = second
		}
		if err != nil || loaded.Delivery != want.Delivery || loaded.Verification != want.Verification || loaded.RunID != want.RunID || strings.Join(loaded.View.Conflicts, "|") != strings.Join(want.View.Conflicts, "|") {
			t.Fatalf("recovery changed parallel outcome=%+v, %v", loaded, err)
		}
	}
	if calls.Load() != 10 {
		t.Fatalf("delivery or recovery replayed the model: %d calls", calls.Load())
	}
}
